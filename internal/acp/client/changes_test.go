package client

import (
	acp "github.com/coder/acp-go-sdk"
	"testing"
)

func TestSessionUpdatePreservesPlanAndDiff(t *testing.T) {
	b := &Bridge{}
	var got Event
	b.SetOnEvent(func(e Event) { got = e })
	send := func(u acp.SessionUpdate) {
		if err := b.SessionUpdate(t.Context(), acp.SessionNotification{SessionId: "s", Update: u}); err != nil {
			t.Fatal(err)
		}
	}
	send(acp.UpdatePlan(acp.PlanEntry{Content: "verify", Status: "in_progress"}))
	if len(got.Steps) != 1 || got.Steps[0].Content != "verify" {
		t.Fatal(got)
	}
	send(acp.UpdateToolCall("t", acp.WithUpdateContent([]acp.ToolCallContent{acp.ToolDiffContent("file.go", "after", "before")}), acp.WithUpdateLocations([]acp.ToolCallLocation{{Path: "other.go"}})))
	if len(got.Changes) != 2 || *got.Changes[0].After != "after" || got.Changes[1].Path != "other.go" {
		t.Fatal(got)
	}
}
