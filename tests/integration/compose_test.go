package integration_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

// startCompose uses a fresh project, volumes and model fixture. Never load
// the checkout's .env, a live service URL, or its database credentials.
func startCompose(t *testing.T) (base, password string) {
	t.Helper()
	if _, err := exec.LookPath("docker"); err != nil {
		t.Fatal("make test-e2e needs a local Docker Engine and Compose v2")
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
	l.Close()
	project := "rp-e2e-" + uuid.NewString()
	env := []string{"ROUNDPEN_PORT=" + port}
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "ROUNDPEN_") && !strings.HasPrefix(kv, "COMPOSE_") && !strings.HasPrefix(kv, "POSTGRES_PASSWORD=") {
			env = append(env, kv)
		}
	}
	compose := func(args ...string) *exec.Cmd {
		cmd := exec.Command("docker", append([]string{"compose", "-p", project, "--env-file", "/dev/null", "-f", "compose.yaml", "-f", "tests/integration/compose.e2e.yaml"}, args...)...)
		cmd.Dir = "../.."
		cmd.Env = env
		return cmd
	}
	t.Cleanup(func() {
		// Dynamically created Agents are siblings, outside the Compose project.
		image := project + "-code-agent:local"
		ids, err := exec.Command("docker", "ps", "-aq", "--filter", "label=roundpen.test.project="+project).Output()
		if err != nil {
			t.Errorf("list disposable Agent containers: %v", err)
		} else {
			for _, id := range strings.Fields(string(ids)) {
				if err := exec.Command("docker", "rm", "-f", id).Run(); err != nil {
					t.Errorf("remove test Agent %s: %v", id, err)
				}
			}
		}
		if err := compose("down", "-v", "--rmi", "local").Run(); err != nil {
			t.Errorf("clean up test project %s: %v", project, err)
		}
		_ = exec.Command("docker", "image", "rm", image).Run()
	})
	up := compose("up", "-d", "--build")
	up.Stdout, up.Stderr = os.Stdout, os.Stderr
	if err := up.Run(); err != nil {
		t.Fatalf("start Compose: %v", err)
	}
	base = "http://127.0.0.1:" + port
	health := &http.Client{Timeout: 3 * time.Second}
	deadline := time.Now().Add(90 * time.Second)
	for {
		resp, err := health.Get(base + "/health")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("roundpend health check timed out")
		}
		time.Sleep(time.Second)
	}
	logs, err := compose("logs", "--no-log-prefix", "--no-color", "roundpend").Output()
	if err != nil {
		t.Fatal(err)
	}
	for line := range bytes.Lines(logs) {
		var entry struct{ Password string }
		if json.Unmarshal(line, &entry) == nil && entry.Password != "" {
			return base, entry.Password
		}
	}
	t.Fatal("missing first-boot password")
	return "", ""
}

