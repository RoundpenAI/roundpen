// Package userenv maps each user to fixed environment slots (agent / browser / mobile).
package userenv

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/RoundpenAI/roundpen/internal/agentenv"
	"github.com/RoundpenAI/roundpen/internal/authz"
	"github.com/RoundpenAI/roundpen/internal/backend"
	"github.com/RoundpenAI/roundpen/internal/browser"
	"github.com/RoundpenAI/roundpen/internal/config"
	"github.com/RoundpenAI/roundpen/internal/gitcred"
	"github.com/RoundpenAI/roundpen/internal/runtime"
	"github.com/RoundpenAI/roundpen/internal/sandbox"
	"github.com/RoundpenAI/roundpen/internal/storage"
	"github.com/RoundpenAI/roundpen/internal/workspace"
)

const (
	SlotAgent    = "agent"
	SlotAgentJob = "agent-job" // routines / project workers; parallel to interactive agent
	SlotBrowser  = "browser"
	SlotMobile   = "mobile"
)

// Store persists user → environment mappings.
type Store struct {
	DB *sql.DB
}

// Mapping is one fixed slot binding.
type Mapping struct {
	UserID     string
	Slot       string
	SandboxID  string
	TemplateID string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

func (s *Store) Get(ctx context.Context, userID, slot string) (*Mapping, error) {
	row := s.DB.QueryRowContext(ctx, `
		SELECT user_id, slot, sandbox_id, template_id, created_at, updated_at
		FROM user_environments WHERE user_id=$1 AND slot=$2`, userID, slot)
	var m Mapping
	err := row.Scan(&m.UserID, &m.Slot, &m.SandboxID, &m.TemplateID, &m.CreatedAt, &m.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

func (s *Store) List(ctx context.Context, userID string) ([]Mapping, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT user_id, slot, sandbox_id, template_id, created_at, updated_at
		FROM user_environments WHERE user_id=$1 ORDER BY slot`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Mapping
	for rows.Next() {
		var m Mapping
		if err := rows.Scan(&m.UserID, &m.Slot, &m.SandboxID, &m.TemplateID, &m.CreatedAt, &m.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) Upsert(ctx context.Context, userID, slot, sandboxID, templateID string) error {
	_, err := s.DB.ExecContext(ctx, `
		INSERT INTO user_environments (user_id, slot, sandbox_id, template_id, updated_at)
		VALUES ($1,$2,$3,$4,now())
		ON CONFLICT (user_id, slot) DO UPDATE SET
			sandbox_id=EXCLUDED.sandbox_id,
			template_id=EXCLUDED.template_id,
			updated_at=now()`,
		userID, slot, sandboxID, templateID)
	return err
}

func (s *Store) Delete(ctx context.Context, userID, slot string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM user_environments WHERE user_id=$1 AND slot=$2`, userID, slot)
	return err
}

// slotStore persists user → environment mappings.
type slotStore interface {
	Get(ctx context.Context, userID, slot string) (*Mapping, error)
	List(ctx context.Context, userID string) ([]Mapping, error)
	Upsert(ctx context.Context, userID, slot, sandboxID, templateID string) error
	Delete(ctx context.Context, userID, slot string) error
}

var errSlotFailed = errors.New("sandbox is failed")

// BrowserTarget is the resolved browser source for one user.
type BrowserTarget struct {
	Key      string           // hub session key: sandbox id (managed) or browser-<user>
	Provider string           // resolved provider (docker|remote|cloud|host)
	Managed  bool             // true when Roundpen runs the container
	Sandbox  *sandbox.Sandbox // non-nil when Managed
}

// Config controls Ensure* defaults.
type Config struct {
	BrowserTemplate string // default "browser"
	AgentTemplate   string // default "code-agent"
	PublicURL       string // control-plane / llmgw base, e.g. http://127.0.0.1:9527
	VirtualKey      string // llmgw fallback key (not an upstream key)
	// UserVirtualKey resolves a per-user llmgw virtual key for sandbox
	// injection, so LLM usage is attributable and revocable per user.
	UserVirtualKey func(ctx context.Context, userID string) string
	LLMEnv         func(userID string) agentenv.LLMEnv
}

// SetGateway records the public base URL and virtual key injected into new slots.
func (s *Service) SetGateway(publicURL, virtualKey string) {
	if s == nil {
		return
	}
	s.Config.PublicURL = strings.TrimRight(strings.TrimSpace(publicURL), "/")
	if virtualKey != "" {
		s.Config.VirtualKey = virtualKey
	}
}

// gatewayEnv builds the control-plane env injected into new slots. Users on
// model source "own" keep only the ROUNDPEN_* variables so the agents inside
// the sandbox fall back to their own vendor login (subscription / free tier).
func (s *Service) gatewayEnv(ctx context.Context, userID string) map[string]string {
	base := strings.TrimRight(s.Config.PublicURL, "/")
	if base == "" {
		return nil
	}
	env := map[string]string{
		"ROUNDPEN_URL": base,
	}
	if s.usesOwnModels(ctx, userID) {
		return env
	}
	key := ""
	if s.Config.UserVirtualKey != nil {
		key = strings.TrimSpace(s.Config.UserVirtualKey(ctx, userID))
	}
	if key == "" {
		key = strings.TrimSpace(s.Config.VirtualKey)
	}
	if key == "" {
		// No gateway credential available: expose only ROUNDPEN_URL rather
		// than advertising LLM endpoints that cannot authenticate.
		return env
	}
	if s.Config.LLMEnv != nil {
		agentenv.ApplyLLMEnv(env, base, key, s.Config.LLMEnv(userID))
	}
	return env
}

// usesOwnModels reports the user's model-source preference; lookup failures
// and unset hooks fall back to the gateway default.
func (s *Service) usesOwnModels(ctx context.Context, userID string) bool {
	if s == nil || s.ModelSource == nil {
		return false
	}
	return agentenv.UsesOwnModels(s.ModelSource(ctx, userID))
}

// proxyFor resolves the egress proxy URL for a user's slot ("" = direct).
func (s *Service) proxyFor(ctx context.Context, userID, slot string) string {
	if s == nil || s.Proxy == nil {
		return ""
	}
	return strings.TrimSpace(s.Proxy(ctx, userID, slot))
}

// browserLaunchArgs keeps the default browserless Chrome flags and appends the
// slot's egress proxy. Chrome ignores credentials in --proxy-server, so
// userinfo is stripped; an authenticated proxy needs an auth-less local hop.
func browserLaunchArgs(proxyURL, controlPlaneHost string) string {
	args := []string{"--window-size=1280,800", "--hide-scrollbars", "--mute-audio", "--disable-dev-shm-usage"}
	if proxyURL = strings.TrimSpace(proxyURL); proxyURL != "" {
		bare := proxyURL
		if u, err := url.Parse(proxyURL); err == nil && u.Host != "" {
			u.User = nil
			bare = u.String()
		}
		args = append(args, "--proxy-server="+bare)
		bypass := []string{"localhost", "127.0.0.1"}
		if controlPlaneHost != "" {
			bypass = append(bypass, controlPlaneHost)
		}
		args = append(args, "--proxy-bypass-list="+strings.Join(bypass, ";"))
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return ""
	}
	return string(raw)
}

// Service ensures fixed environments for a user.
type Service struct {
	Store     slotStore
	Sandboxes sandbox.Manager
	Git       *gitcred.Store

	// IdentityTokens supplies credentials from federated logins (OAuth).
	// Manual PATs win for the same host; see the merge in injectGit.
	IdentityTokens identityTokens
	// Users supplies profile fields for git author / GPG injection.
	Users  userProfiles
	Probe  *runtime.Probe
	Config Config
	Cfg    *config.Config

	// ModelSource resolves a user's model-source preference (storage
	// constants); nil or "" means the gateway default.
	ModelSource func(ctx context.Context, userID string) string

	// Proxy resolves a user's egress proxy URL for a slot ("" = direct).
	Proxy func(ctx context.Context, userID, slot string) string
	// BrowserSource resolves the CDP source for a user ("" = the global
	// default). nil falls back to the process config, which is what an install
	// with no browser items should do.
	BrowserSource func(userID string) browser.Source

	// WorkspaceRoot returns the absolute directory the user authorized in
	// their own files. Empty means the private data-root workspace.
	WorkspaceRoot func(ctx context.Context, userID string) (string, error)
	// CheckWorkspace confirms the user may still read and write root.
	// Nil skips the check (non-fnOS).
	CheckWorkspace func(ctx context.Context, userID, root string) error

	upgradeMu    sync.Mutex // serializes agent upgrades per service
	agentImageMu sync.RWMutex
	agentImage   string // admin override; "" = the agent template decides
}

// SetAgentImage updates the admin-level Agent image override. The template
// still supplies the sandbox's CPU, memory and disk; the override only swaps
// the image. Empty restores the template's own image.
func (s *Service) SetAgentImage(image string) {
	if s == nil {
		return
	}
	s.agentImageMu.Lock()
	s.agentImage = strings.TrimSpace(image)
	s.agentImageMu.Unlock()
}

func (s *Service) agentImageOverride() string {
	if s == nil {
		return ""
	}
	s.agentImageMu.RLock()
	defer s.agentImageMu.RUnlock()
	return s.agentImage
}

// browserSource resolves the CDP source for a user ("" = global default).
func (s *Service) browserSource(userID string) browser.Source {
	if s.BrowserSource != nil {
		return s.BrowserSource(userID)
	}
	return browser.DefaultSource(s.Cfg)
}

// BrowserSourceFor returns the CDP source a user's sessions attach to.
func (s *Service) BrowserSourceFor(userID string) browser.Source {
	return s.browserSource(userID)
}

// Provider returns the effective browser provider (docker|remote|cloud|host).
func (s *Service) Provider() string { return s.browserSource("").EffectiveProvider() }

// BrowserKey is the hub session key for an externally provided browser.
func BrowserKey(userID string) string { return "browser-" + sanitizeUser(userID) }

func (s *Service) browserTemplate() string {
	t := strings.TrimSpace(s.Config.BrowserTemplate)
	if t == "" {
		return "browser"
	}
	return t
}

// EnsureBrowser resolves the user's browser source. Managed (default) starts or
// resumes the Roundpen browserless container; external providers need no sandbox.
func (s *Service) EnsureBrowser(ctx context.Context, userID string) (*BrowserTarget, error) {
	src := s.browserSource(userID)
	// Probe before branching: RequireBrowser is provider-aware and rejects a
	// remote/cloud endpoint that is missing and a host with no Chrome, not just
	// a Docker-less managed provider.
	if s.Probe != nil {
		if err := s.Probe.RequireBrowser(src); err != nil {
			return nil, err
		}
	}
	provider := src.EffectiveProvider()
	if provider != config.CDPProviderDocker {
		if provider == config.CDPProviderRemote || provider == config.CDPProviderCloud {
			if strings.TrimSpace(src.Endpoint) == "" {
				return nil, fmt.Errorf("browser provider %s needs a CDP endpoint", provider)
			}
		}
		return &BrowserTarget{Key: BrowserKey(userID), Provider: provider}, nil
	}
	sb, err := s.ensure(ctx, userID, SlotBrowser, s.browserTemplate(), "Browser", runtime.EngineDocker)
	if err != nil {
		return nil, err
	}
	return &BrowserTarget{Key: sb.ID, Provider: provider, Managed: true, Sandbox: sb}, nil
}

// EnsureAgent starts or resumes the user's interactive Cloud Agent environment.
// Agent is always Docker + code-agent (or Config.AgentTemplate override).
func (s *Service) EnsureAgent(ctx context.Context, userID string) (*sandbox.Sandbox, error) {
	return s.ensureAgentSlot(ctx, userID, SlotAgent, "Agent")
}

// EnsureAgentJob starts or resumes the per-user job Agent slot used by standing
// routines and project workers so long jobs do not block interactive chat.
func (s *Service) EnsureAgentJob(ctx context.Context, userID string) (*sandbox.Sandbox, error) {
	return s.ensureAgentSlot(ctx, userID, SlotAgentJob, "Agent job")
}

func (s *Service) ensureAgentSlot(ctx context.Context, userID, slot, category string) (*sandbox.Sandbox, error) {
	return s.ensureAgentSlotHeal(ctx, userID, slot, category, true)
}

func (s *Service) ensureAgentSlotHeal(ctx context.Context, userID, slot, category string, healMount bool) (*sandbox.Sandbox, error) {
	engine := runtime.EngineDocker
	if s.Probe != nil {
		if err := s.Probe.RequireAgent(engine); err != nil {
			return nil, err
		}
	}
	templateID := "code-agent"
	if t := strings.TrimSpace(s.Config.AgentTemplate); t != "" {
		templateID = t
	}
	sb, err := s.ensure(ctx, userID, slot, templateID, category, engine)
	if err != nil {
		return nil, err
	}
	// Host path deleted+recreated → same string, new inode; Docker bind stays
	// on the dead inode until the container is recreated.
	if healMount && s.workspaceMountBroken(ctx, sb.ID) {
		slog.Warn("agent workspace mount stale; recreating container",
			"user", userID, "slot", slot, "sandbox", sb.ID)
		if err := s.Sandboxes.Delete(ctx, sb.ID); err != nil && !errors.Is(err, sandbox.ErrNotFound) {
			return nil, fmt.Errorf("recreate stale workspace mount: %w", err)
		}
		_ = s.Store.Delete(ctx, userID, slot)
		return s.ensureAgentSlotHeal(ctx, userID, slot, category, false)
	}
	s.injectGit(ctx, userID, sb.ID)
	s.seedWorkspaceLayout(ctx, sb.ID)
	return sb, nil
}

// workspaceMountBroken probes /workspace inside the container. A replaced host
// bind source makes runc refuse WorkingDir=/workspace with ErrStaleWorkspaceMount.
func (s *Service) workspaceMountBroken(ctx context.Context, sandboxID string) bool {
	if s == nil || s.Sandboxes == nil || sandboxID == "" {
		return false
	}
	probeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	res, err := s.Sandboxes.Exec(probeCtx, sandboxID, sandbox.ExecRequest{
		Cmd:     []string{"/bin/true"},
		WorkDir: "/workspace",
		Timeout: 5 * time.Second,
	})
	if backend.IsStaleWorkspaceMount(err) {
		return true
	}
	if err != nil {
		return false
	}
	if res == nil {
		return false
	}
	return backend.LooksLikeStaleWorkspaceMount(nil, res.ExitCode, res.Stdout, res.Stderr)
}

// seedWorkspaceLayout creates the canonical /workspace directories and AGENTS.md
// when missing. Best-effort: fakes and hosts without a mount path skip quietly.
func (s *Service) seedWorkspaceLayout(ctx context.Context, sandboxID string) {
	if s == nil || s.Sandboxes == nil {
		return
	}
	host, err := s.Sandboxes.WorkspaceHostPath(ctx, sandboxID)
	if err != nil || strings.TrimSpace(host) == "" {
		return
	}
	if err := workspace.SeedLayout(host); err != nil {
		slog.Warn("seed workspace layout", "sandbox", sandboxID, "err", err)
	}
}

// EnvView is the API shape for one slot.
type EnvView struct {
	Slot       string `json:"slot"`
	SandboxID  string `json:"sandboxId,omitempty"`
	TemplateID string `json:"templateId,omitempty"`
	Status     string `json:"status"`
	Name       string `json:"name,omitempty"`
	Provider   string `json:"provider,omitempty"`
	Image      string `json:"image,omitempty"`
}

// List returns agent/browser(+mobile placeholder) views for the user.
func (s *Service) List(ctx context.Context, userID string) ([]EnvView, error) {
	slots := []string{SlotAgent, SlotBrowser, SlotMobile}
	maps, err := s.Store.List(ctx, userID)
	if err != nil {
		return nil, err
	}
	bySlot := map[string]Mapping{}
	for _, m := range maps {
		bySlot[m.Slot] = m
	}
	out := make([]EnvView, 0, len(slots))
	for _, slot := range slots {
		v := EnvView{Slot: slot, Status: "absent"}
		if slot == SlotMobile {
			v.Status = "reserved"
			out = append(out, v)
			continue
		}
		if slot == SlotBrowser {
			v.Provider = s.browserSource(userID).EffectiveProvider()
			// External providers own the browser: a container left from a
			// previous provider must not be presented as the current source.
			if v.Provider != config.CDPProviderDocker {
				v.Status = "external"
				v.SandboxID = ""
				out = append(out, v)
				continue
			}
		}
		if m, ok := bySlot[slot]; ok {
			v.SandboxID = m.SandboxID
			v.TemplateID = m.TemplateID
			sb, err := s.Sandboxes.Get(ctx, m.SandboxID)
			if err != nil {
				v.Status = "missing"
			} else {
				v.Status = string(sb.Status)
				v.Name = sb.Name
				v.Image = sb.Image
			}
		}
		if (v.Status == "absent" || v.Status == "missing") && s.Sandboxes != nil {
			if sb, err := s.Sandboxes.Resolve(ctx, sandbox.ResolveRequest{Name: slotSandboxName(slot, userID)}); err == nil && sb != nil {
				v.SandboxID = sb.ID
				v.Status = string(sb.Status)
				v.Name = sb.Name
				v.Image = sb.Image
				if v.TemplateID == "" && sb.Metadata != nil {
					v.TemplateID = sb.Metadata["templateID"]
				}
			}
		}
		out = append(out, v)
	}
	return out, nil
}

// identityTokens is the subset of oauth.Service the sandbox injection needs.
type identityTokens interface {
	CredsForUser(ctx context.Context, userID string) ([]gitcred.Cred, error)
}

// userProfiles is the subset of storage.UserStore injectGit needs.
type userProfiles interface {
	GetByUsername(ctx context.Context, username string) (*storage.User, error)
}

// gitCredentials merges hand-entered PATs (which win per host) with tokens
// obtained by federated login.
func (s *Service) gitCredentials(ctx context.Context, userID string) ([]gitcred.Cred, error) {
	var pats []gitcred.Cred
	if s.Git != nil {
		got, err := s.Git.List(ctx, userID)
		if err != nil {
			return nil, err
		}
		pats = got
	}
	if s.IdentityTokens == nil {
		return pats, nil
	}
	idents, err := s.IdentityTokens.CredsForUser(ctx, userID)
	if err != nil {
		slog.Warn("oauth git credentials", "user", userID, "err", err)
		return pats, nil
	}
	return gitcred.MergeCreds(pats, idents), nil
}

// HasGitHost checks the same per-user connections used for sandbox injection.
func (s *Service) HasGitHost(ctx context.Context, userID, host string) bool {
	creds, err := s.gitCredentials(ctx, userID)
	if err != nil {
		return false
	}
	for _, c := range creds {
		if source, ok := c.RepoHost(); ok && source.Host == host {
			return true
		}
	}
	return false
}

// ReinjectGit rewrites the git credential files of a running agent sandbox.
// It never starts one: without a running sandbox the next EnsureAgent injects.
func (s *Service) ReinjectGit(ctx context.Context, userID string) {
	if s == nil || s.Sandboxes == nil {
		return
	}
	m, err := s.Store.Get(ctx, userID, SlotAgent)
	if err != nil || m == nil || m.SandboxID == "" {
		return
	}
	// The refresher runs without an HTTP actor; sandbox.Get authorizes callers.
	ctx = authz.WithActor(ctx, authz.Actor{Username: "roundpend", Admin: true})
	sb, err := s.Sandboxes.Get(ctx, m.SandboxID)
	if err != nil || sb == nil || sb.Status != sandbox.StatusRunning {
		return
	}
	s.injectGit(ctx, userID, sb.ID)
}

func (s *Service) injectGit(ctx context.Context, userID, sandboxID string) {
	if s == nil || s.Sandboxes == nil {
		return
	}
	if s.Git == nil && s.IdentityTokens == nil && s.Users == nil {
		return
	}
	creds, err := s.gitCredentials(ctx, userID)
	if err != nil {
		slog.Warn("git credentials", "user", userID, "err", err)
		return
	}
	id := gitcred.Identity{}
	if s.Users != nil {
		if u, err := s.Users.GetByUsername(ctx, userID); err != nil {
			slog.Warn("git identity profile", "user", userID, "err", err)
		} else {
			id = gitcred.IdentityFromUser(u)
		}
	}
	script := gitcred.InstallScript(creds, id)
	execCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	res, err := s.Sandboxes.Exec(execCtx, sandboxID, sandbox.ExecRequest{
		Cmd:     []string{"/bin/sh", "-c", script},
		WorkDir: "/workspace",
		Timeout: 2 * time.Minute,
	})
	if err != nil {
		slog.Warn("inject git credentials", "user", userID, "sandbox", sandboxID, "err", err)
		return
	}
	if res != nil && res.ExitCode != 0 {
		slog.Warn("inject git credentials", "user", userID, "sandbox", sandboxID, "exit", res.ExitCode, "stderr", string(res.Stderr))
	}
}

// BrowserSandboxID returns the mapped browser env id if present.
func (s *Service) BrowserSandboxID(ctx context.Context, userID string) (string, error) {
	m, err := s.Store.Get(ctx, userID, SlotBrowser)
	if err != nil || m == nil {
		return "", err
	}
	return m.SandboxID, nil
}

func (s *Service) ensure(ctx context.Context, userID, slot, templateID, category, engine string) (*sandbox.Sandbox, error) {
	if s.Sandboxes == nil {
		return nil, fmt.Errorf("sandboxes not configured")
	}
	name := slotSandboxName(slot, userID)

	if m, err := s.Store.Get(ctx, userID, slot); err != nil {
		return nil, err
	} else if m != nil && m.SandboxID != "" {
		sb, err := s.adopt(ctx, userID, slot, templateID, engine, m.SandboxID)
		if err == nil {
			return sb, nil
		}
		if !errors.Is(err, sandbox.ErrNotFound) && !errors.Is(err, errSlotFailed) {
			return nil, err
		}
		if errors.Is(err, errSlotFailed) {
			_ = s.Sandboxes.Delete(ctx, m.SandboxID)
		}
		_ = s.Store.Delete(ctx, userID, slot)
	}

	if existing, err := s.Sandboxes.Resolve(ctx, sandbox.ResolveRequest{Name: name}); err == nil && existing != nil {
		sb, err := s.adopt(ctx, userID, slot, templateID, engine, existing.ID)
		if err == nil {
			return sb, nil
		}
		if !errors.Is(err, errSlotFailed) {
			return nil, err
		}
		_ = s.Sandboxes.Delete(ctx, existing.ID)
	}

	sb, err := s.createSlot(ctx, userID, slot, templateID, category, name, engine)
	if err == nil {
		if err := s.Store.Upsert(ctx, userID, slot, sb.ID, templateID); err != nil {
			return sb, err
		}
		return sb, nil
	}
	if !errors.Is(err, sandbox.ErrConflict) {
		return nil, err
	}
	existing, rerr := s.Sandboxes.Resolve(ctx, sandbox.ResolveRequest{Name: name})
	if rerr != nil {
		return nil, err
	}
	return s.adopt(ctx, userID, slot, templateID, engine, existing.ID)
}

func (s *Service) adopt(ctx context.Context, userID, slot, templateID, engine, sandboxID string) (*sandbox.Sandbox, error) {
	sb, err := s.Sandboxes.Get(ctx, sandboxID)
	if err != nil {
		return nil, err
	}
	switch sb.Status {
	case sandbox.StatusRunning, sandbox.StatusCreating:
		// Long segments may think without Exec for a while; renew TTL on ensure
		// so a 24h sandbox is not reaped mid-job when tools pause.
		if sb.Status == sandbox.StatusRunning {
			_ = s.Sandboxes.Touch(ctx, sandboxID)
			if fresh, gerr := s.Sandboxes.Get(ctx, sandboxID); gerr == nil {
				sb = fresh
			}
		}
	case sandbox.StatusPaused, sandbox.StatusStopped:
		if _, _, err := s.Sandboxes.Connect(ctx, sandboxID); err != nil {
			// A manually removed browserless container leaves a stopped row.
			// Only replace a managed browser, never a similarly named workspace.
			if slot == SlotBrowser && sb.Metadata["slot"] == SlotBrowser &&
				sb.Metadata["userId"] == userID && errors.Is(err, backend.ErrContainerMissing) {
				return nil, errSlotFailed
			}
			return nil, err
		}
		sb, err = s.Sandboxes.Get(ctx, sandboxID)
		if err != nil {
			return nil, err
		}
	case sandbox.StatusFailed:
		return nil, errSlotFailed
	default:
		return nil, fmt.Errorf("sandbox %s is %s", sandboxID, sb.Status)
	}
	if engine != "" && strings.TrimSpace(sb.Image) != "" && runtime.EngineOfImage(sb.Image) != engine {
		return nil, errSlotFailed
	}
	if err := s.Store.Upsert(ctx, userID, slot, sb.ID, templateID); err != nil {
		return sb, err
	}
	return sb, nil
}

func (s *Service) createSlot(ctx context.Context, userID, slot, templateID, category, name, engine string) (*sandbox.Sandbox, error) {
	env := map[string]string{
		"ROUNDPEN_SLOT":    slot,
		"ROUNDPEN_USER_ID": userID,
	}
	for k, v := range s.gatewayEnv(ctx, userID) {
		env[k] = v
	}
	proxyURL := s.proxyFor(ctx, userID, slot)
	// The control-plane host must bypass the proxy: agents reach it over the
	// docker host / LAN, not the internet.
	for k, v := range agentenv.ProxyEnv(proxyURL, agentenv.HostOf(s.Config.PublicURL), "host.docker.internal") {
		env[k] = v
	}
	meta := map[string]string{
		"slot":   slot,
		"userId": userID,
	}
	if engine != "" {
		meta["engine"] = engine
	}
	if slot == SlotBrowser {
		token, err := randomToken()
		if err != nil {
			return nil, err
		}
		env["TOKEN"] = token
		env["MAX_CONCURRENT_SESSIONS"] = "3"
		env["TIMEOUT"] = "600000"
		env["CONNECTION_TIMEOUT"] = env["TIMEOUT"] // browserless v1
		env["ENABLE_DEBUGGER"] = "true"
		env["DEFAULT_LAUNCH_ARGS"] = browserLaunchArgs(proxyURL, agentenv.HostOf(s.Config.PublicURL))
		meta["browserToken"] = token
	}
	create := sandbox.CreateRequest{
		TemplateID: templateID,
		Name:       name,
		Category:   category,
		IsDefault:  true,
		Env:        env,
		Metadata:   meta,
		TTL:        24 * time.Hour,
	}
	if slot == SlotAgent || slot == SlotAgentJob {
		if slot == SlotAgentJob {
			create.ID = workspace.AgentJobSandboxID(userID)
		} else {
			create.ID = workspace.AgentSandboxID(userID)
		}
		// Job and interactive slots share the same host workspace so
		// checkpoints and repo edits stay continuous across chat vs routines.
		create.WorkspaceID = workspace.UserWorkspaceID(userID)
		// The admin image override swaps the image while the template keeps
		// providing the resource limits.
		create.Image = s.agentImageOverride()
		ws, home, err := s.agentHostDirs(ctx, userID)
		if err != nil {
			return nil, err
		}
		create.WorkspaceHost = ws
		create.HomeHost = home
	}
	return s.Sandboxes.Create(ctx, create)
}

// agentHostDirs returns the user-owned workspace and home directories when
// one is bound. Both are empty when the private data root should be used.
func (s *Service) agentHostDirs(ctx context.Context, userID string) (workspaceDir, homeDir string, err error) {
	if s == nil || s.WorkspaceRoot == nil {
		return "", "", nil
	}
	root, err := s.WorkspaceRoot(ctx, userID)
	if err != nil || strings.TrimSpace(root) == "" {
		return "", "", err
	}
	root = filepath.Clean(root)
	if s.CheckWorkspace != nil {
		if err := s.CheckWorkspace(ctx, userID, root); err != nil {
			return "", "", err
		}
	}
	return filepath.Join(root, "workspace"), filepath.Join(root, "home"), nil
}

// UpgradeResult reports what a manual agent upgrade did.
type UpgradeResult struct {
	Status      string
	Image       string
	Digest      string
	Environment EnvView
}

// UpgradeAgent refreshes the agent template image and rebuilds the user's
// Agent environment when the image changed (or force is set).
func (s *Service) UpgradeAgent(ctx context.Context, userID string, force bool) (*UpgradeResult, error) {
	if s.Sandboxes == nil {
		return nil, fmt.Errorf("sandboxes not configured")
	}
	s.upgradeMu.Lock()
	defer s.upgradeMu.Unlock()

	templateID := s.agentTemplateID()
	image, changed, digest, err := s.refreshAgentImage(ctx, templateID)
	if err != nil {
		return nil, err
	}

	if !changed && !force {
		views, err := s.List(ctx, userID)
		if err != nil {
			return nil, err
		}
		view := EnvView{Slot: SlotAgent, Status: "absent", TemplateID: templateID, Image: image}
		for _, v := range views {
			if v.Slot == SlotAgent {
				view = v
			}
		}
		return &UpgradeResult{Status: "up_to_date", Image: image, Digest: digest, Environment: view}, nil
	}

	existingID, err := s.findAgentSlotID(ctx, userID)
	if err != nil {
		return nil, err
	}
	sb, existed, err := s.respawnAgentLocked(ctx, userID, existingID, templateID)
	if err != nil {
		return nil, err
	}
	status := "upgraded"
	switch {
	case !existed:
		status = "created"
	case force && !changed:
		status = "restarted"
	}
	return &UpgradeResult{
		Status: status,
		Image:  sb.Image,
		Digest: digest,
		Environment: EnvView{
			Slot: SlotAgent, SandboxID: sb.ID, TemplateID: templateID,
			Status: string(sb.Status), Name: sb.Name, Image: sb.Image,
		},
	}, nil
}

// RecreateAgent rebuilds the user's Agent sandbox so provisioning changes
// (e.g. the model source) apply. It does not create one when none exists.
func (s *Service) RecreateAgent(ctx context.Context, userID string) (*UpgradeResult, error) {
	if s.Sandboxes == nil {
		return nil, fmt.Errorf("sandboxes not configured")
	}
	s.upgradeMu.Lock()
	defer s.upgradeMu.Unlock()

	existingID, err := s.findAgentSlotID(ctx, userID)
	if err != nil {
		return nil, err
	}
	if existingID == "" {
		return &UpgradeResult{Status: "absent"}, nil
	}
	templateID := s.agentTemplateID()
	sb, _, err := s.respawnAgentLocked(ctx, userID, existingID, templateID)
	if err != nil {
		return nil, err
	}
	return &UpgradeResult{
		Status: "recreated",
		Image:  sb.Image,
		Environment: EnvView{
			Slot: SlotAgent, SandboxID: sb.ID, TemplateID: templateID,
			Status: string(sb.Status), Name: sb.Name, Image: sb.Image,
		},
	}, nil
}

// RecreateBrowser rebuilds the user's managed Browser sandbox so provisioning
// changes (e.g. the egress proxy) apply. No-op for external providers and when
// no local browser sandbox exists.
func (s *Service) RecreateBrowser(ctx context.Context, userID string) (*UpgradeResult, error) {
	if s.Sandboxes == nil {
		return nil, fmt.Errorf("sandboxes not configured")
	}
	s.upgradeMu.Lock()
	defer s.upgradeMu.Unlock()

	existingID, err := s.findSlotID(ctx, userID, SlotBrowser)
	if err != nil {
		return nil, err
	}
	if existingID == "" {
		return &UpgradeResult{Status: "absent"}, nil
	}
	switch err := s.Sandboxes.Delete(ctx, existingID); {
	case err == nil:
	case errors.Is(err, sandbox.ErrNotFound):
		// Already gone: the ensure below still creates a fresh sandbox.
	default:
		return nil, err
	}
	target, err := s.EnsureBrowser(ctx, userID)
	if err != nil {
		return nil, err
	}
	res := &UpgradeResult{Status: "recreated"}
	if target != nil && target.Sandbox != nil {
		sb := target.Sandbox
		res.Image = sb.Image
		res.Environment = EnvView{
			Slot: SlotBrowser, SandboxID: sb.ID,
			Status: string(sb.Status), Name: sb.Name, Image: sb.Image,
		}
	}
	return res, nil
}

// findAgentSlotID returns the sandbox id backing the user's Agent slot, if any.
func (s *Service) findAgentSlotID(ctx context.Context, userID string) (string, error) {
	return s.findSlotID(ctx, userID, SlotAgent)
}

// findSlotID returns the sandbox id backing one of the user's slots, if any.
func (s *Service) findSlotID(ctx context.Context, userID, slot string) (string, error) {
	if m, err := s.Store.Get(ctx, userID, slot); err != nil {
		return "", err
	} else if m != nil && m.SandboxID != "" {
		return m.SandboxID, nil
	}
	// The mapping can be missing while the sandbox it names is still live
	// (lost Upsert, manual cleanup); fall back to the stable slot name,
	// mirroring List's discovery path.
	if sb, err := s.Sandboxes.Resolve(ctx, sandbox.ResolveRequest{Name: slotSandboxName(slot, userID)}); err == nil && sb != nil {
		return sb.ID, nil
	}
	return "", nil
}

// respawnAgentLocked deletes the given agent sandbox (if any) and provisions a
// fresh one; the caller must hold upgradeMu.
func (s *Service) respawnAgentLocked(ctx context.Context, userID, existingID, templateID string) (*sandbox.Sandbox, bool, error) {
	existed := false
	if existingID != "" {
		switch err := s.Sandboxes.Delete(ctx, existingID); {
		case err == nil:
			existed = true
		case errors.Is(err, sandbox.ErrNotFound):
			// Already gone: the rebuild below still creates a fresh sandbox.
		default:
			return nil, false, err
		}
	}
	sb, err := s.EnsureAgent(ctx, userID)
	if err != nil {
		return nil, existed, err
	}
	return sb, existed, nil
}

func (s *Service) agentTemplateID() string {
	if t := strings.TrimSpace(s.Config.AgentTemplate); t != "" {
		return t
	}
	return "code-agent"
}

// refreshAgentImage pulls the image the Agent slot will run: the admin
// override when one is set, otherwise the template's own image.
func (s *Service) refreshAgentImage(ctx context.Context, templateID string) (string, bool, string, error) {
	if override := s.agentImageOverride(); override != "" {
		return s.Sandboxes.RefreshImage(ctx, override)
	}
	return s.Sandboxes.RefreshTemplateImage(ctx, templateID)
}

// randomToken returns a 32-char hex token for the browserless container.
func randomToken() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func slotSandboxName(slot, userID string) string {
	return fmt.Sprintf("%s-%s", slot, sanitizeUser(userID))
}

func sanitizeUser(u string) string {
	u = strings.ToLower(strings.TrimSpace(u))
	var b strings.Builder
	for _, r := range u {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := b.String()
	if len(out) > 24 {
		out = out[:24]
	}
	if out == "" {
		return "user"
	}
	return out
}
