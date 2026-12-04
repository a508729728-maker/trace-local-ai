package plugin

import (
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

type fakeNavSiteSink struct {
	scope      string
	categoryID int64
	sites      int
}

func (f *fakeNavSiteSink) ReplaceNavSites(scope string, categoryID int64, groups []model.NavSiteGroup) (int, error) {
	f.scope = scope
	f.categoryID = categoryID
	for _, g := range groups {
		f.sites += len(g.Sites)
	}
	return f.sites, nil
}

// PushNavSites 的边界：token 校验 + nav 白名单 + 写入注入端
func TestParentRPCPushNavSitesAuthAndWhitelist(t *testing.T) {
	sink := &fakeNavSiteSink{}
	svc := &ParentRPCService{
		tokens:  map[string]bool{"tok": true},
		manager: &Manager{navSiteSink: sink},
	}
	args := &PushNavSitesArgs{
		Token:      "bad",
		Plugin:     "nav",
		Scope:      "all",
		Groups:     []model.NavSiteGroup{{ID: 1, Name: "开发", Sites: []model.SearchItem{{Title: "GitHub", Payload: "https://github.com"}}}},
		CategoryID: 0,
	}
	var reply PushNavSitesReply

	if err := svc.PushNavSites(args, &reply); err == nil {
		t.Fatal("invalid token should be rejected")
	}

	args.Token = "tok"
	args.Plugin = "notes"
	if err := svc.PushNavSites(args, &reply); err == nil {
		t.Fatal("non-nav plugin should be rejected")
	}

	args.Plugin = "nav"
	if err := svc.PushNavSites(args, &reply); err != nil {
		t.Fatalf("push nav sites: %v", err)
	}
	if reply.Accepted != 1 || reply.Total != 1 {
		t.Fatalf("reply = %+v, want accepted=1 total=1", reply)
	}
	if sink.scope != "all" || sink.sites != 1 {
		t.Fatalf("sink = %+v", sink)
	}
}
