package tools_test

import (
	"testing"

	"github.com/RoundpenAI/roundpen/internal/acp/sysagent/tools"
)

func TestSteerWatchNotifyAndReset(t *testing.T) {
	w := tools.NewSteerWatch()
	if w.Pending() {
		t.Fatal("fresh watch should be idle")
	}
	w.Notify()
	if !w.Pending() {
		t.Fatal("Notify should mark the watch pending")
	}
	select {
	case <-w.C():
	default:
		t.Fatal("C should be closed after Notify")
	}
	w.Notify()
	w.Reset()
	if w.Pending() {
		t.Fatal("Reset should clear the pending steer")
	}
	w.Notify()
	if !w.Pending() {
		t.Fatal("watch should accept a later steer")
	}
}
