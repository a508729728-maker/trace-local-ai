package plugin

import (
	"testing"

	pkgerrors "github.com/a508729728-maker/trace-local-ai/internal/errors"
)

// TestAuthorizeDataCaller Token→plugin_id 绑定校验（42904 语义）。
func TestAuthorizeDataCaller(t *testing.T) {
	s := &ParentRPCService{
		tokens: map[string]bool{
			"bound":   true,
			"unbound": true,
		},
		tokenPlugins: map[string]string{
			"bound": "nav",
		},
	}

	cases := []struct {
		name      string
		token     string
		requested string
		wantID    string
		wantCode  int
	}{
		{"bound and matched", "bound", "nav", "nav", 0},
		{"bound but spoofed", "bound", "clipboard", "", pkgerrors.ErrDataSourceMismatch},
		{"missing plugin_id", "bound", "", "", pkgerrors.ErrDataSourceMismatch},
		{"unbound token", "unbound", "nav", "", pkgerrors.ErrDataSourceMismatch},
		{"invalid token", "forged", "nav", "", pkgerrors.CodePermissionDenied},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			gotID, err := s.authorizeDataCaller(c.token, c.requested)
			if c.wantCode == 0 {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if gotID != c.wantID {
					t.Fatalf("plugin id = %q, want %q", gotID, c.wantID)
				}
				return
			}
			if pkgerrors.GetCode(err) != c.wantCode {
				t.Fatalf("code = %d, want %d (err=%v)", pkgerrors.GetCode(err), c.wantCode, err)
			}
		})
	}
}
