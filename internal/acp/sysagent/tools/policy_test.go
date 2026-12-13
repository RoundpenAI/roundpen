package tools

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/RoundpenAI/roundpen/internal/policy"
)

func TestToolExecutionPolicy(t *testing.T) {
	p := &policy.Profile{
		NetworkTier: policy.NetworkDevSites, NetworkAllowlist: []string{"example.org"},
		DirectoryGrants: []policy.DirGrant{{Path: "/host", Mode: "readwrite"}},
	}
	actor := Actor{Username: "owner"}
	r := NewRegistry()
	r.BindPolicy("chat", func(ctx context.Context, owner, id string) (*policy.Profile, error) {
		if owner != "owner" || id != "chat" {
			return nil, errors.New("wrong actor or session")
		}
		return p, nil
	}, nil)
	calls := 0
	for _, test := range []struct {
		name, args     string
		shell, browser bool
		denied         string
	}{
		{"Bash", `{"command":"pwd"}`, false, true, "capability"},
		{"Grep", `{"pattern":"abc"}`, false, false, "capability"},
		{"Glob", `{"pattern":"*"}`, false, false, "capability"},
		{"Bash", `{"workdir":".."}`, true, false, "directory"},
		{"Bash", `{"workdir":"src"}`, true, false, ""},
		{"Read", `{"file_path":"../../etc/passwd"}`, true, false, "directory"},
		{"Write", `{"file_path":"/host/file"}`, true, false, "directory"},
		{"Edit", `{"file_path":"/workspace/file"}`, false, false, ""},
		{"browser_snapshot", `{}`, true, false, "capability"},
		{"browser_explore", `{"url":"file:///etc/hosts"}`, false, true, "network"},
		{"browser_navigate", `{"url":"https://example.org.attacker.test"}`, false, true, "network"},
		{"browser_navigate", `{"url":"https://sub.example.org/path"}`, false, true, ""},
		{"browser_evaluate", `{}`, false, true, "network"},
		{"unknown", `{}`, true, true, "capability"},
	} {
		p.Capabilities = policy.Caps{Shell: test.shell, Browser: test.browser}
		before := calls
		r.Register(Tool{Name: test.name, Call: func(ctx context.Context, _ Actor, _ json.RawMessage) (string, error) {
			calls++
			if policy.FromContext(ctx) != p {
				t.Fatal("missing profile")
			}
			return "", nil
		}})
		_, err := r.Call(t.Context(), actor, test.name, json.RawMessage(test.args))
		if test.denied == "" {
			if err != nil || calls != before+1 {
				t.Errorf("%s expected one call: %v", test.name, err)
			}
		} else {
			var denial policy.Denied
			if !errors.As(err, &denial) || denial.Dimension != test.denied || calls != before {
				t.Errorf("%s %q expected denial %q: %v, calls=%d", test.name, test.args, test.denied, err, calls-before)
			}
		}
	}
}

func TestOfflineTools(t *testing.T) {
	p := &policy.Profile{NetworkTier: policy.NetworkNone, Capabilities: policy.Caps{Shell: true, Browser: true}}
	if d := checkTool(p, "browser_click", nil); d.Allowed {
		t.Fatal("offline browser access")
	}
	if d := checkTool(p, "Bash", nil); !d.Allowed {
		t.Fatal("offline shell unavailable")
	}
}

func TestInteractiveBrowserToolsNeedApproval(t *testing.T) {
	r := NewRegistry()
	RegisterBrowser(r, &BrowserBinder{})
	for _, tool := range r.List() {
		if tool.Name != "browser_snapshot" && tool.Name != "browser_screenshot" && !tool.Mutating {
			t.Errorf("unapproved browser input: %s", tool.Name)
		}
	}
}
