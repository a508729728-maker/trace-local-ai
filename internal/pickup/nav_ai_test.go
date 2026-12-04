package pickup

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// TestParseNavAICategories 校验 LLM 输出解析的容错能力（围栏/杂讯/乱序）
func TestParseNavAICategories(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want map[int]string
	}{
		{"纯JSON", `[{"i":1,"c":"代码托管"},{"i":2,"c":"AI工具"}]`, map[int]string{1: "代码托管", 2: "AI工具"}},
		{"围栏包裹", "```json\n[{\"i\":1,\"c\":\"视频\"}]\n```", map[int]string{1: "视频"}},
		{"前后杂讯", "好的，结果如下：[{\"i\":3,\"c\":\"学术\"}] 以上。", map[int]string{3: "学术"}},
		{"非法输出", "抱歉我无法完成", nil},
		{"缺序号跳过", `[{"c":"无序号"},{"i":2,"c":"购物"}]`, map[int]string{2: "购物"}},
	}
	for _, c := range cases {
		got := parseNavAICategories(c.in)
		if len(got) != len(c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
			continue
		}
		for k, v := range c.want {
			if got[k] != v {
				t.Errorf("%s: [%d] = %q, want %q", c.name, k, got[k], v)
			}
		}
	}
}

// TestValidNavAICategory 校验分类名白名单校验（防注入/超长/推回未分类）
func TestValidNavAICategory(t *testing.T) {
	for _, ok := range []string{"代码托管", "AI 工具", "设计灵感"} {
		if !validNavAICategory(ok) {
			t.Errorf("validNavAICategory(%q) = false, want true", ok)
		}
	}
	for _, bad := range []string{"", "这是一个超过二十四个字符限长的超长分类名测试样例XYZ", "带\n换行", "带\"引号", "未分类"} {
		if validNavAICategory(bad) {
			t.Errorf("validNavAICategory(%q) = true, want false", bad)
		}
	}
}

