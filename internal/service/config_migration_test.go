package service

import (
	"path/filepath"
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/database"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/repository"
)

// TestMigrateConfig_SemanticThresholdV2 验证 P5 配置迁移：短查询阈值旧默认值 5 → 2，
// 用户自定义的其他值保持不变，且迁移幂等（ConfigVersion 到位后不再改写）。
func TestMigrateConfig_SemanticThresholdV2(t *testing.T) {
	tests := []struct {
		name          string
		version       int
		threshold     int
		wantThreshold int
	}{
		{"旧默认值 5 被改写为 2", 2, 5, 2},
		{"缺失(0)按默认 2 补齐", 2, 0, 2},
		{"用户自定义 7 保留", 2, 7, 7},
		{"用户自定义 1 保留", 2, 1, 1},
		{"已是 v3 的 5 不再改写", configVersionSemanticThresholdV2, 5, 5},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, err := database.NewDB(filepath.Join(t.TempDir(), "config-migrate-db"))
			if err != nil {
				t.Fatalf("NewDB: %v", err)
			}
			t.Cleanup(func() { _ = db.Close() })

			repo := repository.NewConfigRepo(db)
			cfg := model.NewDefaultAppConfig()
			cfg.ConfigVersion = tt.version
			cfg.HybridSearch.MinSemanticQueryLen = tt.threshold
			if err := repo.Save(cfg); err != nil {
				t.Fatalf("seed save: %v", err)
			}

			svc := NewConfigService(repo)
			svc.MigrateConfig()

			if got := svc.GetHybridConfig().MinSemanticQueryLen; got != tt.wantThreshold {
				t.Errorf("MinSemanticQueryLen=%d，期望 %d", got, tt.wantThreshold)
			}

			// 迁移结果必须落盘（重启后不重复迁移，也不回退）
			persisted, err := repo.Load()
			if err != nil {
				t.Fatalf("reload: %v", err)
			}
			if persisted.ConfigVersion < configVersionSemanticThresholdV2 {
				t.Errorf("ConfigVersion=%d，期望 ≥ %d", persisted.ConfigVersion, configVersionSemanticThresholdV2)
			}
			if persisted.HybridSearch.MinSemanticQueryLen != tt.wantThreshold {
				t.Errorf("落盘 MinSemanticQueryLen=%d，期望 %d", persisted.HybridSearch.MinSemanticQueryLen, tt.wantThreshold)
			}
		})
	}
}
