package builtin

import (
	"sync"

	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
)

type PluginFactory func() plugin.Plugin

var (
	registry   = make(map[string]PluginFactory)
	registryMu sync.RWMutex
)

func init() {
	plugin.BuiltinFactoryLookup = func(pluginID string) (func() plugin.Plugin, error) {
		registryMu.RLock()
		defer registryMu.RUnlock()

		factory, ok := registry[pluginID]
		if !ok {
			return nil, nil
		}

		return factory, nil
	}
}

// Register 注册内置插件工厂
func Register(pluginID string, factory PluginFactory) {
	registryMu.Lock()
	defer registryMu.Unlock()

	registry[pluginID] = factory
}

// Get 获取内置插件工厂
func Get(pluginID string) (PluginFactory, error) {
	registryMu.RLock()
	defer registryMu.RUnlock()

	factory, ok := registry[pluginID]
	if !ok {
		return nil, nil
	}

	return factory, nil
}

// List 列出所有已注册的内置插件 ID
func List() []string {
	registryMu.RLock()
	defer registryMu.RUnlock()

	ids := make([]string, 0, len(registry))
	for id := range registry {
		ids = append(ids, id)
	}
	return ids
}
