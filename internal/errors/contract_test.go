package errors

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/errors/codegen"
)

// 错误码契约测试（机制见 docs/04-技术规范/错误码规范_v1.1.md §5.2-A）。
//
// 目标：把"码值一致性"从人工记忆变成编译期附近可执行的断言——
//
//	① 码值唯一   ② 编码符合「层级前缀 + 模块偏移 + 序号」
//	③ 消息完整   ④ 已发布码值冻结   ⑤ 前端生成物与真源一致

// frozenCodes 已发布码值的冻结清单：码值一经发布即不可复用、不可改语义，
// 语义变化只能新增码并把旧码标注 Deprecated（见规范 §5.1）。
// 新增码可直接往本清单追加；任何「改名 / 改值 / 删除」都必须让本测试失败。
var frozenCodes = map[string]int{
	"CodeSuccess":         0,
	"CodeIndexInProgress": 1, "CodeInvalidParam": 2, "CodeIndexNotReady": 3,
	"CodeDatabaseError": 4, "CodeFileNotFound": 5, "CodePermissionDenied": 6,
	"CodeUnknownError": 99,

	"ErrMgmtParamInvalid": 10001, "ErrMgmtTimeout": 10002,
	"ErrPluginNotRunning": 10101, "ErrConfigReadFail": 10102, "ErrConfigWriteFail": 10103,
	"ErrHealthCheckFail": 10104, "ErrPluginNotInstalled": 10105, "ErrModeSwitchFail": 10106,
	"ErrPluginInstallFail": 10107, "ErrPluginUpgradeFail": 10108, "ErrPluginUninstallFail": 10109,
	"ErrPluginBinaryBroken": 10110, "ErrKBNotFound": 10201, "ErrKBDuplicateName": 10202,
	"ErrModeSwitchBusy": 10114, "ErrVectorConfigLocked": 10115, "ErrVectorNeedsConfig": 10116,
	"ErrSkillListFail": 10501,

	"ErrBizParamInvalid": 20001, "ErrBizTimeout": 20002,
	"ErrSearchFail": 20101, "ErrSearchNoResult": 20102, "ErrSearchRateLimited": 20103,
	"ErrSearchPluginDown": 20104, "ErrChatFail": 20105, "ErrChatCircuitOpen": 20106,
	"ErrChatStreamTimeout": 20107, "ErrEmbeddingFail": 20110, "ErrTextTooLong": 20111,
	"ErrRAGChatFail": 20201, "ErrDocImportFail": 20202,
	"ErrSkillNotFound": 20501, "ErrSkillImportFail": 20502, "ErrSkillExecTimeout": 20503,
	"ErrRerankFail": 20601, "ErrAPIKeyInvalid": 20701, "ErrBalanceInsufficient": 20702,
	"ErrRateLimited": 20703, "ErrAuthFailed": 20704, "ErrLLMStreamFail": 20705,
	"ErrLLMReasoningTimeout": 20706, "ErrModelNotActivated": 20707, "ErrModelNotFound": 20708,

	"ErrRebuildIndexFail": 30101, "ErrRebuildInProgress": 30102, "ErrIndexCorrupted": 30103,
	"ErrModelDownloadFail": 30104, "ErrModelFileCorrupt": 30105, "ErrModelImportFail": 30106,
	"ErrUpdateDownloadFail": 30001, "ErrUpdateVerifyFail": 30002, "ErrUpdateApplyFail": 30003,
	"ErrResourceDownloadFail": 30004, "ErrLogExportFail": 30005,
	"ErrOnnxRuntimeNotFound": 30107, "ErrBackupFail": 30108, "ErrVectorStoreUnavailable": 30109,

	"ErrRPCTimeout": 40001, "ErrRPCConnBroken": 40002, "ErrPluginNotLoaded": 40003,
	"ErrMgmtChannelDown": 40004, "ErrParentRPCFail": 40005, "ErrHookPanic": 40006,

	// 插件数据面
	"ErrDataCapacityExceeded": 42901, "ErrDataBatchTooLarge": 42902, "ErrDataRevConflict": 42903,
	"ErrDataSourceMismatch": 42904, "ErrDataSchemaInvalid": 42905, "ErrDataMaintenance": 42906,
}

