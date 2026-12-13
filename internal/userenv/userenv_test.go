package userenv

import (
	"context"
	"errors"
	"testing"

	"github.com/RoundpenAI/roundpen/internal/authz"
	"github.com/RoundpenAI/roundpen/internal/sandbox"
)

func TestSanitizeUser(t *testing.T) {
	if got := sanitizeUser("Alice_Bob!"); got != "alice-bob-" {
		t.Fatalf("got %q", got)
	}
	if got := sanitizeUser(""); got != "user" {
		t.Fatalf("empty: %q", got)
	}
}

func TestGatewayEnv(t *testing.T) {
	s := &Service{}
	if s.gatewayEnv() != nil {
		t.Fatal("empty public URL should skip injection")
	}
	s.SetGateway("http://127.0.0.1:9527/", "vk-test")
	env := s.gatewayEnv()
	if env["ANTHROPIC_BASE_URL"] != "http://127.0.0.1:9527/llmgw/anthropic" {
		t.Fatalf("anthropic: %s", env["ANTHROPIC_BASE_URL"])
	}
	if env["OPENAI_BASE_URL"] != "http://127.0.0.1:9527/llmgw/openai" {
		t.Fatalf("openai: %s", env["OPENAI_BASE_URL"])
	}
	if env["ANTHROPIC_API_KEY"] != "vk-test" || env["ANTHROPIC_AUTH_TOKEN"] != "vk-test" {
		t.Fatalf("key: %+v", env)
	}
	if env["ANTHROPIC_MODEL"] != "" {
		t.Fatalf("unexpected model: %q", env["ANTHROPIC_MODEL"])
	}
	s.SetGateway("http://127.0.0.1:9527", "")
	for _, k := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "OPENAI_API_KEY", "ROUNDPEN_API_KEY"} {
		if _, ok := s.gatewayEnv()[k]; ok {
			t.Errorf("injected %s without explicit authorization", k)
		}
	}
	s.Config.DefaultModel = func() string { return "nvidia/nemotron-3.5-lightning:free" }
	env = s.gatewayEnv()
	if env["ANTHROPIC_MODEL"] != "nvidia/nemotron-3.5-lightning:free" {
		t.Fatalf("default model: %q", env["ANTHROPIC_MODEL"])
	}
}

