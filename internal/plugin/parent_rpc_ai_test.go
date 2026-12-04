package plugin

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// fakeAIPublicHandler 测试用桩：记录各方法最后一次入参，并可配置返回值/错误。
type fakeAIPublicHandler struct {
	summaryText  string
	summaryMax   int
	tagsText     string
	tagsMax      int
	classifyText string
	candidates   []string
	ocrPath      string
	embedTexts   []string

	failWith error
}

func (f *fakeAIPublicHandler) Summarize(ctx context.Context, text string, maxChars int) (string, error) {
	f.summaryText = text
	f.summaryMax = maxChars
	if f.failWith != nil {
		return "", f.failWith
	}
	return "摘要结果", nil
}

func (f *fakeAIPublicHandler) ExtractTags(ctx context.Context, text string, maxTags int) ([]string, error) {
	f.tagsText = text
	f.tagsMax = maxTags
	if f.failWith != nil {
		return nil, f.failWith
	}
	return []string{"标签A", "标签B"}, nil
}

func (f *fakeAIPublicHandler) Classify(ctx context.Context, text string, candidates []string) (string, error) {
	f.classifyText = text
	f.candidates = candidates
	if f.failWith != nil {
		return "", f.failWith
	}
	return candidates[0], nil
}

func (f *fakeAIPublicHandler) OCRImage(ctx context.Context, imagePath string) (string, error) {
	f.ocrPath = imagePath
	if f.failWith != nil {
		return "", f.failWith
	}
	return "识别文本", nil
}

// OCRImageLocal 本地 OCR：默认返回与云端相同文本，failWith 时失败（用于验证回退链路）。
func (f *fakeAIPublicHandler) OCRImageLocal(ctx context.Context, imagePath string) (string, error) {
	f.ocrPath = imagePath
	if f.failWith != nil {
		return "", f.failWith
	}
	return "本地识别文本", nil
}

func (f *fakeAIPublicHandler) Embed(ctx context.Context, texts []string) ([][]float32, int, error) {
	f.embedTexts = texts
	if f.failWith != nil {
		return nil, 0, f.failWith
	}
	vecs := make([][]float32, len(texts))
	for i := range vecs {
		vecs[i] = []float32{0.1, 0.2, 0.3}
	}
	return vecs, 3, nil
}

// newAIRPCHarness 构造主进程 Manager + ParentRPC 服务端与已授权客户端。
func newAIRPCHarness(t *testing.T, h AIPublicHandler) (*ParentRPCClient, *fakeAIPublicHandler, func()) {
	t.Helper()
	dir := t.TempDir()
	logger := utils.NewLoggerWithDirAndRetention(filepath.Join(dir, "logs"), 1)
	mgr := NewManager(dir, logger)
	srv := mgr.GetParentRPCServer()
	if srv == nil {
		t.Fatal("parent rpc server not started")
	}
	fake, _ := h.(*fakeAIPublicHandler)
	if h != nil {
		mgr.SetAIPublicHandler(h)
	}
	client, err := NewParentRPCClient(srv.Addr(), srv.NewToken())
	if err != nil {
		srv.Close()
		t.Fatalf("dial parent rpc: %v", err)
	}
	cleanup := func() {
		client.Close()
		srv.Close()
		logger.Close()
	}
	return client, fake, cleanup
}

// TestTruncateTextBudget 预算裁剪：rune 安全、边界、缺省值。
func TestTruncateTextBudget(t *testing.T) {
	// ASCII 未超限
	if got, cut := TruncateTextBudget("hello", 10); got != "hello" || cut {
		t.Errorf("ascii no-cut = (%q,%v), want (hello,false)", got, cut)
	}
	// 中文按 rune 计数（10 个汉字 = 10 rune，不是 30 字节）
	cn := strings.Repeat("中", 500)
	if got, cut := TruncateTextBudget(cn, 500); got != cn || cut {
		t.Errorf("cn boundary cut wrong: cut=%v len=%d", cut, len([]rune(got)))
	}
	longCN := strings.Repeat("文", 600)
	got, cut := TruncateTextBudget(longCN, 500)
	if !cut || len([]rune(got)) != 500 {
		t.Errorf("cn over-limit: cut=%v runes=%d, want true/500", cut, len([]rune(got)))
	}
	// max<=0 使用缺省 500
	got2, cut2 := TruncateTextBudget(strings.Repeat("a", 501), 0)
	if !cut2 || len(got2) != 500 {
		t.Errorf("default budget: cut=%v len=%d, want true/500", cut2, len(got2))
	}
	// 不得切断多字节字符：截断结果必须仍是合法 UTF-8 末尾完整
	if !strings.HasPrefix(longCN, got) {
		t.Error("truncated text should be a rune-aligned prefix of input")
	}
}

