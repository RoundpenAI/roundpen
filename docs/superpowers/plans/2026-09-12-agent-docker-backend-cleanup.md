# Agent Docker backend cleanup Implementation Plan

> Archived plan. See [the deployment guide](../../../deploy/compose/README.md) for current image distribution and [the browser guide](../../architecture/browser.md) for CDP.

The goal was to remove Kern, drop the Agent runtime picker UI and API, distribute the official `code-agent` OCI image, and update the docs.

The control plane uses Docker for Agent commands and a separate CDP connection for optional browser access. This plan covered Docker readiness and proposed using an overridable GHCR image reference.

**Tech Stack:** Go, Docker/GHCR CI, React settings UI, existing `template` / `runtime` packages.

**Spec:** `docs/superpowers/specs/2026-09-12-agent-docker-workspace-design.md` (§2, §5.5, §6 items 3–7)

**Depends on:** Prefer landing `2026-09-12-account-workspace.md` first (EnsureAgent already Docker-only). This plan can start in parallel on docs/CI once org/image name is chosen.

**Prerequisite decision (do in Task 1 before coding defaults):** Set concrete image ref, e.g. `ghcr.io/roundpenai/code-agent` (confirm GitHub org). Use that string everywhere below as `OFFICIAL_AGENT_IMAGE`.

---

## File map

| Path | Responsibility |
|------|----------------|
| `internal/runtime/` | Remove engine picker snapshot fields; Probe Docker+pull only for Agent |
| `internal/runtime/http.go` + web `RuntimePanel` | Delete or replace with Docker status panel |
| `web/src/lib/appNav.ts` / Settings | Drop `runtime` section or repurpose |
| `internal/backend/kern/` | Delete package and remove references from `main` and tests |
| `internal/template/store.go` | Seed the default `code-agent` template |
| `internal/config` + `.env.example` | Default backend docker; `ROUNDPEN_AGENT_IMAGE` → registry tag |
| `.github/workflows/` or existing CI | Build/push code-agent |
| `README.md`, `docs/architecture/*`, compose notes | Slot table + install surfaces |
| `migrations/` | Optional: stop writing `user_runtime` prefs (table can remain unused) |

---

### Task 1: Pin official image name + config default

**Files:**
- Modify: `internal/config/config.go` (or equivalent), `.env.example`
- Modify: `internal/template/store.go` `builtinEntries` for `code-agent` ArtifactRef

- [ ] **Step 1: Choose and document `OFFICIAL_AGENT_IMAGE`**

Example: `ghcr.io/roundpenai/code-agent:0.1.0` and floating `:latest` for dev — pick one semver policy in a short comment in `.env.example`.

- [ ] **Step 2: Default ArtifactRef**

```go
ArtifactRef: getenv("ROUNDPEN_AGENT_IMAGE", "ghcr.io/roundpenai/code-agent:0.1.0"),
```

for `code-agent` seed (not local-only). Keep local override via env for developers: `roundpen-code-agent:local`.

- [ ] **Step 3: Commit**

```bash
git commit -m "chore(config): default Agent image to official registry ref"
```

---

### Task 2: Remove Agent runtime picker (API + UI)

**Files:**
- Modify: `internal/runtime/probe.go`, `http.go`, tests
- Modify: `web/src/components/RuntimePanel.tsx` or replace
- Modify: `web/src/pages/SettingsPage.tsx`, `appNav.ts`, i18n

- [ ] **Step 1: Probe snapshot**

Replace three-engine list with Agent readiness:

```go
type Snapshot struct {
	DockerReady bool     `json:"dockerReady"`
	DockerErr   string   `json:"dockerErr,omitempty"`
	AgentImage  string   `json:"agentImage"`
	ImageLocal  bool     `json:"agentImageLocal"`
	Missing     []string `json:"missing,omitempty"`
	Setup       []SetupStep `json:"setup,omitempty"`
}
```

Include `docker pull $AGENT_IMAGE` and offline `docker load` instructions. Check browser readiness separately in CDP settings.

- [ ] **Step 2: Stop persisting user Agent engine preference**

`EnsureAgent` already ignores prefs (Plan 1). Remove or no-op `PUT` agent-engine endpoints; delete Settings「Agent 运行时」section or convert to read-only Docker status.

Default settings landing: change `resolveSettingsSection` fallback from `runtime` → `git` or `general`.

- [ ] **Step 3: Tests + commit**

```bash
go test ./internal/runtime/ -count=1
git commit -m "feat(runtime): replace Agent engine picker with Docker status"
```

---

### Task 3: Remove Kern backend

**Files:**
- Delete: `internal/backend/kern/`
- Modify: `cmd/roundpend/main.go`, `internal/config`
- Modify: integration harness / tests importing kern
- Modify: template seed `host` entry — remove or mark unavailable

- [ ] **Step 1. Remove Kern backend wiring and delete its package.**

Default to `ROUNDPEN_BACKEND=docker`. Reject `backend=kern` at config load with a clear error.

- [ ] **Step 2: Fix all compile errors; update security.md / README that mention Kern as default**

- [ ] **Step 3: Commit**

```bash
git commit -m "refactor: remove Kern backend; Agent requires Docker"
```

---

### Task 4. Separate browser configuration
Use [CDP settings](../../architecture/browser.md) for browser access. The Docker Agent uses the `code-agent` template.
---

### Task 5: CI push code-agent + docs install surfaces

**Files:**
- Create/modify: `.github/workflows/code-agent-image.yml` (or project’s CI)
- Modify: `README.md`, `deploy/compose/README.md`, `.env.example`
- Modify: Probe setup strings to `docker pull …` / `docker load -i code-agent.tar`

- [ ] **Step 1: Workflow**

On tag/release: `docker build -t $OFFICIAL_AGENT_IMAGE images/code-agent && docker push`

- [ ] **Step 2: README slots table**

| Capability | Backend |
|------|---------|
| Agent | Docker (official OCI pull) |
| Browser (optional) | Docker Browserless or remote CDP |

Install: Compose / single binary + Docker pull / offline load.

- [ ] **Step 3: Commit**

```bash
git commit -m "ci(docs): publish code-agent image and document pull/load install"
```

---

## Spec coverage

| Spec §6 item | Task |
|--------------|------|
| 3 Remove runtime selection; Docker Ensure | 2 (+ Plan 1) |
| 4 Delete Kern | 3 |
| 5 Browser configuration | 4 |
| 6 CI + artifact_ref + Probe pull/load | 1, 5 |
| 7 README / architecture | 5 |

## Out of scope

Workspace UI (Plan 1), idmapped mounts, Browser workspace sharing, Kaniko removal beyond “not required for Agent happy path” (admin builds settings can be a later trim).
