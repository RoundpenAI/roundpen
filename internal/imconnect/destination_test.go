package imconnect

import (
	"path/filepath"
	"testing"

	"github.com/RoundpenAI/roundpen/internal/assistant"
	"github.com/chenhg5/cc-connect/core"
)

func TestPinChat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.json")
	sm := core.NewSessionManager(path)
	sm.GetOrCreateActive("feishu:chat01:user1")
	sm.GetOrCreateActive("weixin:dm:user2")
	sm.Save()
	wx, fs := &fakePlatform{name: "weixin"}, &fakePlatform{name: "feishu"}
	e := &Engine{platforms: []core.Platform{wx, fs}, sessions: path}
	a := &assistant.Assistant{ID: "assistant", ImChannels: assistant.ImChannels{"feishu": {Enabled: true, AppID: "app"}, "weixin": {Enabled: true, Token: "first"}}}
	d := targets(a, e)
	if len(d) != 2 {
		t.Fatal(len(d))
	}
	id := d[0].ID
	sm.GetOrCreateActive("weixin:dm:user3")
	sm.Save()
	if err := sendDestination(t.Context(), targets(a, e), id, "update"); err != nil || wx.key != "weixin:dm:user2" || fs.sent != "" {
		t.Fatal("wrong chat", err)
	}
	a.ImChannels["weixin"] = assistant.ImChannel{Enabled: true, Token: "replacement"}
	if sendDestination(t.Context(), targets(a, e), id, "oops") == nil || wx.sent != "update" {
		t.Fatal("not revoked")
	}
}
