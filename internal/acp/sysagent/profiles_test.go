package sysagent

import (
	"strings"
	"testing"
)

func TestSystemPromptForProfile(t *testing.T) {
	cases := map[string][]string{
		ProfileCoordinator: {
			"Project Coordinator", "DelegateProjectWork", "implementer", "no Bash",
			"Forbidden substitutes", "UI/frontend",
		},
		ProfileImplementer: {"Project Implementer", "Do not replan", "browser_*", ".roundpen/tools"},
		ProfileReviewer:    {"Project Reviewer", "do not implement"},
		ProfileTester:      {"Project Tester", "pass/fail", "browser_*", "WebFetch", ".roundpen/tools"},
		ProfileDefault:     {"Roundpen System Agent", "Workspace tools", "Do NOT use Markdown tables"},
	}
	for profile, needles := range cases {
		got := systemPromptForProfile(profile)
		for _, n := range append(needles, "color:green", "color:red", "> [!WARNING]\n> ") {
			if !strings.Contains(got, n) {
				t.Fatalf("profile %q missing %q", profile, n)
			}
		}
	}
}