func TestE2E_CodingAgentWorkflow(t *testing.T) {
	if os.Getenv("ROUNDPEN_TEST_COMPOSE") != "1" {
		t.Skip("run make test-e2e to build and start a disposable Compose stack")
	}
	base, password := startCompose(t)
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 60 * time.Second}
	request := func(method, path string, body, out any) string {
		t.Helper()
		var input io.Reader
		if body != nil {
			data, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			input = bytes.NewReader(data)
		}
		req, err := http.NewRequest(method, base+path, input)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		got, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode/100 != 2 {
			t.Fatalf("%s %s: %s %s (read error %v)", method, path, resp.Status, got, err)
		}
		if out != nil {
			if err := json.Unmarshal(got, out); err != nil {
				t.Fatalf("%s: %v", path, err)
			}
		}
		return string(got)
	}
	if html := request("GET", "/", nil, nil); !strings.Contains(html, "/assets/") {
		t.Fatal("built UI not embedded")
	}
	request("POST", "/v1/auth/login", map[string]string{"user": "admin", "password": password}, nil)
	var list struct {
		Assistants []struct{ ID, Kind, NetworkTier string }
	}
	request("GET", "/v1/assistants", nil, &list)
	if len(list.Assistants) != 1 || list.Assistants[0].Kind != "system" || list.Assistants[0].NetworkTier != "dev_sites" {
		t.Fatal("fresh install should have a system assistant with dev_sites policy")
	}
	assistant := "/v1/assistants/" + list.Assistants[0].ID
	request("PUT", "/v1/me/git-credentials", map[string]string{
		"provider": "generic", "host": "model:8443", "username": "git", "token": "pat-fixture-only",
	}, nil)
	request("PATCH", assistant, map[string][]string{"networkAllowlist": {"model"}}, nil)
	var session struct{ SessionID string }
	request("POST", assistant+"/ensure-session", nil, &session)
	dialer := websocket.Dialer{Jar: jar, HandshakeTimeout: 15 * time.Second}
	ws, _, err := dialer.Dial("ws"+strings.TrimPrefix(base, "http")+"/v1/agent-sessions/"+session.SessionID+"/ws", http.Header{"Origin": {base}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	prompt := func(text, marker string) {
		t.Helper()
		ws.SetReadDeadline(time.Now().Add(2 * time.Minute))
		if err := ws.WriteJSON(map[string]string{"type": "prompt", "text": text}); err != nil {
			t.Fatal(err)
		}
		var approved, completed bool
		for {
			var msg struct {
				Type, TicketID, Message string
				Event                   struct {
					Type, Status string
					Output       json.RawMessage
				}
			}
			if err := ws.ReadJSON(&msg); err != nil {
				t.Fatal(err)
			}
			switch msg.Type {
			case "permission_request":
				if approved || msg.TicketID == "" {
					t.Fatal("expected one persisted permission request")
				}
				request("POST", "/v1/assist-tickets/"+msg.TicketID+"/resolve", map[string]string{"resolution": "allow_once", "optionId": "allow"}, nil)
				approved = true
			case "event":
				if msg.Event.Type == "tool_call_update" {
					if !approved || msg.Event.Status != "completed" || !bytes.Contains(msg.Event.Output, []byte(marker)) {
						t.Fatalf("expected an approved, successful Bash call, got %s %s", msg.Event.Status, msg.Event.Output)
					}
					completed = true
				}
			case "error":
				t.Fatal(msg.Message)
			case "done":
				if !completed {
					t.Fatal("Agent finished without a successful tool call")
				}
				return
			}
		}
	}
	prompt("Clone and compile a test project", "compiled")
	request("PATCH", assistant, map[string]string{"networkTier": "none"}, nil)
	prompt("check offline", "offline")

	ensure := func() string {
		var result struct{ SandboxID, Status string }
		request("POST", "/v1/me/environments/agent/ensure", nil, &result)
		if result.SandboxID == "" || result.Status != "running" {
			t.Fatalf("Agent not running: %+v", result)
		}
		return result.SandboxID
	}
	first := ensure()
	// An interactive owner command uses the published gateway address.
	// Assistant commands above use the isolated network policy instead.
	var callback struct{ Stdout, Stderr string }
	request("POST", "/v1/sandboxes/"+first+"/exec", map[string]any{
		"command": []string{"/bin/sh", "-ec", `curl -fsS --max-time 8 "$ROUNDPEN_URL/health"`},
		"timeout": 10,
	}, &callback)
	if callback.Stdout != "ok" {
		t.Fatalf("Agent callback to the control plane failed: %s", callback.Stderr)
	}
	// The control plane reads the volume directly, while the workspace API
	// below reads the replacement container via Docker copy.
	if got := request("GET", "/v1/sandboxes/"+first+"/files/content?path=checkout/result.txt", nil, nil); got != "compiled\n" {
		t.Fatalf("control plane cannot see Agent output: %q", got)
	}
	request("DELETE", "/v1/sandboxes/"+first, nil, nil)
	second := ensure()
	if first == second {
		t.Fatal("expected a new instance on rebuild")
	}
	if got := request("GET", "/v1/me/workspace/files/content?path=checkout/result.txt", nil, nil); got != "compiled\n" {
		t.Fatalf("workspace after rebuild: %q", got)
	}
	request("DELETE", "/v1/sandboxes/"+second, nil, nil)
}