// TestParentRPCAIRoundTrip 五方法正常回路 + 500 字预算在主进程侧收口。
func TestParentRPCAIRoundTrip(t *testing.T) {
	client, fake, cleanup := newAIRPCHarness(t, &fakeAIPublicHandler{})
	defer cleanup()

	// ai.summarize：传 600 字 → handler 只应收到 500 字，截断标志透传
	longText := strings.Repeat("摘", 600)
	summary, truncated, err := client.AISummarize(longText, 120)
	if err != nil {
		t.Fatalf("AISummarize: %v", err)
	}
	if summary != "摘要结果" || !truncated {
		t.Errorf("summarize reply = (%q,%v)", summary, truncated)
	}
	if len([]rune(fake.summaryText)) != 500 {
		t.Errorf("handler got %d runes, want 500 (budget must be enforced server-side)", len([]rune(fake.summaryText)))
	}
	if fake.summaryMax != 120 {
		t.Errorf("maxChars = %d, want 120", fake.summaryMax)
	}

	// ai.extract_tags：短文本不截断
	tags, truncated, err := client.AIExtractTags("一些文本内容", 0)
	if err != nil {
		t.Fatalf("AIExtractTags: %v", err)
	}
	if len(tags) != 2 || truncated || fake.tagsMax != AIDefaultMaxTags {
		t.Errorf("tags = %v cut=%v max=%d", tags, truncated, fake.tagsMax)
	}

	// ai.classify
	cat, truncated, err := client.AIClassify("待分类文本", []string{"工作", "生活"})
	if err != nil {
		t.Fatalf("AIClassify: %v", err)
	}
	if cat != "工作" || truncated || len(fake.candidates) != 2 {
		t.Errorf("classify = %q cut=%v candidates=%v", cat, truncated, fake.candidates)
	}

	// ai.ocr_image（传路径）
	text, err := client.AIOCRImage(`C:\temp\shot.png`)
	if err != nil {
		t.Fatalf("AIOCRImage: %v", err)
	}
	if text != "识别文本" || fake.ocrPath != `C:\temp\shot.png` {
		t.Errorf("ocr = %q path=%q", text, fake.ocrPath)
	}

	// ai.embed
	vecs, dim, err := client.AIEmbed([]string{"a", "b"})
	if err != nil {
		t.Fatalf("AIEmbed: %v", err)
	}
	if len(vecs) != 2 || dim != 3 {
		t.Errorf("embed vecs=%d dim=%d, want 2/3", len(vecs), dim)
	}
}

// TestParentRPCAIInvalidToken 非法 token：五方法必须全部拒绝。
func TestParentRPCAIInvalidToken(t *testing.T) {
	dir := t.TempDir()
	logger := utils.NewLoggerWithDirAndRetention(filepath.Join(dir, "logs"), 1)
	defer logger.Close()
	mgr := NewManager(dir, logger)
	srv := mgr.GetParentRPCServer()
	defer srv.Close()
	mgr.SetAIPublicHandler(&fakeAIPublicHandler{})

	bad, err := NewParentRPCClient(srv.Addr(), "forged-token")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer bad.Close()

	checks := []struct {
		name string
		call func() error
	}{
		{"summarize", func() error { _, _, e := bad.AISummarize("x", 0); return e }},
		{"extract_tags", func() error { _, _, e := bad.AIExtractTags("x", 0); return e }},
		{"classify", func() error { _, _, e := bad.AIClassify("x", []string{"a"}); return e }},
		{"ocr_image", func() error { _, e := bad.AIOCRImage("p"); return e }},
		{"embed", func() error { _, _, e := bad.AIEmbed([]string{"a"}); return e }},
	}
	for _, c := range checks {
		if err := c.call(); err == nil || !strings.Contains(err.Error(), "unauthorized") {
			t.Errorf("%s with bad token: err=%v, want unauthorized", c.name, err)
		}
	}
}

// TestParentRPCAIHandlerNotInjected 未注入处理器：返回 unavailable 供调用方降级。
func TestParentRPCAIHandlerNotInjected(t *testing.T) {
	client, _, cleanup := newAIRPCHarness(t, nil)
	defer cleanup()

	if _, _, err := client.AISummarize("x", 0); err == nil ||
		!strings.Contains(err.Error(), "ai public service unavailable") {
		t.Errorf("summarize without handler err=%v", err)
	}
	if _, err := client.AIOCRImage("p"); err == nil ||
		!strings.Contains(err.Error(), "ai public service unavailable") {
		t.Errorf("ocr without handler err=%v", err)
	}
}

// TestParentRPCAIParamGuards 入参契约校验（空候选/超量/超长）。
func TestParentRPCAIParamGuards(t *testing.T) {
	client, _, cleanup := newAIRPCHarness(t, &fakeAIPublicHandler{})
	defer cleanup()

	// 分类候选为空
	if _, _, err := client.AIClassify("x", nil); err == nil {
		t.Error("empty candidates should be rejected")
	}
	// 分类候选超限
	many := make([]string, AIMaxCandidates+1)
	for i := range many {
		many[i] = "c" + string(rune('a'+i%26)) + string(rune('0'+i/26))
	}
	if _, _, err := client.AIClassify("x", many); err == nil {
		t.Error("over-limit candidates should be rejected")
	}
	// 向量化空批次
	if _, _, err := client.AIEmbed(nil); err == nil {
		t.Error("empty texts should be rejected")
	}
	// 向量化超批
	batch := make([]string, AIMaxEmbedTexts+1)
	for i := range batch {
		batch[i] = "x"
	}
	if _, _, err := client.AIEmbed(batch); err == nil {
		t.Error("over-limit embed batch should be rejected")
	}
	// 单条超长
	tooLong := strings.Repeat("字", AIEmbedTextBudget+1)
	if _, _, err := client.AIEmbed([]string{tooLong}); err == nil {
		t.Error("over-budget single text should be rejected")
	}
	// OCR 空路径
	if _, err := client.AIOCRImage(""); err == nil {
		t.Error("empty image path should be rejected")
	}
}

// TestParentRPCAIHandlerErrorPropagates 处理器失败必须原样透传（调用方据此降级）。
func TestParentRPCAIHandlerErrorPropagates(t *testing.T) {
	h := &fakeAIPublicHandler{failWith: context.DeadlineExceeded}
	client, _, cleanup := newAIRPCHarness(t, h)
	defer cleanup()

	start := time.Now()
	if _, _, err := client.AISummarize("x", 0); err == nil {
		t.Error("handler error should propagate")
	} else if time.Since(start) > 30*time.Second {
		t.Errorf("handler error should return immediately, took %v", time.Since(start))
	}
}
