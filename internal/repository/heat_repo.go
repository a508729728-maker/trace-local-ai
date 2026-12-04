package repository

// 文件热度仓储（冷热分离阶段一，方案 §2.2）。
//
// 设计要点：
//   - key = heat:c:<canonicalHash>：路径规范化后摘要，大小写/斜杠/\\?\ 差异归并为同一条；
//   - value 保留原始路径变体 paths[]，因为 LanceDB 的 where 必须用写入时的原始字符串精确匹配；
//   - 同一值携带盘符/卷序列号/卷内相对路径，供移动盘换盘符后重写 key。

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/cockroachdb/pebble"

	"github.com/a508729728-maker/trace-local-ai/internal/database"
	"github.com/a508729728-maker/trace-local-ai/internal/errors"
)

// heatMaxPathVariants 单个 canonical 下保留的原始路径写法上限（超出丢弃并告警）
const heatMaxPathVariants = 8

// HeatEntry 文件热度条目（Pebble 扁平键空间 heat:c:<hash>）
type HeatEntry struct {
	Key          string    `json:"-"`             // canonicalHash（不落盘，由 key 还原）
	Paths        []string  `json:"ps,omitempty"`  // 原始路径变体（LanceDB where 展开用）
	Drive        string    `json:"d,omitempty"`   // 盘符（如 "D"）
	VolumeSerial string    `json:"v,omitempty"`   // 卷序列号（移动盘重映射依据）
	RelPath      string    `json:"rp,omitempty"`  // 卷内相对路径
	Times        []int64   `json:"k,omitempty"`   // 最近 K 次事件时间戳（Unix 毫秒）
	Weights      []float32 `json:"w,omitempty"`   // 与 Times 等长的信号权重（曝光 0.1 / 打开 1.0）
	Score        float64   `json:"s,omitempty"`   // 最近一次计算的衰减热度
	UpdatedAt    int64     `json:"u,omitempty"`   // 最近事件时间（Unix 毫秒）
	Offline      bool      `json:"off,omitempty"` // 所在卷当前不在线（不清零，等卷回来再重映射）
}

// HeatRepo 热度仓储
type HeatRepo struct {
	db *database.DB
}

// NewHeatRepo 创建热度仓储
func NewHeatRepo(db *database.DB) *HeatRepo {
	if db == nil {
		panic("NewHeatRepo: db is nil")
	}
	return &HeatRepo{db: db}
}

// CanonicalKey 计算路径的规范化摘要（16 字节 SHA-256 前缀，32 位十六进制）。
// 依次处理 Windows 路径三坑：\\?\ 长路径前缀、正斜杠、大小写。
func CanonicalKey(path string) string {
	p := strings.TrimSpace(path)
	// 长路径前缀：\\?\C:\dir → C:\dir（\\?\UNC\server\share 形态极少见于本索引，按同规则剥离）
	p = strings.TrimPrefix(p, `\\?\`)
	p = strings.ReplaceAll(p, "/", `\`)
	p = filepath.Clean(p)
	// 根目录（如 D:\）保留尾分隔符，其余去掉（filepath.Clean 已处理，这里防御空串）
	if p == "" || p == "." {
		return ""
	}
	p = strings.ToLower(p)
	sum := sha256.Sum256([]byte(p))
	return hex.EncodeToString(sum[:16])
}

// SplitVolumePath 拆分盘符与卷内相对路径（如 "D:\a\b.md" → ("D", "\a\b.md")）。
func SplitVolumePath(path string) (drive, rel string) {
	vol := filepath.VolumeName(path)
	if vol == "" {
		return "", path
	}
	return strings.TrimSuffix(strings.ToUpper(vol), ":"), strings.TrimPrefix(path, vol)
}

// Get 读取单条热度（不存在返回 nil, nil）
func (r *HeatRepo) Get(canonicalHash string) (*HeatEntry, error) {
	raw, err := r.db.Get([]byte(BuildFileHeatKey(canonicalHash)))
	if err != nil {
		if err == pebble.ErrNotFound {
			return nil, nil
		}
		return nil, err
	}
	var e HeatEntry
	if err := json.Unmarshal(raw, &e); err != nil {
		// 单条损坏不应拖垮整体加载：返回错误由调用方跳过该条
		return nil, errors.WrapWithCode(fmt.Errorf("unmarshal heat entry %s: %w", canonicalHash, err), errors.CodeDatabaseError)
	}
	e.Key = canonicalHash
	return &e, nil
}

// ScanAll 前缀扫描全部热度条目（启动加载用，5 万条 ≈ 数十 MB）
func (r *HeatRepo) ScanAll() ([]*HeatEntry, error) {
	lower := []byte(PrefixFileHeat)
	iter, err := r.db.NewIter(&pebble.IterOptions{
		LowerBound: lower,
		UpperBound: []byte(PrefixNext(PrefixFileHeat)),
	})
	if err != nil {
		return nil, err
	}
	defer iter.Close()

	out := make([]*HeatEntry, 0, 4096)
	for iter.First(); iter.Valid(); iter.Next() {
		var e HeatEntry
		if err := json.Unmarshal(iter.Value(), &e); err != nil {
			continue
		}
		e.Key = strings.TrimPrefix(string(iter.Key()), PrefixFileHeat)
		out = append(out, &e)
	}
	if err := iter.Error(); err != nil {
		return out, err
	}
	return out, nil
}

// Apply 单批次提交写入与删除（一次 Pebble Batch + Sync，避免逐条落盘）
func (r *HeatRepo) Apply(puts []*HeatEntry, deletes []string) error {
	if len(puts) == 0 && len(deletes) == 0 {
		return nil
	}
	batch, err := r.db.NewBatch()
	if err != nil {
		return err
	}
	defer batch.Close()

	for _, e := range puts {
		if e == nil || e.Key == "" {
			continue
		}
		raw, err := json.Marshal(e)
		if err != nil {
			return errors.WrapWithCode(fmt.Errorf("marshal heat entry %s: %w", e.Key, err), errors.CodeDatabaseError)
		}
		if err := batch.Set([]byte(BuildFileHeatKey(e.Key)), raw, nil); err != nil {
			return err
		}
	}
	for _, key := range deletes {
		if key == "" {
			continue
		}
		if err := batch.Delete([]byte(BuildFileHeatKey(key)), nil); err != nil {
			return err
		}
	}
	return batch.Commit(pebble.Sync)
}

// AppendHeatVariant 追加路径变体（去重 + 上限截断）。
// 返回 (新切片, 是否追加, 是否因超限被丢弃)。
func AppendHeatVariant(paths []string, path string) ([]string, bool, bool) {
	if path == "" {
		return paths, false, false
	}
	for _, p := range paths {
		if p == path {
			return paths, false, false
		}
	}
	if len(paths) >= heatMaxPathVariants {
		return paths, false, true
	}
	return append(paths, path), true, false
}
