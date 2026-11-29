package llmgw

import (
	"net/http"
	"testing"
)

func TestUsageTapSSE(t *testing.T) {
	tap := newUsageTap()
	chunk := []byte("data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5,\"total_tokens\":15}}\n\n")
	if _, err := tap.Write(chunk); err != nil {
		t.Fatal(err)
	}
	tap.Finish()
	u := tap.Usage()
	if u.Total != 15 || u.Prompt != 10 || u.Completion != 5 {
		t.Fatalf("usage=%+v", u)
	}
}

func TestUsageTapJSONBody(t *testing.T) {
	tap := newUsageTap()
	body := []byte(`{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":3,"completion_tokens":7,"total_tokens":10}}`)
	if _, err := tap.Write(body); err != nil {
		t.Fatal(err)
	}
	tap.Finish()
	if tap.Usage().Total != 10 {
		t.Fatalf("got %d", tap.Usage().Total)
	}
}

func TestRelayUserID(t *testing.T) {
	req, _ := http.NewRequest(http.MethodPost, "http://x/", nil)
	req.Header.Set("X-Roundpen-User", "alice")
	if got := relayUserID(req, VirtualKey{Name: "roundpen-internal"}); got != "alice" {
		t.Fatalf("header: got %q", got)
	}
	if got := relayUserID(req, VirtualKey{Name: "agent-bob"}); got != "alice" {
		t.Fatalf("header wins: got %q", got)
	}
	req2, _ := http.NewRequest(http.MethodPost, "http://x/", nil)
	if got := relayUserID(req2, VirtualKey{Name: "agent-bob"}); got != "bob" {
		t.Fatalf("agent name: got %q", got)
	}
}