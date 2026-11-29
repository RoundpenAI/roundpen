package developervoice

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/RoundpenAI/roundpen/internal/api/auth"
	"github.com/RoundpenAI/roundpen/internal/httpx"
)

// InstallSigner mints the rp1 credential the cloud relay uses to recognize this install.
type InstallSigner interface {
	MintToken() (string, error)
	PublicKeyHex() string
}

// Handler proxies optional developer-facing copy from the auth relay.
type Handler struct {
	Relay   string
	Install InstallSigner
	HTTP    *http.Client
}

// Voice is JSON returned by the relay (blocks may include donations, contact, etc.).
type Voice struct {
	Version int             `json:"version,omitempty"`
	Title   string          `json:"title,omitempty"`
	Intro   string          `json:"intro,omitempty"`
	Blocks  []map[string]any `json:"blocks,omitempty"`
}

// Mount registers GET /v1/developer-voice for signed-in console users.
func (h *Handler) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/developer-voice", h.get)
}

func (h *Handler) cloudOn() bool {
	return h != nil && strings.TrimSpace(h.Relay) != "" && h.Install != nil
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	if auth.GetUser(r.Context()) == nil {
		httpx.WriteErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	voice, ok := h.fetch(r.Context())
	if !ok {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"voice": nil})
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"voice": voice})
}

func (h *Handler) fetch(ctx context.Context) (*Voice, bool) {
	if !h.cloudOn() {
		return nil, false
	}
	token, err := h.Install.MintToken()
	if err != nil {
		return nil, false
	}
	base := strings.TrimRight(strings.TrimSpace(h.Relay), "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1/developer-voice", nil)
	if err != nil {
		return nil, false
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Roundpen-Install-Pub", h.Install.PublicKeyHex())

	client := h.HTTP
	if client == nil {
		client = &http.Client{Timeout: 12 * time.Second}
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, false
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil || res.StatusCode != http.StatusOK {
		return nil, false
	}
	var voice Voice
	if err := json.Unmarshal(raw, &voice); err != nil {
		return nil, false
	}
	if voice.Title == "" && voice.Intro == "" && len(voice.Blocks) == 0 {
		return nil, false
	}
	return &voice, true
}