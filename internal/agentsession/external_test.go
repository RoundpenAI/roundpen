package agentsession

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestOpenCodeHistoryBoundaries(t *testing.T) {
	meta := json.RawMessage(`{"executor":"opencode","continueChat":true}`)
	previous := &Message{Role: RoleUser, RunID: "first", Content: "去哪里", RunStatus: "finished", Meta: meta}
	answer := &Message{Role: RoleAssistant, RunID: "first", Content: "private苏州", Meta: json.RawMessage(`{"answerStart":7}`)}
	current := &Message{Role: RoleUser, RunID: "next", Content: "current", Meta: meta}
	get := func(rows ...*Message) string { return OpenCodeHistory(rows, "next", "opencode", "") }
	got := get(previous, &Message{Role: RoleTool, RunID: "first", Content: "private"}, answer, current)
	if !strings.Contains(got, "苏州") || !strings.Contains(got, "去哪里") || strings.Contains(got, "private") || strings.Contains(got, "current") {
		t.Fatal(got)
	}
	for _, barrier := range []*Message{
		{Role: RoleEvent, Meta: json.RawMessage(`{"type":"clear"}`)},
		{Role: RoleUser, RunID: "other", Meta: json.RawMessage(`{"executor":"opencode-go/kimi-k3","continueChat":true}`)},
		{Role: RoleUser, RunID: "other", Meta: json.RawMessage(`{"executor":"opencode"}`)},
		{Role: RoleUser, RunID: "other", Meta: meta, Repository: "another"},
		{Role: RoleUser, RunID: "other", Meta: json.RawMessage(`{"type":"user"}`)},
	} {
		if got := get(previous, answer, barrier, current); got != "" {
			t.Errorf("crossed boundary: %s", got)
		}
	}
	if get(previous, answer) != "" || get(answer, current) != "" {
		t.Fatal("partial turn leaked")
	}
	previous.RunStatus = "cancelled"
	if get(previous, answer, current) != "" {
		t.Fatal("cancelled turn leaked")
	}
	previous.RunStatus = "finished"
	previous.Content = strings.Repeat("x", 33<<10)
	if get(previous, answer, current) != "" {
		t.Fatal("history not bounded")
	}
}

func TestModelRunHistory(t *testing.T) {
	const executor = "model-system/deepseek/ds/deepseek-flash"
	meta := json.RawMessage(`{"executor":"model-system/deepseek/ds/deepseek-flash","continueChat":true}`)
	rows := []*Message{
		{Role: RoleUser, RunID: "other", Content: "private", Meta: meta},
		{Role: RoleAssistant, RunID: "other", Content: "private"},
		{Role: RoleUser, RunID: "r", Content: "question", Meta: meta},
		{Role: RoleTool, RunID: "r", Content: "private"},
		{Role: RoleAssistant, RunID: "r", Content: "private回答", Meta: json.RawMessage(`{"answerStart":7}`)},
		{Role: RoleUser, RunID: "r", Content: "current", Meta: meta},
	}
	got := ModelRunHistory(rows, "r", executor)
	if !strings.Contains(got, "回答") || !strings.Contains(got, "question") || strings.Contains(got, "private") || strings.Contains(got, "current") {
		t.Fatal(got)
	}
	if ModelRunHistory(rows, "r", "another") != "" {
		t.Fatal("leaked history")
	}
}
