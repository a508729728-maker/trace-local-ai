package kernel

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// migrateLegacyRerankConfig 首次升级自动迁移：旧版重排配置存于智能工坊插件的
// vector_config.json（rerank_api_key，DPAPI 加密），v0.6.x 起配置上移主程序
// 设置页「大模型 → 重排模型」。主程序未配置重排且旧文件有 Key 时，构造硅基流动
// 预置配置（模型/端点走预置回填）写入 app_config.json；旧 Key 保留不删
// （插件侧回退逻辑仍依赖，兼作迁移失败的兜底数据源）。
// 必须在插件启动前调用，保证 vector 插件首启即经 RPC 读到迁移后的主程序配置。
func (k *Kernel) migrateLegacyRerankConfig() {
	if k.appConfigMgr == nil || k.logger == nil {
		return
	}
	if k.appConfigMgr.GetRerankModel() != nil {
		return // 主程序已配置重排，无需迁移
	}

	vecCfgPath := filepath.Join(utils.GetAppDataRoot(), "plugins", "vector", "vector_config.json")
	data, err := os.ReadFile(vecCfgPath)
	if err != nil {
		return // 旧文件不存在（全新安装）静默跳过
	}
	var saved map[string]interface{}
	if err := json.Unmarshal(data, &saved); err != nil {
		k.logger.Warnf("[Kernel] Rerank migration: parse %s failed: %v", vecCfgPath, err)
		return
	}
	keyEnc, _ := saved["rerank_api_key"].(string)
	if keyEnc == "" {
		return // 旧版未配置重排 Key，无需迁移
	}
	key := utils.Decrypt(keyEnc)
	if key == "" {
		k.logger.Warnf("[Kernel] Rerank migration: legacy rerank_api_key decrypt failed, skipped")
		return
	}

	// 旧配置只落盘过 Key + 开关（模型/条数从未持久化），model/topN 传空走预置默认回填
	enabled := true
	if v, ok := saved["rerank_enabled"].(bool); ok {
		enabled = v
	}
	if _, err := k.appConfigMgr.SaveRerankModel(enabled, "siliconflow", key, "", "", 0); err != nil {
		k.logger.Warnf("[Kernel] Rerank migration: save to app_config failed: %v", err)
		return
	}
	k.logger.Info("[Kernel] Rerank migration: legacy vector_config.json rerank_api_key migrated to app_config (设置 → 大模型 → 重排模型)")
}
