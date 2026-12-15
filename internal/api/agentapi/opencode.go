package agentapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/RoundpenAI/roundpen/internal/acp/opencode"
	"github.com/RoundpenAI/roundpen/internal/api/auth"
	"github.com/RoundpenAI/roundpen/internal/httpx"
)

func (h *Handler) openCodeGo(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	user := auth.GetUser(r.Context())
	if user == nil {
		httpx.WriteErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var u *opencode.Usage
	var err error
	switch r.Method {
	case http.MethodGet:
		_, u, err = h.OpenCode.Check(r.Context(), user.Username)
		if errors.Is(err, opencode.ErrMissing) {
			err = nil
		}
	case http.MethodPut:
		var in struct {
			APIKey string `json:"apiKey"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&in) != nil {
			httpx.WriteErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		u, err = h.OpenCode.Connect(r.Context(), user.Username, strings.TrimSpace(in.APIKey))
	case http.MethodDelete:
		err = h.OpenCode.Disconnect(r.Context(), user.Username)
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err.Error())
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"connected": u != nil, "usage": u, "models": opencode.GoModels})
}
