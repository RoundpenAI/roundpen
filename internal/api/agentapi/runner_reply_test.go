package agentapi

import (
	"encoding/json"
	acpclient "github.com/RoundpenAI/roundpen/internal/acp/client"
	"github.com/RoundpenAI/roundpen/internal/agentsession"
	"testing"
)

func TestAssistantReplyBoundary(t *testing.T) {
	prefix := "  先检查一下 🔍\n"
	reply, meta := assistantReply(prefix+"\n  已完成。  ", len(prefix), "end_turn")
	offset, ok := meta["answerStart"].(int)
	if !ok || reply != "先检查一下 🔍\n\n  已完成。" || string([]rune(reply)[offset:]) != "已完成。" {
		t.Fatalf("reply=%q meta=%v", reply, meta)
	}
	_, meta = assistantReply(prefix+"  ", len(prefix), "end_turn")
	if meta["answerStart"] != len([]rune("先检查一下 🔍")) {
		t.Fatalf("progress without an answer: %v", meta)
	}
	for _, raw := range []string{"", "  ", "只有一段"} {
		_, meta := assistantReply(raw, 0, "cancelled")
		if _, ok := meta["answerStart"]; ok || meta["stopReason"] != "cancelled" {
			t.Fatalf("raw=%q meta=%v", raw, meta)
		}
	}
}

func TestSkillRunKeepsDisplayOnRetry(t *testing.T) {
	r, store := commandTestRunner(t)
	client := newStreamClient(4)
	r.subscribe(client)
	defer r.unsubscribe(client)
	const display, expanded = "/review 文件", "expanded skill instructions"
	meta := map[string]any{"type": "user", "display": display}
	run, err := r.beginTrackedRun(r.ctx, expanded, "", "", meta)
	if err != nil {
		t.Fatal(err)
	}
	check := func(id string) {
		t.Helper()
		frame := (<-client.ch).(streamOut)
		if frame.Event.(map[string]any)["text"] != display {
			t.Fatal("expected the typed command on the stream")
		}
		saved, err := store.GetRun(r.ctx, r.session.UserID, id)
		if err != nil || saved.Display != display || saved.Prompt != expanded {
			t.Fatalf("run=%+v error=%v", saved, err)
		}
	}
	check(run.ID)
	if _, err := store.FinishRun(r.ctx, run.ID, "finished", run.Git, nil); err != nil {
		t.Fatal(err)
	}
	retry, err := r.beginTrackedRun(r.ctx, display, "", run.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	check(retry.ID)
}

func TestToolProgressUsesOnlyNewPublicText(t *testing.T) {
	r := &runner{}
	r.reply.WriteString("  先检查 🔍 ")
	r.thought.WriteString("private")
	if got := r.takeProgressLocked(); got != "先检查 🔍" {
		t.Fatal(got)
	}
	if got := r.takeProgressLocked(); got != "" {
		t.Fatal("repeated progress", got)
	}
	r.reply.WriteString("再验证")
	if got := r.takeProgressLocked(); got != "再验证" {
		t.Fatal(got)
	}
	r.reply.WriteString("完成")
	reply, meta := assistantReply(r.reply.String(), r.answerStart, "end_turn")
	if string([]rune(reply)[meta["answerStart"].(int):]) != "完成" {
		t.Fatal(reply, meta)
	}
}

func TestStoredInterleavedProgress(t *testing.T) {
	r, _ := commandTestRunner(t)
	_, err := r.beginTrackedRun(r.ctx, "request", "", "", map[string]string{"type": "user"})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []acpclient.Event{
		{Type: "agent_message", Text: "first"},
		{Type: "tool_call", ToolID: "a", Title: "Bash", Status: "pending"},
		{Type: "agent_thought", Text: "hidden"},
		{Type: "agent_message", Text: "second"},
		{Type: "tool_call_update", ToolID: "a", Status: "completed"},
		{Type: "tool_call", ToolID: "b", Title: "Bash", Status: "completed"},
		{Type: "agent_message", Text: "done"},
	} {
		r.onEvent(e)
	}
	var texts []string
	for _, row := range r.testRows(t) {
		if row.Role != agentsession.RoleTool {
			continue
		}
		var meta agentsession.ToolMeta
		if err := json.Unmarshal(row.Meta, &meta); err != nil {
			t.Fatal(err)
		}
		texts = append(texts, meta.Progress)
	}
	if len(texts) != 2 || texts[0] != "first" || texts[1] != "second" || r.reply.String()[r.answerStart:] != "done" {
		t.Fatal(texts)
	}
}
