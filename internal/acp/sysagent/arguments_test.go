package sysagent

import "testing"

func TestToolArguments(t *testing.T) {
	for _, s := range []string{`{"command":"pwd","command":null}`, `{"Command":"pwd","command":"ls"}`, `[]`, `null`, `{}` + "{}", `{"command":`} {
		if _, err := toolArguments([]byte(s)); err == nil {
			t.Errorf("accepted ambiguous tool input: %s", s)
		}
	}
	if args, err := toolArguments([]byte(`{"command":"pwd","workdir":"src"}`)); err != nil || args["command"] != "pwd" {
		t.Fatalf("valid input: %v, %v", args, err)
	}
}
