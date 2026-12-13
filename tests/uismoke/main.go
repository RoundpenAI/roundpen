// Command uismoke serves the environment API and fixtures for UI smoke tests.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"

	"github.com/RoundpenAI/roundpen/internal/api/auth"
	"github.com/RoundpenAI/roundpen/internal/api/envapi"
	"github.com/RoundpenAI/roundpen/internal/config"
	"github.com/RoundpenAI/roundpen/internal/hostsetup"
	"github.com/RoundpenAI/roundpen/internal/sandbox"
	"github.com/RoundpenAI/roundpen/internal/storage"
	"github.com/RoundpenAI/roundpen/internal/userenv"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:19021", "HTTP listen address")
	flag.Parse()

	hash, err := auth.HashPassword("adminadmin")
	if err != nil {
		log.Fatal(err)
	}
	users := storage.NewMemoryUserStore()
	if err := users.Upsert(context.Background(), storage.User{
		Username:     "admin",
		Email:        "admin@roundpen.test",
		FullName:     "Admin",
		OrgName:      "Roundpen",
		APIKey:       "rp-uismoke",
		Role:         storage.RoleAdmin,
		PasswordHash: hash,
	}); err != nil {
		log.Fatal(err)
	}
	sessions := storage.NewMemorySessionStore()

	envs := &slotEnvs{}
	mux := http.NewServeMux()
	auth.Mount(mux, users, sessions, func() bool { return false })
	(&envapi.Handler{Envs: envs}).Mount(mux)
	// Exercise the real setup planner without calling a model or installing software.
	(&hostsetup.Handler{
		Cfg: &config.Config{LLMGW: config.LLMGWConfig{
			Enabled: true, DefaultModel: "smoke",
			OpenAI: &config.LLMGWUpstream{BaseURL: "https://example.invalid", APIKey: "smoke"},
		}},
		Svc: &hostsetup.Service{
			Facts: func() hostsetup.HostFacts { return hostsetup.HostFacts{DockerReady: true} },
		},
	}).Mount(mux)
	mux.HandleFunc("GET /v1/me/git-credentials", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"credentials": []any{}})
	})
	mux.HandleFunc("GET /v1/me/assist-tickets/pending", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"count": 0, "tickets": []any{}})
	})
	mux.HandleFunc("GET /v1/assistants", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"assistants": []any{}})
	})
	mux.HandleFunc("POST /v1/assistants", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"id": "assistant-1"})
	})
	mux.HandleFunc("POST /v1/assistants/assistant-1/ensure-session", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"sessionId": "session-1"})
	})
	mux.HandleFunc("GET /v1/agent-sessions/session-1", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"id": "session-1", "assistantId": "assistant-1", "status": "idle"})
	})
	mux.HandleFunc("GET /v1/agent-sessions/session-1/messages", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"messages": []any{}})
	})
	mux.HandleFunc("GET /v1/ready", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ready"}`))
	})
	mux.HandleFunc("GET /v1/agents", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{
			"agents": []map[string]any{{
				"id": "sysadmin", "name": "Sysadmin", "enabled": true, "mode": "local",
			}},
		})
	})
	mux.HandleFunc("GET /v1/agent-sessions", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"sessions": []any{}})
	})
	mux.HandleFunc("GET /v1/browser-tasks", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"tasks": []any{}})
	})
	mux.HandleFunc("GET /v1/templates", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, []map[string]any{{
			"templateID": "tpl-agent", "buildID": "b1",
			"cpuCount": 2, "memoryMB": 2048, "diskSizeMB": 8192,
			"public": true, "profile": "dev", "slot": "agent",
			"names": []string{"code-agent"}, "aliases": []string{"code-agent"},
			"buildStatus": "ready", "envdVersion": "",
			"createdAt": "2026-01-01T00:00:00Z",
		}})
	})
	mux.HandleFunc("GET /v1/admin/settings", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{
			"settings": map[string]any{
				"allowPublicRegistration": false,
				"defaultImage":            "code-agent",
				"defaultTtlSeconds":       1800,
				"previewPublicUrl":        "",
				"previewTokenTtlSeconds":  900,
				"templateBuilder":         "",
				"kanikoDestination":       "",
				"kanikoExecutor":          "",
				"kanikoRegistryMirrors":   "",
				"kanikoInsecure":          false,
				"kanikoSkipTlsVerify":     false,
				"kanikoExtraArgs":         "",
				"llmgwEnabled":            false,
				"llmgwPublicUrl":          "",
				"llmgwLogBodyMaxBytes":    -1,
				"llmgwEmbeddingModel":     "text-embedding-3-small",
				"llmgwDefaultModel":       "",
				"llmgwOpenaiBaseUrl":      "",
				"llmgwOpenaiApiKey":       "",
				"llmgwAnthropicBaseUrl":   "",
				"llmgwAnthropicApiKey":    "",
				"llmgwVirtualKeys":        "",
				"cdpProvider":             "auto",
				"cdpEndpoint":             "",
				"cdpToken":                "",
			},
			"system": map[string]any{
				"backend":               "docker",
				"dockerHost":            "",
				"dataRoot":              "/tmp/roundpen",
				"httpAddr":              *listen,
				"templateBuilderActive": "none",
				"llmgwActive":           false,
				"llmgwMounted":          false,
				"cdpProviderActive":     "unconfigured",
				"cdpHostChromeFound":    false,
			},
		})
	})
	log.Printf("uismoke-api %s", *listen)
	if err := http.ListenAndServe(*listen, auth.Middleware(users, sessions)(mux)); err != nil {
		log.Fatal(err)
	}
}

type slotEnvs struct{}

func (s *slotEnvs) List(_ context.Context, _ string) ([]userenv.EnvView, error) {
	return []userenv.EnvView{
		{Slot: userenv.SlotAgent, Status: "absent"},
		{Slot: userenv.SlotMobile, Status: "reserved"},
	}, nil
}

func (s *slotEnvs) EnsureAgent(_ context.Context, _ string) (*sandbox.Sandbox, error) {
	return nil, fmt.Errorf("agent slot not used in uismoke")
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
