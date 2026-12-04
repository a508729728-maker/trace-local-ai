package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
	"github.com/a508729728-maker/trace-local-ai/internal/skills"
)

// skillTestGateway 最小 HookGateway 假实现（按事件返回预置 JSON）。
type skillTestGateway struct {
	responses map[string][]byte
	calls     map[string]int
}

func newSkillTestGateway() *skillTestGateway {
	return &skillTestGateway{responses: map[string][]byte{}, calls: map[string]int{}}
}

func (g *skillTestGateway) TriggerHook(event string, params []byte) []byte {
	g.calls[event]++
	if raw, ok := g.responses[event]; ok {
		return raw
	}
	return []byte(`{"status":"error","error":"no hook"}`)
}

func (g *skillTestGateway) HasHooks(event string) bool {
	_, ok := g.responses[event]
	return ok
}

func (g *skillTestGateway) ListHooks() map[string][]*plugin.Hook { return nil }

func (g *skillTestGateway) GetPluginIDForEvent(event string) string { return "skills" }

func TestSkillProviderListFiltersDisabled(t *testing.T) {
	gw := newSkillTestGateway()
	gw.responses[plugin.HookSkillList] = []byte(`{"status":"ok","skills":[
		{"id":"weather","name":"天气","description":"查天气","enabled":true},
		{"id":"report","name":"周报","description":"写周报","enabled":false}
	]}`)
	p := newPluginSkillProvider(gw).(*pluginSkillProvider)
	entries, err := p.List(context.Background())
	if err != nil {
		t.Fatalf("List error: %v", err)
	}
	if len(entries) != 1 || entries[0].ID != "weather" {
		t.Fatalf("unexpected entries: %+v", entries)
	}
}

func TestSkillProviderFiltersUnknownActions(t *testing.T) {
	gw := newSkillTestGateway()
	gw.responses[plugin.HookSkillList] = []byte(`{"status":"ok","skills":[
		{"id":"report","name":"周报","enabled":true,"actions":["search_files","run_shell","READ_FILE","python"]}
	]}`)
	p := newPluginSkillProvider(gw).(*pluginSkillProvider)
	entries, err := p.List(context.Background())
	if err != nil {
		t.Fatalf("List error: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("unexpected entries: %+v", entries)
	}
	want := []string{"search_files", "read_file"}
	if strings.Join(entries[0].Actions, ",") != strings.Join(want, ",") {
		t.Fatalf("actions = %v, want %v", entries[0].Actions, want)
	}
}

func TestSkillProviderCacheTTL(t *testing.T) {
	gw := newSkillTestGateway()
	gw.responses[plugin.HookSkillList] = []byte(`{"status":"ok","skills":[{"id":"a","enabled":true}]}`)
	p := newPluginSkillProvider(gw).(*pluginSkillProvider)
	now := time.Unix(100, 0)
	p.now = func() time.Time { return now }

	if _, err := p.List(context.Background()); err != nil {
		t.Fatal(err)
	}
	gw.responses[plugin.HookSkillList] = []byte(`{"status":"ok","skills":[]}`)
	entries, err := p.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("cache should be hit, got %+v", entries)
	}
	now = now.Add(skillCatalogTTL + time.Second)
	entries, err = p.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("cache should expire, got %+v", entries)
	}
}

func TestSkillProviderAbsentPlugin(t *testing.T) {
	p := newPluginSkillProvider(newSkillTestGateway()).(*pluginSkillProvider)
	if _, err := p.List(context.Background()); err == nil {
		t.Fatal("expected error when plugin absent")
	}
	if _, err := p.Load(context.Background(), "x"); err == nil {
		t.Fatal("expected error when plugin absent")
	}
}

func TestSkillProviderLoad(t *testing.T) {
	gw := newSkillTestGateway()
	gw.responses[plugin.HookSkillContent] = []byte(`{"status":"ok","id":"weather","content":"按说明执行"}`)
	p := newPluginSkillProvider(gw).(*pluginSkillProvider)
	content, err := p.Load(context.Background(), "weather")
	if err != nil {
		t.Fatalf("Load error: %v", err)
	}
	if content != "按说明执行" {
		t.Fatalf("unexpected content: %q", content)
	}
}

func TestSkillProviderLoadErrorJSON(t *testing.T) {
	gw := newSkillTestGateway()
	gw.responses[plugin.HookSkillContent] = []byte(`{"status":"error","error":"技能未启用"}`)
	p := newPluginSkillProvider(gw).(*pluginSkillProvider)
	if _, err := p.Load(context.Background(), "weather"); err == nil {
		t.Fatal("expected error from plugin error JSON")
	}
}

// fakeRemoteProvider 直接返回预置技能（不依赖插件 RPC）。
type fakeRemoteProvider struct {
	entries []skills.RemoteSkillInfo
	body    string
	err     error
}

func (f *fakeRemoteProvider) List(ctx context.Context) ([]skills.RemoteSkillInfo, error) {
	return f.entries, f.err
}

func (f *fakeRemoteProvider) Load(ctx context.Context, id string) (string, error) {
	return f.body, f.err
}