// writeGlobalLLMConfig 写入主程序 app_config.json 大模型节点（key 走 DPAPI 加密，与真实落盘一致）
func writeGlobalLLMConfig(t *testing.T, root, content string) {
	t.Helper()
	dataDir := filepath.Join(root, "data")
	if err := os.MkdirAll(dataDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "app_config.json"), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

// TestLoadGlobalLLMConfig 校验设置页大模型配置读取（引用优先/默认回退/DPAPI 解密/服务商预置补齐）
func TestLoadGlobalLLMConfig(t *testing.T) {
	root := t.TempDir()
	pluginsDir := filepath.Join(root, "plugins")

	// 无配置文件 → nil
	if cfg := loadGlobalLLMConfig(pluginsDir, ""); cfg != nil {
		t.Fatalf("no app_config.json: want nil, got %+v", cfg)
	}

	// 两条配置：a（默认）+ b；key 走 DPAPI 密文
	keyEnc := utils.Encrypt("sk-test")
	g := fmt.Sprintf(`{"llms":[
		{"id":"a","name":"DeepSeek","provider":"deepseek","api_key":%q},
		{"id":"b","name":"自定义","provider":"custom","api_key":%q,"base_url":"https://api.b/v1","model":"model-b"}
	],"default_llm_id":"a"}`, keyEnc, keyEnc)
	writeGlobalLLMConfig(t, root, g)

	// byID 未指定 → 默认模型（provider 预置补齐地址与模型）
	cfg := loadGlobalLLMConfig(pluginsDir, "")
	if cfg == nil || cfg.Source != "default" || cfg.Model != "deepseek-flash" {
		t.Fatalf("want default via provider preset, got %+v", cfg)
	}
	if cfg.APIURL != "https://api.deepseek.com/v1/chat/completions" || cfg.APIKey != "sk-test" {
		t.Errorf("cfg = %+v", cfg)
	}

	// byID 命中 → ref
	if cfg = loadGlobalLLMConfig(pluginsDir, "b"); cfg == nil || cfg.Source != "ref" || cfg.Model != "model-b" {
		t.Fatalf("want ref source, got %+v", cfg)
	}

	// byID 未命中 → 回退默认
	if cfg = loadGlobalLLMConfig(pluginsDir, "ghost"); cfg == nil || cfg.Source != "default" {
		t.Fatalf("want default fallback, got %+v", cfg)
	}

	// 无 default_llm_id → 第一条
	g2 := fmt.Sprintf(`{"llms":[{"id":"x","name":"自定义","provider":"custom","api_key":%q,"base_url":"https://api.x/v1","model":"model-x"}]}`, keyEnc)
	writeGlobalLLMConfig(t, root, g2)
	if cfg = loadGlobalLLMConfig(pluginsDir, ""); cfg == nil || cfg.Model != "model-x" || cfg.Source != "default" {
		t.Fatalf("want first item fallback, got %+v", cfg)
	}

	// key 解密后为空 → nil
	writeGlobalLLMConfig(t, root, `{"llms":[{"id":"x","name":"自定义","provider":"custom","api_key":"","base_url":"https://api.x/v1","model":"m"}]}`)
	if cfg = loadGlobalLLMConfig(pluginsDir, ""); cfg != nil {
		t.Fatalf("empty key: want nil, got %+v", cfg)
	}
}

// TestListNavLLMOptions 校验大模型选项列表（默认标记/预置模型补齐）
func TestListNavLLMOptions(t *testing.T) {
	root := t.TempDir()
	pluginsDir := filepath.Join(root, "plugins")

	// 无配置 → 空
	if opts := listNavLLMOptionsFromFile(pluginsDir); len(opts) != 0 {
		t.Fatalf("no config: want empty, got %+v", opts)
	}

	keyEnc := utils.Encrypt("sk-test")
	g := fmt.Sprintf(`{"llms":[
		{"id":"a","name":"DeepSeek","provider":"deepseek","api_key":%q},
		{"id":"b","name":"自定义","provider":"custom","api_key":%q,"base_url":"https://api.b/v1","model":"model-b"}
	],"default_llm_id":"b"}`, keyEnc, keyEnc)
	writeGlobalLLMConfig(t, root, g)

	opts := listNavLLMOptionsFromFile(pluginsDir)
	if len(opts) != 2 {
		t.Fatalf("want 2 options, got %+v", opts)
	}
	// model 空按服务商预置补齐
	if opts[0].ID != "a" || opts[0].Model != "deepseek-flash" || opts[0].IsDefault {
		t.Errorf("opts[0] = %+v", opts[0])
	}
	if opts[1].ID != "b" || opts[1].Model != "model-b" || !opts[1].IsDefault {
		t.Errorf("opts[1] = %+v", opts[1])
	}

	// 无显式默认 → 第一条视为默认
	writeGlobalLLMConfig(t, root, `{"llms":[{"id":"a","name":"DeepSeek","provider":"deepseek","api_key":"enc"}]}`)
	opts = listNavLLMOptionsFromFile(pluginsDir)
	if len(opts) != 1 || !opts[0].IsDefault {
		t.Errorf("implicit default: %+v", opts)
	}
}

// TestResolveNavLLMRefPriority 校验引用选择优先/失效回退默认
func TestResolveNavLLMRefPriority(t *testing.T) {
	root := t.TempDir()
	pluginsDir := filepath.Join(root, "plugins")
	keyEnc := utils.Encrypt("sk-test")
	g := fmt.Sprintf(`{"llms":[
		{"id":"a","name":"DeepSeek","provider":"deepseek","api_key":%q},
		{"id":"b","name":"自定义","provider":"custom","api_key":%q,"base_url":"https://api.b/v1","model":"model-b"}
	],"default_llm_id":"a"}`, keyEnc, keyEnc)
	writeGlobalLLMConfig(t, root, g)

	rt := &Runtime{PluginID: "nav", PluginsDir: pluginsDir, PluginDir: filepath.Join(pluginsDir, "nav")}

	// 无引用 → 默认模型
	cfg := rt.ResolveNavLLM()
	if cfg == nil || cfg.Source != "default" {
		t.Fatalf("want default source, got %+v", cfg)
	}

	// 写入引用 → ref
	if err := rt.SaveNavLLMSettings("b"); err != nil {
		t.Fatalf("SaveNavLLMSettings: %v", err)
	}
	if st := rt.loadNavLLMSettings(); st.LLMID != "b" {
		t.Fatalf("llm.json llm_id = %q, want b", st.LLMID)
	}
	cfg = rt.ResolveNavLLM()
	if cfg == nil || cfg.Source != "ref" || cfg.Model != "model-b" {
		t.Fatalf("want ref source, got %+v", cfg)
	}

	// 引用失效（不存在的 id）→ 回退默认
	if err := rt.SaveNavLLMSettings("ghost"); err != nil {
		t.Fatalf("SaveNavLLMSettings: %v", err)
	}
	cfg = rt.ResolveNavLLM()
	if cfg == nil || cfg.Source != "default" {
		t.Fatalf("want default fallback, got %+v", cfg)
	}

	// 引用为空 → 跟随默认
	if err := rt.SaveNavLLMSettings(""); err != nil {
		t.Fatalf("SaveNavLLMSettings: %v", err)
	}
	if st := rt.loadNavLLMSettings(); st.LLMID != "" {
		t.Fatalf("llm_id = %q, want empty", st.LLMID)
	}
	cfg = rt.ResolveNavLLM()
	if cfg == nil || cfg.Source != "default" {
		t.Fatalf("want default source, got %+v", cfg)
	}
}

// TestApplyNavImportWithTarget 校验目标分类函数注入（AI 模式导入路径）
func TestApplyNavImportWithTarget(t *testing.T) {
	ns, err := OpenNavStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer ns.Close() // Windows 下必须关闭句柄，否则 TempDir 清理失败
	folders := []NetscapeFolder{
		{Name: "开发", Items: []NetscapeItem{{Title: "GitHub", URL: "https://github.com"}}},
		{Name: "娱乐", Items: []NetscapeItem{{Title: "B站", URL: "https://bilibili.com"}}},
	}
	imported, err := ApplyNavImportWithTarget(ns, folders, func(folderName, rawURL string) string {
		return "AI归类-" + folderName
	})
	if err != nil {
		t.Fatalf("ApplyNavImportWithTarget: %v", err)
	}
	if imported != 2 {
		t.Fatalf("imported = %d, want 2", imported)
	}
	cats, err := ns.ListCategories()
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, c := range cats {
		names[c.Name] = true
	}
	if !names["AI归类-开发"] || !names["AI归类-娱乐"] {
		t.Errorf("categories = %v, want AI归类-开发/AI归类-娱乐", names)
	}
}