// 合法层级前缀与模块偏移（与 codes.go 的 LayerXxx / ModXxx 对应）
var (
	validLayers = map[int]bool{1: true, 2: true, 3: true, 4: true}
	validMods   = map[int]bool{0: true, 100: true, 200: true, 300: true, 400: true, 500: true, 600: true, 700: true, 2900: true}
)

// loadSpec 解析错误码真源（测试工作目录即 internal/errors）
func loadSpec(t *testing.T) *codegen.Spec {
	t.Helper()
	spec, err := codegen.Parse("codes.go")
	if err != nil {
		t.Fatalf("解析错误码真源失败: %v", err)
	}
	if len(spec.Codes) == 0 {
		t.Fatal("未从 codes.go 解析出任何错误码")
	}
	return spec
}

func TestErrorCodeContract(t *testing.T) {
	spec := loadSpec(t)

	t.Run("契约版本已登记", func(t *testing.T) {
		if spec.Version == "" {
			t.Fatalf("codes.go 中缺失 %s 常量（错误码契约版本必须显式声明）", codegen.VersionConstName)
		}
	})

	t.Run("码值唯一", func(t *testing.T) {
		seen := map[int]string{}
		for _, c := range spec.Codes {
			if prev, dup := seen[c.Value]; dup {
				t.Errorf("码值 %d 被重复定义: %s 与 %s（同一码值只能对应一个语义）", c.Value, prev, c.Name)
				continue
			}
			seen[c.Value] = c.Name
		}
	})

	t.Run("编码符合层级加模块规则", func(t *testing.T) {
		for _, c := range spec.Codes {
			if c.Value < 100 {
				// HTTP 兼容段（0 与 1~99），不受分层编码约束
				if c.Value < 0 || c.Value > 99 {
					t.Errorf("%s = %d 超出 HTTP 兼容段范围 0~99", c.Name, c.Value)
				}
				continue
			}
			layer := c.Value / 10000
			rem := c.Value % 10000
			mod := rem / 100 * 100 // 百位即模块偏移（如 10101 → rem 101 → mod 100 → seq 1）
			seq := rem % 100
			if !validLayers[layer] {
				t.Errorf("%s = %d 层级前缀非法（%d 不在 1~4）", c.Name, c.Value, layer)
			}
			if !validMods[mod] {
				t.Errorf("%s = %d 模块偏移非法（%d 未登记，见 codes.go 的 ModXxx）", c.Name, c.Value, mod)
			}
			if seq < 1 || seq > 99 {
				t.Errorf("%s = %d 序号非法（%d 超出 1~99，序号空洞禁止回收复用）", c.Name, c.Value, seq)
			}
		}
	})

	t.Run("每个码都有用户可读消息", func(t *testing.T) {
		for _, c := range spec.Codes {
			// CodeSuccess 是成功码，不参与错误消息登记
			if c.Name == "CodeSuccess" {
				continue
			}
			if c.Message == "" {
				t.Errorf("%s = %d 未在 ErrorMessage() 中登记用户可读消息", c.Name, c.Value)
			}
		}
	})

	t.Run("已发布码值冻结不可变更", func(t *testing.T) {
		actual := map[string]int{}
		for _, c := range spec.Codes {
			actual[c.Name] = c.Value
		}
		for name, value := range frozenCodes {
			got, ok := actual[name]
			if !ok {
				t.Errorf("已冻结的码 %s = %d 在 codes.go 中消失（只增不删：废弃请标注 Deprecated 而非删除）", name, value)
				continue
			}
			if got != value {
				t.Errorf("已冻结的码 %s 取值被变更：%d → %d（码值一经发布不可复用/不可改值，语义变化请新增码）", name, value, got)
			}
		}
	})
}

// TestGeneratedTSUpToDate 前端码表生成物漂移检测：
// 手抄码表会悄悄过期，本测试让"前端码表与真源不一致"直接变成失败。
// 修复方式：执行 go generate ./internal/errors/...
func TestGeneratedTSUpToDate(t *testing.T) {
	spec := loadSpec(t)
	path := filepath.Join("..", "..", "frontend", "src", "generated", "errorCodes.ts")

	current, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取前端码表生成物失败（请先执行 go generate ./internal/errors/...）: %v", err)
	}
	if want := codegen.RenderTS(spec); string(current) != want {
		t.Errorf("前端码表已过期：%s 与 internal/errors/codes.go 不一致\n请执行：go generate ./internal/errors/...", path)
	}
}
