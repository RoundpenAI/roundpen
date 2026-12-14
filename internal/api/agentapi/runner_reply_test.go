package agentapi

import "testing"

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
