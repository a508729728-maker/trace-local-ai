package skills

import (
	"reflect"
	"testing"
)

func TestNormalizeSkillActionsFiltersWhitelist(t *testing.T) {
	allowed, dropped := NormalizeSkillActions([]string{"search_files", "run_shell", " READ_FILE ", "python", "", "search_files"})
	wantAllowed := []string{"search_files", "read_file"}
	wantDropped := []string{"run_shell", "python"}
	if !reflect.DeepEqual(allowed, wantAllowed) {
		t.Fatalf("allowed = %v, want %v", allowed, wantAllowed)
	}
	if !reflect.DeepEqual(dropped, wantDropped) {
		t.Fatalf("dropped = %v, want %v", dropped, wantDropped)
	}
}

func TestNormalizeSkillActionsCapped(t *testing.T) {
	all := AllowedSkillActions()
	if len(all) != MaxSkillActions {
		t.Fatalf("whitelist size = %d, want %d", len(all), MaxSkillActions)
	}
	// 全部白名单动作 + 1 个重复项：结果不超上限且去重。
	allowed, _ := NormalizeSkillActions(append(all, all[0]))
	if len(allowed) != MaxSkillActions {
		t.Fatalf("allowed size = %d, want %d", len(allowed), MaxSkillActions)
	}
}

func TestIsAllowedSkillAction(t *testing.T) {
	if !IsAllowedSkillAction("Search_Files") {
		t.Fatal("whitelist lookup should be case-insensitive")
	}
	if IsAllowedSkillAction("run_shell") {
		t.Fatal("shell must not be an allowed skill action")
	}
}
