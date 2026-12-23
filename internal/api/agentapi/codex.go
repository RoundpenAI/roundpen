package agentapi

import (
	"encoding/json"
	"net/http"

	"github.com/RoundpenAI/roundpen/internal/acp/opencode"
	"github.com/RoundpenAI/roundpen/internal/api/auth"
	"github.com/RoundpenAI/roundpen/internal/httpx"
)

func (h *Handler) codexAccount(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	user := auth.GetUser(r.Context())
	if user == nil {
		httpx.WriteErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var connected bool
	var err error
	switch r.Method {
	case http.MethodGet:
		connected, err = h.OpenCode.CodexConnected(r.Context(), user.Username)
	case http.MethodPut:
		var in struct {
			Auth string `json:"auth"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*opencode.MaxCodexAuth)).Decode(&in) != nil {
			httpx.WriteErr(w, http.StatusBadRequest, opencode.ErrCodexAuth.Error())
			return
		}
		err = h.OpenCode.SaveCodex(r.Context(), user.Username, in.Auth)
		connected = err == nil
	case http.MethodDelete:
		err = h.OpenCode.DisconnectCodex(r.Context(), user.Username)
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err.Error())
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"connected": connected})
}