func TestEnsureAgentCreates(t *testing.T) {
	ctx := authz.WithActor(context.Background(), authz.Actor{Username: "alice"})
	boxes := &fakeSandboxes{}
	svc := &Service{Store: &memSlots{}, Sandboxes: boxes}

	sb, err := svc.EnsureAgent(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if sb.Name != "agent-alice" || sb.Status != sandbox.StatusRunning {
		t.Fatalf("got %+v", sb)
	}
	if sb.ID == "alice" || !boxes.lastCreate.AccountWorkspace || boxes.lastCreate.ID != "" {
		t.Fatalf("expected independent instance ID and account workspace, got %+v", boxes.lastCreate)
	}
	if boxes.creates != 1 {
		t.Fatalf("creates=%d", boxes.creates)
	}

	again, err := svc.EnsureAgent(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != sb.ID || boxes.creates != 1 {
		t.Fatalf("second ensure created a new sandbox: %s vs %s creates=%d", again.ID, sb.ID, boxes.creates)
	}
}

func TestEnsureAgentResumesUnmappedName(t *testing.T) {
	ctx := authz.WithActor(context.Background(), authz.Actor{Username: "alice"})
	boxes := &fakeSandboxes{byID: map[string]*sandbox.Sandbox{
		"old": {ID: "old", Name: "agent-alice", Status: sandbox.StatusStopped},
	}}
	svc := &Service{Store: &memSlots{}, Sandboxes: boxes}

	sb, err := svc.EnsureAgent(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if sb.ID != "old" {
		t.Fatalf("should reuse existing name, got %s", sb.ID)
	}
	if sb.Status != sandbox.StatusRunning {
		t.Fatalf("status %s", sb.Status)
	}
	if boxes.creates != 0 {
		t.Fatalf("should not create, creates=%d", boxes.creates)
	}
	mapped, err := svc.Store.Get(ctx, "alice", SlotAgent)
	if err != nil || mapped == nil || mapped.SandboxID != "old" {
		t.Fatalf("mapping: %+v err=%v", mapped, err)
	}
}

func TestEnsureAgentReplacesFailed(t *testing.T) {
	ctx := authz.WithActor(context.Background(), authz.Actor{Username: "alice"})
	boxes := &fakeSandboxes{byID: map[string]*sandbox.Sandbox{
		"dead": {ID: "dead", Name: "agent-alice", Status: sandbox.StatusFailed},
	}}
	svc := &Service{Store: &memSlots{}, Sandboxes: boxes}

	sb, err := svc.EnsureAgent(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if sb.ID == "dead" {
		t.Fatal("should replace failed sandbox")
	}
	if boxes.creates != 1 {
		t.Fatalf("creates=%d", boxes.creates)
	}
	if _, err := boxes.Get(ctx, "dead"); !errors.Is(err, sandbox.ErrNotFound) {
		t.Fatalf("failed sandbox should be deleted: %v", err)
	}
}

func TestEnsureAgentSurfacesConnectError(t *testing.T) {
	ctx := authz.WithActor(context.Background(), authz.Actor{Username: "alice"})
	boom := errors.New("container start failed")
	boxes := &fakeSandboxes{
		byID:       map[string]*sandbox.Sandbox{"old": {ID: "old", Name: "agent-alice", Status: sandbox.StatusStopped}},
		connectErr: boom,
	}
	svc := &Service{Store: &memSlots{}, Sandboxes: boxes}

	_, err := svc.EnsureAgent(ctx, "alice")
	if !errors.Is(err, boom) {
		t.Fatalf("err=%v", err)
	}
	if boxes.creates != 0 {
		t.Fatalf("must not recreate on connect failure, creates=%d", boxes.creates)
	}
}

func TestListDiscoversUnmappedAgent(t *testing.T) {
	ctx := authz.WithActor(context.Background(), authz.Actor{Username: "alice"})
	boxes := &fakeSandboxes{byID: map[string]*sandbox.Sandbox{
		"old": {
			ID: "old", Name: "agent-alice", Status: sandbox.StatusStopped,
			Metadata: map[string]string{"templateID": "code-agent"},
		},
	}}
	svc := &Service{Store: &memSlots{}, Sandboxes: boxes}

	list, err := svc.List(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	var agent EnvView
	for _, v := range list {
		if v.Slot == SlotAgent {
			agent = v
		}
	}
	if agent.Status != string(sandbox.StatusStopped) || agent.SandboxID != "old" {
		t.Fatalf("agent view: %+v", agent)
	}
}

func TestEnsureAgentPreservesUnsupportedInstance(t *testing.T) {
	ctx := authz.WithActor(t.Context(), authz.Actor{Username: "alice"})
	for _, status := range []sandbox.Status{sandbox.StatusFailed, sandbox.StatusStopped, sandbox.StatusRunning} {
		boxes := &fakeSandboxes{byID: map[string]*sandbox.Sandbox{
			"old": {ID: "old", Name: "agent-alice", Status: status, Image: "images/legacy/disk.qcow2"},
		}}
		svc := &Service{Store: &memSlots{}, Sandboxes: boxes}
		if err := svc.Store.Upsert(ctx, "alice", SlotAgent, "old", "legacy"); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.EnsureAgent(ctx, "alice"); err == nil {
			t.Fatal("unsupported instance reused")
		}
		sb, err := boxes.Get(ctx, "old")
		if err != nil || sb.Status != status || boxes.creates != 0 {
			t.Fatalf("changed instance: %+v, err=%v", sb, err)
		}
		if m, err := svc.Store.Get(ctx, "alice", SlotAgent); err != nil || m == nil || m.SandboxID != "old" {
			t.Fatalf("lost binding: %+v, err=%v", m, err)
		}
	}
}

func TestEnsureSerializesCreationAndRespectsCancellation(t *testing.T) {
	ctx := authz.WithActor(t.Context(), authz.Actor{Username: "alice"})
	boxes := &fakeSandboxes{}
	svc := &Service{Store: &memSlots{}, Sandboxes: boxes}

	// A queued caller must be able to go away while another Ensure is active.
	release, err := svc.lockSlot(ctx, "alice", SlotAgent)
	if err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := svc.EnsureAgent(cancelled, "alice"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled caller: %v", err)
	}

	const n = 32
	type result struct {
		sb  *sandbox.Sandbox
		err error
	}
	results := make(chan result, n)
	for range n {
		go func() {
			sb, err := svc.EnsureAgent(ctx, "alice")
			results <- result{sb, err}
		}()
	}
	release()
	var winner string
	for range n {
		r := <-results
		if r.err != nil {
			t.Fatal(r.err)
		}
		if winner == "" {
			winner = r.sb.ID
		}
		if r.sb.ID != winner || r.sb.Status != sandbox.StatusRunning {
			t.Fatalf("caller saw %+v instead of running instance %s", r.sb, winner)
		}
	}
	if boxes.creates != 1 || boxes.lastCreate.ID != "" || !boxes.lastCreate.AccountWorkspace {
		t.Fatalf("creates=%d request=%+v", boxes.creates, boxes.lastCreate)
	}
}

func TestEnsureRejectsMismatchedAccount(t *testing.T) {
	boxes := &fakeSandboxes{}
	svc := &Service{Store: &memSlots{}, Sandboxes: boxes}
	ctx := authz.WithActor(t.Context(), authz.Actor{Username: "alice", Admin: true})
	if _, err := svc.EnsureAgent(ctx, "bob"); !errors.Is(err, sandbox.ErrUnauthorized) || boxes.creates != 0 {
		t.Fatalf("mismatched account err=%v creates=%d", err, boxes.creates)
	}
	if _, err := svc.EnsureAgent(t.Context(), "alice"); !errors.Is(err, sandbox.ErrUnauthorized) || boxes.creates != 0 {
		t.Fatalf("missing actor err=%v creates=%d", err, boxes.creates)
	}
}
