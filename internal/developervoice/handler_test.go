package developervoice_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/RoundpenAI/roundpen/internal/api/auth"
	"github.com/RoundpenAI/roundpen/internal/developervoice"
	"github.com/RoundpenAI/roundpen/internal/httpx"
	"github.com/RoundpenAI/roundpen/internal/storage"
)

type fakeInstall struct{}

func (fakeInstall) MintToken() (string, error) { return "rp1.test.1.sig", nil }
func (fakeInstall) PublicKeyHex() string       { return "abc" }

func TestDeveloperVoiceProxy(t *testing.T) {
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/developer-voice" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer rp1.test.1.sig" {
			http.Error(w, "auth", http.StatusUnauthorized)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"title": "Hi",
			"blocks": []map[string]string{
				{"type": "markdown", "body": "Thanks for using Roundpen."},
			},
		})
	}))
	defer relay.Close()

	mux := http.NewServeMux()
	(&developervoice.Handler{
		Relay:   relay.URL,
		Install: fakeInstall{},
		HTTP:    relay.Client(),
	}).Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/v1/developer-voice", nil)
	req = req.WithContext(auth.WithUser(req.Context(), &storage.User{Username: "u1"}))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	var out struct {
		Voice *developervoice.Voice `json:"voice"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Voice == nil || out.Voice.Title != "Hi" {
		t.Fatalf("voice=%+v", out.Voice)
	}
}

func TestDeveloperVoiceEmpty(t *testing.T) {
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"blocks": []any{}})
	}))
	defer relay.Close()

	mux := http.NewServeMux()
	(&developervoice.Handler{
		Relay:   relay.URL,
		Install: fakeInstall{},
		HTTP:    relay.Client(),
	}).Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/v1/developer-voice", nil)
	req = req.WithContext(auth.WithUser(req.Context(), &storage.User{Username: "u1"}))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	var out struct {
		Voice *developervoice.Voice `json:"voice"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out.Voice != nil {
		t.Fatalf("expected nil voice, got %+v", out.Voice)
	}
}