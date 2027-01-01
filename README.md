# Roundpen

[简体中文](README.zh-CN.md) · [Docker Compose](deploy/compose/README.md) · [fnOS](deploy/fnos/README.md) · [Releases](https://github.com/RoundpenAI/roundpen/releases)

Roundpen is a self-hosted AI workspace for a NAS or server. Pick a Git repository, give an assistant a task, then review the diff, commands and test results in your browser. Schedule recurring work such as a weekly project summary or a follow-up on open issues.

> In a repository with a Go backend and a Node.js frontend, prepare only `web/` and ask
>
> “Fix the horizontal scrolling on the sign-in page. Keep the changes in the frontend, add a narrow-screen regression test and show me how to verify the fix.”

## Get started

### Docker Compose

Install Docker with Compose. Run these commands from the root of a fresh checkout. If you already have a `.env` file, keep it and make sure it defines `POSTGRES_PASSWORD`.

```bash
cp .env.compose.example .env
echo "POSTGRES_PASSWORD=$(openssl rand -hex 24)" >> .env
docker compose up -d --build
docker compose exec roundpend cat /data/bootstrap-admin-credentials.txt
```

Once the service starts, open [http://127.0.0.1:9527](http://127.0.0.1:9527). Sign in as `admin` using the initial password from the credentials file. Compose builds the web console into `roundpend` and starts PostgreSQL. The control plane uses the host Docker socket to manage development and browser containers. Limit administrative access to trusted users.

### fnOS

Download the `fnos-x86.fpk` or `fnos-arm.fpk` package for your device from [Releases](https://github.com/RoundpenAI/roundpen/releases). Install **AI助手 · 盯盘与办公** through the fnOS App Center and open it from the desktop to use your current fnOS account. fnOS administrators can manage shared services. Code execution and the managed browser require Docker. The first image downloads may take a few minutes.

Direct access on port `9527` uses a separate `admin` account and is limited to localhost and LAN addresses. The generated initial password is in `var/data/bootstrap-admin-credentials.txt` under the app data directory. See the [fnOS installation guide](deploy/fnos/README.md).

## Continue a task

Open a previous Run in the default assistant’s session, enter a follow-up and choose **Continue run #2** (the number matches the selected Run). The original conversation and the new reply stay together. To start a separate task, return to Runs and choose **Start run**. Git deliveries, OpenCode and Codex requests use separate Runs. Press **Enter** to send and **Shift+Enter** for a new line.

Select **Awaiting approval** to inspect the proposed action and choose **Allow once** or **Reject**. Typing “continue” does not authorize a command. If a request was cancelled, ask the assistant to continue in the same Run. It will request any permissions it needs again.

Select **Approval cancelled**, **Question cancelled** or **Command failed** in the list or detail view to jump to the corresponding entry. With the default assistant, leave the input blank and choose **Continue task** to send “Continue” in the same Run. The label shows the last issue in the latest turn. Earlier entries remain in the activity log.

## From a repository to a reviewed change

1. **Describe the outcome.** Create or select an assistant with coding enabled. Write the task and acceptance criteria in the Run composer.
2. **Choose a repository.** Click **Git** to search your workspace and connected GitHub, GitLab or Gitea accounts. Reuse an existing checkout or clone a remote repository. Add connections in **Personal settings → Connected apps** and return to your draft.
3. **Prepare the tools you need.** Open **Development environment** to inspect requirements, source files and available space. Select the relevant folders and click **Prepare selected**. Minimal images prompt for a one-time setup. Skip this step for a code review.
4. **Run and review.** Click **Start run**. Review the answer, command output and Git diff. The diff includes new, unignored files. Avoid concurrent edits to the repository during a Run. You can confirm a local branch commit and draft a pull request. You control when to push or publish it.

### Send messages during a Run

During a Run, press Enter, ⌘ / Ctrl + Enter or the send arrow to queue a message. Shift + Enter inserts a line break. Each message starts a separate Run in order with the current repository and executor. Queuing never grants permissions. Up to eight messages wait in memory until processed or the service restarts.

**Tool approvals** apply to a single request or to the current Run. A Run decision covers steering and follow-ups on that Run. New Runs, including queued messages and retries, start without those decisions. Restarting the service or recreating the assistant runtime clears them. The toolbar’s auto-approval setting is independent.

Each queued message has its own controls.

- **Steer** sends that message to the active Run and removes it from the queue. This is unavailable during approvals and for standalone Codex or OpenCode CLI sessions.
- **Interrupt and send** stops the current Run and processes the selected message first. Other messages keep their order.
- **Remove** returns the message to the composer alongside your draft.

The stop button in the toolbar interrupts only the current Run. Queued messages and completed file edits remain intact.

### Preview a project on the NAS

After building a static site, open the preview from the project. Reopening the same build reuses its temporary data. The entry link requires the project owner’s login. You can generate a separate share link. Anyone with the resulting preview URL can access it for up to an hour. Revoking previews clears the links and temporary data. Pages can read and write JSON with GET and PUT at `./_data/key`. Keep sensitive data out of previews.

### Use Codex with a personal ChatGPT plan

Sign in to Codex with ChatGPT on your computer. Open a trusted Roundpen installation over HTTPS, choose **Codex** from the model menu in the composer and import or paste `~/.codex/auth.json`. See [Codex credential storage](https://developers.openai.com/codex/auth/#credential-storage) if the file is missing. Keep this file out of chat, support tickets and repositories.

Roundpen encrypts the login per user and checks its format. Codex checks access at runtime. Enable developer site access and Docker for the assistant. Older images download the client on first use. OpenAI receives the task, files read and tool results. Runs use the default Codex model. You can save Codex as your personal web chat default. Scheduled tasks and background agents cannot use this login.

Disconnect deletes the saved copy. Active Runs continue. If another device refreshes the same login and it expires, sign in again and import the new file.

### Choose OpenCode Free or a subscription

For keyless access, choose **Administration → Model services → Add model service → OpenCode Free**, then **Set as my chat default**. All users can also go to **Settings → Models & tools → My chat default** to choose Free, use a personal Go subscription or restore the default assistant. Reopen the chat to see the selection. Free models run through the [official OpenCode client](https://opencode.ai/docs/console/api/inference/). Runs stop when free usage runs out without switching to paid models. This preference applies only to your web chats.

### Use OpenCode as a system model provider

In **Administration → Model services**, add **OpenCode** (pay as you go) or **OpenCode Go** (subscription). Enter a workspace API key, select a model and save. **Set as default** applies the service to regular and system assistants for users following system settings. Individual provider choices still take precedence.

Requests to this service share workspace usage. With [Use balance](https://opencode.ai/docs/console/go/#usage-beyond-limits) enabled, Go overages draw from the workspace balance. Personal chat defaults remain separate.

### Chat and run tasks with OpenCode

Choose an assistant with network access to developer sites or higher. Choose **OpenCode Free** or **Personal Go** from the model menu in the composer. The first launch can take a few minutes. OpenCode and the model provider receive your task, files read and tool results. Keep sensitive data out. With Shell off, the assistant uses an empty temporary directory. With Shell on, use **Git** to select a checkout. OpenCode has no terminal access.

- **OpenCode Free** needs no key. Roundpen checks the CLI catalog and stops if no eligible zero-cost model is available.
- **OpenCode Go** uses your personal [OpenCode Console](https://opencode.ai/console) API key. Verify your key, check five-hour, weekly and monthly usage, then pick a model. Keys are encrypted per user. Disconnect to remove yours. Roundpen blocks a new Run if a limit is already reached. Disable [Use balance](https://opencode.ai/docs/console/go/#usage-beyond-limits) in OpenCode to prevent overage charges during a Run.

A temporary selection applies to one Run, then your chat default is restored. **Continue this conversation** keeps your selection on the current page. Each turn can include up to 12 consecutive question and answer pairs (32 KiB total) from the same session, checkout and OpenCode selection. The default assistant history, raw tool outputs and thoughts stay out of replay. Retrying runs the original prompt separately with its original executor and Go model.

- **Browser and NAS** actions include navigating, inspecting, clicking and typing, listing granted folders, finding files, reading text, creating folders, copying, moving and renaming. Approve each action and workspace edit individually. Assistant capabilities, network rules and directory grants still apply. Deletion, page scripts and batch file operations are unavailable.
- **Schedules and background agents** can use separate executors. Select a Go model above first if desired. Save your choices in the OpenCode panel. Both default to the platform assistant. Changes apply to future jobs across your account, including existing schedules. If your allowance runs out, a model becomes unavailable or you disconnect Go, affected jobs stop with an error. You can switch back to the default assistant.
- **Scheduled task results** appear by name on the home screen of the originating chat. Select a result to open its run, or use assistant details for tasks created outside a chat. Three consecutive failures pause the schedule. Success or manual resumption resets the count.
- **Scheduled tasks** can read granted files, save progress, request confirmation and submit results. Browse mode allows navigation and snapshots of listed sites. **Project workers** require Shell access. Implementers and testers can edit project files directly. Reviewers are read-only. Keep the default assistant for jobs requiring terminal commands.

### On-demand development environments

| Tools | Common inputs |
| --- | --- |
| Python | `.python-version`, `pyproject.toml`, `uv.lock`, `requirements.txt` |
| Node.js with npm, pnpm or Yarn | `.nvmrc`, `.node-version`, `package.json`, lockfiles |
| Go | `go` and `toolchain` in `go.work` or `go.mod` |
| Rust | `rust-toolchain.toml`, `rust-toolchain`, `Cargo.toml`, `Cargo.lock` |

Choose a language manually for a Git project without a recognized manifest. Inspection reads declarations and checks installed tools. Setup installs the selected toolchains and creates Python virtual environments outside the repository. Dependency commands are suggestions for a separate task, where normal permissions apply to project scripts. New development containers share a persistent cache per user. Older containers display a notice if their cache is temporary.

In persistent Docker agent sandboxes, install user commands in `~/.local/bin`. Interactive and scheduled Bash tools search this directory after managed toolchains and system binaries. Keep any private libraries in the home directory. System package installation still depends on the container user's permissions.

The sandbox keeps the workspace owner's numeric UID and GID. Roundpen fills in missing account records in the standard container so SSH, Git and rsync can find `/home/roundpen`. SSH still requires valid credentials and a verified host key.

fnOS tries mirrors in China first. Other installations default to upstream sources. Set `ROUNDPEN_DEV_MIRROR` to `cn`, `official` or `offline` and restart the service. When network access is disabled, setup can only reuse local tools. `ROUNDPEN_IMAGE_MIRRORS` controls container image pulls separately. See [download sources and limits](docs/development-environments.md).

## Continue working in a project

Once a Git Run captures its baseline, Roundpen groups it by account and local checkout. Separate copies of the same remote stay separate. Choose **Continue work** to reuse the project directory and conversation. On opening a project, the configured model summarizes up to five recent completed Runs. If unavailable, the page shows the latest result.

Other Runs can stay independent. Link one from its details to an existing or new project. Unlinking preserves the transcript and changes. Merging projects combines their history views, keeps directories and conversations separate, and can be undone.

## Everyday use

| Goal | Where to go |
| --- | --- |
| Inspect a failed attempt and retry it | Run history and details |
| Add a workspace file to a task | Files → Add to draft |
| Schedule reports and follow up on work | Assistant routines, issues and projects |
| Connect a Git host, work app or MCP service | Personal settings → Connected apps |
| Pick your preferred model and tools | Personal settings → Models & tools |
| Manage models, web search, browsers and proxies | Administration |

The **Roundpen Free Trial** includes 100 lifetime turns shared by all users on a device. The allowance does not reset daily. Each message to the assistant counts as one turn, including any tool calls it makes. OpenCode Free has a separate allowance. Configure an OpenAI- or Anthropic-compatible provider in **Administration → Model services** to use your own service. Your deployment stores workspaces and Run history. External models, search engines, connected apps and download providers receive requests when used. Limit file, shell and network permissions to what each task needs.

## Develop Roundpen

```bash
make setup
make dev-check
make dev
```

The [development console](http://127.0.0.1:19000) connects to the API on port `19001`. Run `make test` for Go tests or `make build` to build `roundpend` with the embedded web console.

[Configuration](.env.example) · [Project layout](docs/architecture/project-layout.md) · [Workspaces](docs/workspace-layout.md) · [Browsers](docs/architecture/browser-env.md) · [Permissions](docs/security.md) · [Authentication](docs/auth.md) · [Connectors](docs/connectors.md) · [Skills](docs/skills.md)

Licensed under [Apache License 2.0](LICENSE).
