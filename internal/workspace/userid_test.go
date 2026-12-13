package workspace

import (
	"strings"
	"testing"
)

func TestUserWorkspaceID(t *testing.T) {
	seen := map[string]bool{}
	for _, login := range []string{"Mike.Chen", "mike.chen", "mike-chen", "mike_chen", strings.Repeat("a", 40), strings.Repeat("a", 41)} {
		id := UserWorkspaceID(login)
		if seen[id] || id != UserWorkspaceID(login) {
			t.Fatalf("non-unique or unstable workspace ID for %q", login)
		}
		seen[id] = true
	}
}

func TestAgentSandboxID(t *testing.T) {
	if AgentSandboxID("alice") == AgentSandboxID("alice") {
		t.Fatal("instance IDs must be unique even on replacement")
	}
}
