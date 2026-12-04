package repository

import (
	"encoding/json"
	"fmt"

	"github.com/a508729728-maker/trace-local-ai/internal/database"
	"github.com/a508729728-maker/trace-local-ai/internal/errors"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

// ConfigRepo 配置仓储
type ConfigRepo struct {
	db *database.DB
}

// NewConfigRepo 创建配置仓储实例
func NewConfigRepo(db *database.DB) *ConfigRepo {
	return &ConfigRepo{
		db: db,
	}
}

// BuildConfigKey 构建配置 Key
func BuildConfigKey(key string) string {
	return fmt.Sprintf("config:%s", key)
}

// Load 加载配置
func (r *ConfigRepo) Load() (*model.AppConfig, error) {
	key := BuildConfigKey("app")
	value, err := r.db.Get([]byte(key))
	if err != nil {
		// 配置不存在，返回默认配置
		return model.NewDefaultAppConfig(), nil
	}

	var config model.AppConfig
	if err := json.Unmarshal(value, &config); err != nil {
		return nil, errors.WrapWithCode(fmt.Errorf("unmarshal config: %w", err), errors.CodeDatabaseError)
	}

	return &config, nil
}

// Save 保存配置
func (r *ConfigRepo) Save(config *model.AppConfig) error {
	key := BuildConfigKey("app")

	value, err := json.Marshal(config)
	if err != nil {
		return errors.WrapWithCode(fmt.Errorf("marshal config: %w", err), errors.CodeDatabaseError)
	}

	if err := r.db.Set([]byte(key), value); err != nil {
		return errors.WrapWithCode(fmt.Errorf("set config: %w", err), errors.CodeDatabaseError)
	}

	return nil
}

// Get 获取配置项
func (r *ConfigRepo) Get(key string) (interface{}, error) {
	config, err := r.Load()
	if err != nil {
		return nil, err
	}

	// 根据 key 获取对应配置
	switch key {
	case "first_run":
		return config.FirstRun, nil
	case "index_paths":
		return config.IndexPaths, nil
	case "index_strategy":
		return config.IndexStrategy, nil
	case "thread_count":
		return config.ThreadCount, nil
	case "database":
		return config.Database, nil
	case "watcher_enabled":
		return config.WatcherEnabled, nil
	case "watcher_interval":
		return config.WatcherInterval, nil
	case "watcher_paths":
		return config.WatcherPaths, nil
	default:
		return nil, errors.WrapWithCode(fmt.Errorf("config key not found: %s", key), errors.CodeFileNotFound)
	}
}

// Set 设置配置项
func (r *ConfigRepo) Set(key string, value interface{}) error {
	config, err := r.Load()
	if err != nil {
		return err
	}

	// 根据 key 设置对应配置
	switch key {
	case "first_run":
		if v, ok := value.(bool); ok {
			config.FirstRun = v
		}
	case "index_paths":
		if v, ok := value.(model.IndexPathConfig); ok {
			config.IndexPaths = v
		}
	case "index_strategy":
		if v, ok := value.(string); ok {
			config.IndexStrategy = v
		}
	case "thread_count":
		if v, ok := value.(int); ok {
			config.ThreadCount = v
		}
	case "database":
		if v, ok := value.(model.DatabaseConfig); ok {
			config.Database = v
		}
	case "watcher_enabled":
		if v, ok := value.(bool); ok {
			config.WatcherEnabled = v
		}
	case "watcher_interval":
		if v, ok := value.(int); ok {
			config.WatcherInterval = v
		}
	case "watcher_paths":
		if v, ok := value.([]string); ok {
			config.WatcherPaths = v
		}
	}

	return r.Save(config)
}