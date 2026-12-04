package app

import (
	"reflect"
	"testing"
)

// Phase 5 接口契约测试：Wails 绑定服务全量契约。
//
// Wails v2 通过 JSON 完成 Go ↔ 前端 IPC，绑定契约要求：
//  1. 绑定对象为导出类型（服务 struct）
//  2. 每个导出方法的全部参数与返回值均须 JSON 可序列化
//  3. 返回值数量 ≤ 2（Wails 约定第二个返回值为 error）
//
// 本测试纯反射遍历 main.go Bind 列表中的全部服务类型（零实例化，
// 不依赖 kernel/数据库/插件环境），防止新增方法引入不可绑定类型
// （func/chan/unsafe 等）导致运行时绑定失败。
//
// 运行：go test ./internal/app/ -run TestWailsBindContract

// boundServiceFactories 与 main.go Bind 列表一一对应
var boundServiceFactories = []struct {
	name string
	fn   interface{}
}{
	{"IndexService", NewIndexService},
	{"SearchService", NewSearchService},
	{"ConfigService", NewConfigService},
	{"WatcherService", NewWatcherService},
	{"PluginService", NewPluginService},
	{"ResourceService", NewResourceService},
	{"PluginInstallService", NewPluginInstallService},
	{"PluginConfigService", NewPluginConfigService},
	{"PluginStoreService", NewPluginStoreService},
	{"DataMaintenanceService", NewDataMaintenanceService},
	{"StatusNoticeService", NewStatusNoticeService},
	{"BriefingService", NewBriefingService},
	{"NotificationService", NewNotificationService},
	{"ThemeService", NewThemeService},
	{"AIService", NewAIService},
	{"PreviewService", NewPreviewService},
	{"PrivacyService", NewPrivacyService},
	{"UpdateService", NewUpdateService},
	{"FAQService", NewFAQService},
	{"LogUploadService", NewLogUploadService},
	{"WindowService", NewWindowService},
}

// serviceMethodLimits P3-2 按域拆分验收：单服务导出方法数上限（SRP-1）
var serviceMethodLimits = map[string]int{
	"ConfigService":        30, // v0.5.25+ 全局大模型多配置：List/Save/Delete/SetDefault/Test + GetLLMProviders；v0.6.6+ OCR/重排模型设置：Get/Save/Test + GetProviders 各 4 个；嵌入模型设置：GetEmbeddingProviders + 文本/多模态 Get/Save/Test 各 3 个；v1.1 契约清理：删 GetAll/Save/GetHybridConfig/SetHybridConfig/GetAIConsent/SetAIConsent/ListDatabaseBackups/CleanupDatabaseBackups 共 8 个；冷热分离：GetHeatEnabled/SetHeatEnabled +2；多模型自动容灾：Get/SetAutoFailoverLLM +2（原 +3，随静态评分建议接口下线减 1）
	"PluginService":        8,  // 移除运行时与模型配置 5 个绑定方法后收敛
	"PluginInstallService": 14, // v0.5.20+ 卸载数据留存：HasRetirableData（卸载确认框判定）；v1.1 契约清理：删 RegisterBuiltinPlugin/EnablePlugin/DisablePlugin 共 3 个；生命周期人机分离：AckLightMode（轻量模式缺点二次确认，标记存宿主配置）+1
	"PluginConfigService":  14, // v1.1 契约清理：删 GetPluginConfigSchema
	"PluginStoreService":   12, // v1.1 契约清理：删 SyncStoreToken/VerifyInstalledLicenses/GetMarketplaceURL 共 3 个
}

func TestWailsBindContract(t *testing.T) {
	for _, s := range boundServiceFactories {
		svcType := reflect.TypeOf(s.fn).Out(0)
		t.Run(s.name, func(t *testing.T) {
			if svcType.Kind() != reflect.Ptr || svcType.Elem().Kind() != reflect.Struct {
				t.Fatalf("bound service must be *struct, got %v", svcType)
			}
			if limit, ok := serviceMethodLimits[s.name]; ok {
				if n := svcType.NumMethod(); n > limit {
					t.Errorf("%s has %d exported methods, limit %d (P3-2 SRP-1)", s.name, n, limit)
				}
			}
			for i := 0; i < svcType.NumMethod(); i++ {
				m := svcType.Method(i)
				if !m.IsExported() {
					continue
				}
				mt := m.Type
				if mt.NumOut() > 2 {
					t.Errorf("%s.%s has %d return values, Wails requires ≤2 (value, error)",
						svcType.Elem().Name(), m.Name, mt.NumOut())
				}
				for j := 1; j < mt.NumIn(); j++ { // 跳过 receiver
					if !jsonSafe(mt.In(j), map[reflect.Type]bool{}) {
						t.Errorf("%s.%s param[%d] type %v is not JSON serializable",
							svcType.Elem().Name(), m.Name, j-1, mt.In(j))
					}
				}
				for j := 0; j < mt.NumOut(); j++ {
					if !jsonSafe(mt.Out(j), map[reflect.Type]bool{}) {
						t.Errorf("%s.%s return[%d] type %v is not JSON serializable",
							svcType.Elem().Name(), m.Name, j, mt.Out(j))
					}
				}
			}
		})
	}
}

// jsonSafe 递归判断类型是否可被 JSON 序列化（Wails 绑定前置条件）。
// struct 未导出字段被 JSON 忽略，不影响序列化，故跳过。
func jsonSafe(t reflect.Type, seen map[reflect.Type]bool) bool {
	switch t.Kind() {
	case reflect.Bool, reflect.String,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64, reflect.Interface:
		return true
	case reflect.Ptr, reflect.Slice, reflect.Array, reflect.Map:
		if seen[t] {
			return true // 环引用（自引用指针/slice）视为安全
		}
		seen[t] = true
		return jsonSafe(t.Elem(), seen)
	case reflect.Struct:
		if seen[t] {
			return true
		}
		seen[t] = true
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if !f.IsExported() {
				continue
			}
			if !jsonSafe(f.Type, seen) {
				return false
			}
		}
		return true
	default:
		// Func / Chan / Complex / UnsafePointer / Uintptr 等不可序列化
		return false
	}
}
