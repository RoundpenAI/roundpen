// Package main is the Roundpen control-plane daemon (roundpend).
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/RoundpenAI/roundpen/internal/acp/opencode"
	"github.com/RoundpenAI/roundpen/internal/acp/sysagent"
	"github.com/RoundpenAI/roundpen/internal/agentsession"
	"github.com/RoundpenAI/roundpen/internal/api/auth"
	"github.com/RoundpenAI/roundpen/internal/assistant"
	"github.com/RoundpenAI/roundpen/internal/authz"
	"github.com/RoundpenAI/roundpen/internal/browser"
	"github.com/RoundpenAI/roundpen/internal/config"
	"github.com/RoundpenAI/roundpen/internal/developervoice"
	"github.com/RoundpenAI/roundpen/internal/download"
	"github.com/RoundpenAI/roundpen/internal/gitcred"
	"github.com/RoundpenAI/roundpen/internal/httplisten"
	"github.com/RoundpenAI/roundpen/internal/httpx"
	"github.com/RoundpenAI/roundpen/internal/imconnect"
	"github.com/RoundpenAI/roundpen/internal/installid"
	"github.com/RoundpenAI/roundpen/internal/issue"
	"github.com/RoundpenAI/roundpen/internal/issuescan"
	"github.com/RoundpenAI/roundpen/internal/llmgw"
	"github.com/RoundpenAI/roundpen/internal/memory"
	"github.com/RoundpenAI/roundpen/internal/nasscene"
	"github.com/RoundpenAI/roundpen/internal/oauth"
	"github.com/RoundpenAI/roundpen/internal/plugins"
	"github.com/RoundpenAI/roundpen/internal/policy"
	"github.com/RoundpenAI/roundpen/internal/preview"
	"github.com/RoundpenAI/roundpen/internal/proactive"
	"github.com/RoundpenAI/roundpen/internal/project"
	"github.com/RoundpenAI/roundpen/internal/promptsuggest"
	"github.com/RoundpenAI/roundpen/internal/routine"
	"github.com/RoundpenAI/roundpen/internal/sandbox"
	"github.com/RoundpenAI/roundpen/internal/search"
	"github.com/RoundpenAI/roundpen/internal/secretbox"
	"github.com/RoundpenAI/roundpen/internal/settingitems"
	"github.com/RoundpenAI/roundpen/internal/settings"
	"github.com/RoundpenAI/roundpen/internal/skillpacks"
	"github.com/RoundpenAI/roundpen/internal/skillruntime"
	"github.com/RoundpenAI/roundpen/internal/skillstore"
	"github.com/RoundpenAI/roundpen/internal/storage"
	"github.com/RoundpenAI/roundpen/internal/template"
	"github.com/RoundpenAI/roundpen/internal/ui"
	"github.com/RoundpenAI/roundpen/internal/userenv"
	"github.com/RoundpenAI/roundpen/internal/webpush"
	"github.com/RoundpenAI/roundpen/internal/workspace"
	"github.com/RoundpenAI/roundpen/internal/workspace/local"
	"github.com/RoundpenAI/roundpen/internal/workspace/sshfs"
)

func main() {
	if err := config.LoadDotEnv(".env"); err != nil {
		fmt.Fprintf(os.Stderr, "config: %v\n", err)
	}
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(os.Stderr, "config: %v\n", err)
		os.Exit(1)
	}

	logger, dataRoot := newLogger(cfg)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	db := openStorage(ctx, cfg, logger)
	defer db.Close()

	trust, err := httpx.ParseTrust(cfg.TrustedProxies)
	if err != nil {
		logger.Error("trusted proxies", slog.Any("err", err))
		os.Exit(1)
	}
	httpx.SetDefaultTrust(trust)

	// Master key sealing DB secrets (upstream API keys, settings payload).
	// Lives under the local DataRoot — EffectiveDataRoot may point at a
	// remote Docker host in SSH mode, but this file is read by roundpend.
	secretBox, err := secretbox.LoadOrGenerate(filepath.Join(cfg.DataRoot, "secret.key"), cfg.SecretKey, logger)
	if err != nil {
		logger.Error("secret master key", slog.Any("err", err))
		os.Exit(1)
	}

	freeEnv := llmgw.LoadFreeEnv()
	installIdentity, err := installid.LoadOrGenerate(installid.Dir(cfg.DataRoot), freeEnv.TokenTTL, logger)
	if err != nil {
		logger.Error("install identity", slog.Any("err", err))
		os.Exit(1)
	}
	logger.Info("install identity ready", slog.String("install_id", installIdentity.InstallID))

	settingsStore := settings.NewStore(db.SQL, secretBox)
	itemsStore := settingitems.NewPGStore(db.SQL, secretBox)
	// Refuse to run against secrets sealed by a different key: every read would
	// blank those fields, and the next save would overwrite the stored secret.
	if err := settingsStore.VerifySecrets(ctx); err != nil {
		abortOnKeyMismatch(cfg, logger, err)
	}
	if err := itemsStore.VerifySecrets(ctx); err != nil {
		abortOnKeyMismatch(cfg, logger, err)
	}
	appSettings, err := settings.Bootstrap(ctx, settingsStore, cfg)
	if err != nil {
		logger.Error("settings bootstrap", slog.Any("err", err))
		os.Exit(1)
	}
	allowRegistration := newRegistrationGate(cfg)

	userStore := storage.NewUserStore(db)
	sessionStore := storage.NewSessionStore(db)
	bootstrapAdmin(ctx, cfg, userStore, logger)

	itemsReg, err := settingitems.NewRegistry(
		[]settingitems.KindDef{userenv.ProxyKind(), search.Kind(), browser.Kind(), llmgw.Kind()},
		append(append(append(userenv.ProxySlots(), search.Slots()...), browser.Slots()...), llmgw.Slots()...),
	)
	if err != nil {
		logger.Error("setting items registry", slog.Any("err", err))
		os.Exit(1)
	}
	itemsCat := settingitems.NewCatalog(itemsStore, itemsReg)
	if err := itemsCat.Reload(ctx); err != nil {
		logger.Error("setting items load", slog.Any("err", err))
		os.Exit(1)
	}
	// Configuration that used to live in the settings document now seeds items:
	// the stored document wins where it has a value, the environment fills the
	// rest (fresh installs have none of those keys).
	storedLegacy, err := settingsStore.LoadLegacy(ctx)
	if err != nil {
		logger.Error("setting items legacy read", slog.Any("err", err))
		os.Exit(1)
	}
	if err := importLegacyItems(ctx, itemsCat, storedLegacy.Overlay(settings.FromConfigLegacy(cfg)), logger); err != nil {
		logger.Error("setting items legacy import", slog.Any("err", err))
		os.Exit(1)
	}
	// Items may also be written by another daemon sharing this database.
	go itemsCat.RefreshLoop(ctx, 30*time.Second)

	wsFS, err := newWorkspaceFS(cfg, dataRoot, logger)
	if err != nil {
		logger.Error("workspace", slog.Any("err", err))
		os.Exit(1)
	}

	var mgr sandbox.Manager
	var sbSvc *sandbox.Service
	store := storage.NewSandboxStore(db)
	tplStore := template.NewStore(db.SQL)
	tplSvc := template.NewService(tplStore, cfg.DefaultImage)
	if err := tplSvc.Seed(ctx, cfg.Backend); err != nil {
		logger.Error("template seed", slog.Any("err", err))
		os.Exit(1)
	}

	browserHub := browser.NewHub(dataRoot, logger)
	if err := browserHub.ConfigureStorage(secretBox); err != nil {
		logger.Error("browser profile encryption failed", "err", err)
		os.Exit(1)
	}
	browserHub.SetConfig(cfg)
	defer browserHub.Close()

	bs := newBackendSet(cfg, dataRoot, wsFS, browserHub, tplSvc, store, logger)
	defer func() { _ = bs.engine.Close() }()
	mgr = bs.sandboxes
	sbSvc = bs.sandboxes
	probe := bs.probe

	mux, previewHandler, userHandler := newCoreMux(cfg, mgr, tplSvc, browserHub, userStore, sessionStore, allowRegistration)
	if cfg.PreviewDomain != "" {
		// Booked preview names only exist under a wildcard zone; without one
		// the router never sees those hosts, so the store stays unset.
		previewHandler.Claims = &preview.ClaimStore{DB: db.SQL}
	}

	envSvc, envHandler, oauthSvc, connectorsSvc, mcpSvc, setupSvc, setupHandler := mountEnvStack(mux, db, cfg, mgr, sbSvc, userStore, sessionStore, probe, allowRegistration, itemsCat, secretBox)
	userHandler.OnProfileChange = func(ctx context.Context, userID string) {
		envSvc.ReinjectGit(context.WithoutCancel(ctx), userID)
	}
	(&settingitems.Handler{Cat: itemsCat, Envs: envRebuilder{svc: envSvc}}).Mount(mux)

	memStore := memory.NewPgStore(db)
	memSvc := &memory.Service{Store: memStore, Logger: logger}
	go memory.RunPurge(ctx, memStore, logger, time.Hour)

	gw, reconfigureLLMGW, userVKey := mountLLMGateway(ctx, mux, db, cfg, secretBox, memStore, memSvc, itemsCat, installIdentity.MintToken, installIdentity.PublicKeyHex(), logger)

	settingsSvc := newSettingsService(settingsStore, cfg, appSettings, envSvc.SetAgentImage, sbSvc, tplSvc, probe, reconfigureLLMGW, itemsCat)
	(&settings.Handler{Svc: settingsSvc}).Mount(mux)
	(&developervoice.Handler{Relay: cfg.OAuthRelay, Install: installIdentity}).Mount(mux)
	pluginSvc := &plugins.Service{Settings: settingsSvc}
	oauthSvc.GitHubRelay = cfg.OAuthRelay
	oauthSvc.Install = installIdentity
	connectorsSvc.Relay = cfg.OAuthRelay
	connectorsSvc.Install = installIdentity
	oauthSvc.SelfHostedGitEnabled = func() bool { return pluginSvc.IsEnabled(plugins.SelfHostedGit) }
	(&plugins.Handler{Svc: pluginSvc}).Mount(mux)

	setupHandler.EnableLLMGW = func(ctx context.Context) error {
		cur := settingsSvc.Current()
		if cur.LlmgwEnabled {
			return nil
		}
		cur.LlmgwEnabled = true
		return settingsSvc.Update(ctx, cur)
	}

	// Zero-config FREE: fresh installs get the built-in cloud model without an
	// admin click. Already-bound BYOK (or an intentional gateway-off with
	// bindings still present) is left alone. Quota / 429 later cues BYOK.
	if err := llmgw.EnsureDefaultFree(ctx, itemsCat, freeEnv, setupHandler.EnableLLMGW); err != nil {
		logger.Error("seed default free llm", slog.Any("err", err))
		os.Exit(1)
	}

	(&memory.Handler{Store: memStore, Service: memSvc}).Mount(mux)

	publicURL := publicBaseURL(cfg)

	setupSvc.PlanLLM = newLLMPlanner(cfg, publicURL, gw, itemsCat)

	proxyForUser := wireEnvService(envSvc, publicURL, gw, userVKey, itemsCat)
	// REST and MCP use ephemeral contexts. Agent calls bind scoped storage.
	envHandler.BrowserPrivate = func(ctx context.Context, user string) bool {
		if browserHub.AgentSessionID(userenv.BrowserKey(user)) != "" {
			return true
		}
		id, _ := envSvc.BrowserSandboxID(ctx, user)
		return id != "" && browserHub.AgentSessionID(id) != ""
	}
	envHandler.BrowserBind = func(userID, key string) {
		if key != "" {
			browserHub.SetSource(key, envSvc.BrowserSourceFor(userID))
		}
	}
	// Safety net: when a hub key has no recorded source (e.g. the agent tool
	// path calls Hub.Ensure before Bind), resolve from the settings catalog so
	// a user-configured remote/cloud endpoint is never silently overridden by
	// the docker default.
	browserHub.SetSourceResolver(func(key string) (browser.Source, bool) {
		if uid, ok := strings.CutPrefix(key, "browser-"); ok && uid != "" {
			return envSvc.BrowserSourceFor(uid), true
		}
		return browser.Source{}, false
	})
	agentStore := &agentsession.Store{DB: db.SQL}
	assistantStore := &assistant.Store{DB: db.SQL}
	loopback := sysagent.LoopbackBase(cfg.HTTPAddr)
	if cfg := search.Resolve(itemsCat.Snapshot(), settingitems.SlotSearchDefault, ""); cfg.Endpoint != "" || cfg.APIKey != "" {
		endpoint := cfg.Endpoint
		if endpoint == "" {
			endpoint = "(default)"
		}
		logger.Info("web search enabled", "endpoint", endpoint, "api_key_set", cfg.APIKey != "")
	}
	autoEvaluator := newAutoEvaluator(loopback, settingsSvc, gw, itemsCat)

	routineStore := &routine.Store{DB: db.SQL}
	downloadStore := &download.Store{DB: db.SQL}
	acpMgr := newACPManager(loopback, cfg.PreviewDomain, mgr, envSvc, tplSvc, browserHub, agentStore, assistantStore, settingsSvc, gw, autoEvaluator, itemsCat, connectorsSvc, mcpSvc, routineStore, userStore, downloadStore, logger)

	pushSvc := newPushService(cfg, db, logger)
	if pushSvc != nil {
		(&webpush.Handler{Svc: pushSvc}).Mount(mux)
		logger.Info("web push enabled")
	} else {
		logger.Info("web push unavailable")
	}

	agentHandler, ticketStore, provisioner := newAgentAPI(cfg, db, logger, agentStore, assistantStore, mgr, gw, browserHub, envSvc, acpMgr, autoEvaluator, publicURL, proxyForUser, userVKey, itemsCat, pushSvc)
	agentHandler.OpenCode = &opencode.Accounts{DB: db.SQL, Box: secretBox}
	if cfg.LLMGW.Enabled {
		agentHandler.OpenCode.Items = itemsCat
	}

	// A pending assist ticket is only actionable while the process that raised
	// its permission request still holds the wait; nothing survives a restart,
	// so rows from a previous run (crash included) are closed on boot.
	if n, err := ticketStore.CancelStalePending(ctx, time.Now(), "上次运行遗留的协助单已作废"); err != nil {
		logger.Warn("cancel leftover assist tickets", slog.Any("err", err))
	} else if n > 0 {
		logger.Info("cancelled leftover assist tickets", "count", n)
	}
	// Same for chat tool rows: execution dies with the process, so open
	// pending/in_progress calls must land in a terminal status or the UI spins.
	if n, err := agentStore.FailOpenToolCalls(ctx, "interrupted"); err != nil {
		logger.Warn("fail leftover open tool calls", slog.Any("err", err))
	} else if n > 0 {
		logger.Info("failed leftover open tool calls", "count", n)
	}
	if err := agentStore.InterruptRuns(ctx); err != nil {
		logger.Warn("mark interrupted runs", slog.Any("err", err))
	}

	agentHandler.BrowserAssistant = func(ctx context.Context, user, target string) (string, error) {
		a, err := assistantStore.EnsureSystem(ctx, user)
		if err != nil {
			return "", fmt.Errorf("无法获取系统助手")
		}
		p := assistant.PolicyProfile(a)
		if !policy.CheckCapability(p, "browser").Allowed || !policy.CheckNetwork(p, target).Allowed {
			return "", fmt.Errorf("请先在系统助手设置中允许浏览器并授权目标网站")
		}
		return a.ID, nil
	}
	browserHub.OnVerification = agentHandler.BrowserVerification
	agentHandler.Workspace = func(ctx context.Context, owner string) (string, error) {
		slot, err := envSvc.Store.Get(ctx, owner, userenv.SlotAgent)
		if err != nil || slot == nil {
			return "", fmt.Errorf("workspace unavailable")
		}
		return sbSvc.WorkspaceHostPath(ctx, slot.SandboxID)
	}
	agentHandler.Mount(mux)
	issueStore := &issue.Store{DB: db.SQL}
	projectStore := &project.Store{DB: db.SQL}
	agentHandler.Profiles = projectSessionProfiler{
		Projects:   projectStore,
		Assistants: assistantStore,
	}
	pulseRunner := &issuescan.PulseRunner{
		Users:      userStore,
		UserGet:    userStore,
		Assistants: assistantStore,
		Issues:     issuescan.IssueStoreAdapter{Store: issueStore},
		Projects:   projectPulseLookup{Store: projectStore},
		Workers:    projectStore,
		Starter:    pulseSessionStarter{H: agentHandler},
		ACP:        boardScanACP{M: acpMgr},
		Turns:      agentHandler,
		Log:        logger,
	}
	pulseHook := pulseEnqueue{R: pulseRunner}
	projectRunner := &project.Runner{
		Store:     projectStore,
		Users:     userStore,
		Starter:   projectWorkerStarter{H: agentHandler},
		ACP:       acpMgr,
		Turns:     agentHandler,
		Notes:     agentStore,
		Messages:  agentStore,
		Log:       logger,
		Pulse:     pulseHook,
		IssueKeys: issueStore,
	}
	// Running workers only exist as in-process goroutines; a leftover DB row
	// after crash/restart blocks the per-user serial queue forever.
	projectRunner.RecoverOrphans(ctx)
	go projectRunner.Loop(ctx)
	go pulseRunner.Loop(ctx)
	logger.Info("issue work pulse enabled")
	(&issue.Handler{
		Store:     issueStore,
		Projects:  projectStore,
		Pulse:     pulseHook,
		Continues: taskSessionContinuer{Workers: projectStore, H: agentHandler, Log: logger},
	}).Mount(mux)
	promptSuggestSvc := &promptsuggest.Service{
		Settings: func() settings.SuggestedPrompts { return settingsSvc.Current().SuggestedPrompts },
		Sessions: agentStore,
		LLM: &promptsuggest.Generator{
			Endpoint: func() (string, string) {
				target, ok := llmgw.Resolve(itemsCat.Snapshot(), settingitems.SlotLLMClassifier, "")
				if !ok {
					return "", ""
				}
				return strings.TrimRight(loopback, "/") + target.RelayPath(), target.Model
			},
			APIKey: gw.InternalKey(),
		},
	}
	(&project.Handler{
		Workspace:  agentHandler.Workspace,
		Summarize:  promptSuggestSvc.LLM.Complete,
		Store:      projectStore,
		Assistants: assistantStore,
		Sessions:   agentStore,
		Starter:    agentHandler,
		Workers:    agentHandler,
		Issues:     issueIDResolver{Store: issueStore},
		Runner:     projectRunner,
		Dirs: projectDirSeeder{
			Envs: envSvc, Paths: sbSvc, Exec: sbSvc,
			PATs: &gitcred.Store{DB: db.SQL}, Idents: oauthSvc,
		},
		GitCreds: &gitcred.Store{DB: db.SQL},
		Log:      logger,
	}).Mount(mux)
	routineRunner := &routine.Runner{
		External:   agentHandler.OpenCodeRoutine,
		Store:      routineStore,
		Users:      userStore,
		Assistants: assistantStore,
		Envs:       envSvc,
		Starter:    agentHandler,
		ACP:        acpMgr,
		Sessions:   agentStore,
		Log:        logger,
	}
	(&routine.Handler{
		Store:      routineStore,
		Assistants: assistantStore,
		Sessions:   agentStore,
		Issues:     issueStore,
		Tickets:    ticketStore,
		OnContinue: routineRunner.StartContinue,
	}).Mount(mux)
	denialStore := &policy.DenialStore{DB: db.SQL}

	lang, imDataDir, imProvider := imconnect.EnvDefaults()
	var imSup *imconnect.Supervisor
	if cfg.IMEnabled {
		imSup, err = imconnect.NewSupervisor(imconnect.Deps{
			Assistants:  assistantStore,
			Store:       agentStore,
			ACP:         acpMgr,
			Users:       userStore,
			Provisioner: provisioner,
			LLMGW:       gw,
			LLMEnv:      llmEnvFor(itemsCat, publicURL),
			Provider:    imProvider,
			Lang:        lang,
			DataDir:     imDataDir,
		})
		if err != nil {
			logger.Error("imconnect supervisor", slog.Any("err", err))
			imSup = nil
		}
	} else {
		// Secondary instances sharing a DB must not race the primary one for the
		// same chat platform connections.
		logger.Info("ROUNDPEN_IM_ENABLED is off — IM engines skipped (set it to true to start them)")
	}

	nasSceneStore := &nasscene.Store{DB: db.SQL, Assistants: assistantStore, Routines: routineStore}
	asstHandler := &assistant.Handler{
		Store:    assistantStore,
		Sessions: agentStore,
		Starter:  agentHandler,
		Tickets:  ticketStore,
		Denials:  denialStore,
		IM:       imSup,
		Suggest:  promptSuggestSvc,
		OnDisabled: func(ctx context.Context, assistantID string) {
			_ = routineStore.PauseByAssignee(ctx, assistantID)
		},
		OnTicketResolved: routineRunner.HandleTicket,
		OnList: func(ctx context.Context, user *storage.User) error {
			if user == nil {
				return nil
			}
			on, err := nasSceneStore.Enabled(ctx, user.Username, user.AuthProvider)
			if err != nil || !on {
				return err
			}
			_, err = nasSceneStore.Ensure(ctx, user.Username)
			return err
		},
	}
	asstHandler.Mount(mux)
	(&nasscene.Handler{Store: nasSceneStore}).Mount(mux)
	skillstore.Mount(ctx, mux, installIdentity, cfg.DataRoot, skillruntime.Services{
		DB: db.SQL, Box: secretBox, Push: pushSvc, IM: imSup,
	}, skillpacks.Builtins()...)
	(&download.Handler{Store: downloadStore}).Mount(mux)
	if imSup != nil {
		routineRunner.Notify = imSup.Notify
	}
	go routineRunner.Loop(ctx)

	gitCredStore := &gitcred.Store{DB: db.SQL}
	proactiveRunner := &proactive.Runner{
		Users:      userStore,
		Assistants: assistantStore,
		Sessions:   agentStore,
		Quiet:      proactive.SQLQuietClock{DB: db.SQL},
		Store:      &proactive.Store{DB: db.SQL},
		Scanner: &proactive.Scanner{
			Issues: issueStore,
			GitHub: proactive.GitHubTokenFunc(func(ctx context.Context, userID string) (string, error) {
				pats, err := gitCredStore.List(ctx, userID)
				if err != nil {
					pats = nil
				}
				idents, err := oauthSvc.CredsForUser(ctx, userID)
				if err != nil {
					idents = nil
				}
				for _, c := range gitcred.MergeCreds(pats, idents) {
					if strings.TrimSpace(c.Token) == "" {
						continue
					}
					if c.Provider == gitcred.ProviderGitHub || c.Host == "github.com" {
						return c.Token, nil
					}
				}
				return "", nil
			}),
			Gmail: proactive.GmailSearchFunc(func(ctx context.Context, userID, q string, maxResults int) ([]proactive.GmailHit, error) {
				rows, err := connectorsSvc.SearchGmail(ctx, userID, q, maxResults)
				if err != nil {
					return nil, err
				}
				out := make([]proactive.GmailHit, 0, len(rows))
				for _, r := range rows {
					out = append(out, proactive.GmailHit{
						ID: r.ID, Subject: r.Subject, From: r.From, Snippet: r.Snippet,
					})
				}
				return out, nil
			}),
			OnThisDay: &proactive.OnThisDay{Grants: proactive.AssistantGrants{Assistants: assistantStore}},
			Log:       logger,
		},
		Log: logger,
	}
	go agentHandler.RunBrowserTasks(ctx, userStore)
	if pushSvc != nil {
		proactiveRunner.Push = pushSvc
	}
	go proactiveRunner.Loop(ctx)
	logger.Info("proactive recall enabled")

	boardScanRunner := &issuescan.Runner{
		Users:      userStore,
		UserGet:    userStore,
		Assistants: assistantStore,
		Quiet:      proactive.SQLQuietClock{DB: db.SQL},
		Issues:     issueStore,
		Store:      &issuescan.Store{DB: db.SQL},
		Starter:    boardScanStarter{H: agentHandler},
		ACP:        boardScanACP{M: acpMgr},
		Log:        logger,
	}
	go boardScanRunner.Loop(ctx)
	logger.Info("issue board scan enabled")

	if imSup != nil {
		if err := imSup.StartAll(ctx); err != nil {
			logger.Error("imconnect start", slog.Any("err", err))
		}
	}

	// Console SPA last — catch-all for non-API GET paths (embedded via internal/ui).
	mux.Handle("/", ui.Handler())

	// Gitea access tokens expire (1h by default): keep them fresh and push the
	// new token into any running agent sandbox, or long sessions lose push.
	go oauthRefresher(ctx, oauthSvc, envSvc, logger)

	// Preview subdomains sit outside the console stack: their requests carry a
	// preview token, not a console session, and every path on them belongs to
	// the previewed app rather than to the SPA.
	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           stripGatewayHeaders(previewHandler.VhostRouter(fnosConsoleWrapper(cfg, auth.Middleware(userStore, sessionStore)(mux)))),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      0, // LLM relay and terminal WS stream past a write deadline
		IdleTimeout:       120 * time.Second,
	}

	// fnOS unified-gateway SSO listens on a Unix socket beside the TCP listener.
	// The no-fnOS build compiles the feature out, so this is a no-op there.
	gwCloser, err := installFnosGateway(cfg, userStore, sessionStore, mux, logger)
	if err != nil {
		logger.Error("fnos gateway", slog.Any("err", err))
		os.Exit(1)
	}

	go func() {
		logger.Info("http listening", slog.String("addr", cfg.HTTPAddr))
		if err := httplisten.Serve(srv, cfg.HTTPAddr); err != nil && err != http.ErrServerClosed {
			logger.Error("http server", slog.Any("err", err))
			stop()
		}
	}()

	<-ctx.Done()
	if imSup != nil {
		imSup.StopAll()
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
	if gwCloser != nil {
		_ = gwCloser.Close()
	}
	logger.Info("roundpend shut down")
}

// stripGatewayHeaders removes the fnOS gateway identity headers from requests
// reaching the TCP listener. Only the Unix-socket gateway chain may trust
// X-Trim-*; scrubbing them here stops a TCP client from forging an identity
// (the socket middleware is the primary gate; this is defence in depth).
func stripGatewayHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for name := range r.Header {
			if strings.HasPrefix(name, "X-Trim-") {
				r.Header.Del(name)
			}
		}
		next.ServeHTTP(w, r)
	})
}

func newWorkspaceFS(cfg *config.Config, dataRoot string, logger *slog.Logger) (workspace.FS, error) {
	if cfg.WorkspaceUsesSSH() {
		fs, err := sshfs.NewFromDockerHost(cfg.DockerHost, dataRoot)
		if err != nil {
			return nil, err
		}
		logger.Info("using ssh workspace fs",
			slog.String("docker_host", cfg.DockerHost),
			slog.String("remote_root", dataRoot),
		)
		return fs, nil
	}
	if err := os.MkdirAll(dataRoot, 0o755); err != nil {
		return nil, err
	}
	return local.New(dataRoot), nil
}

// internalDialer adapts sandbox.Service for the browser hub: the hub dials
// sandboxes from inside the control plane, so it carries an internal admin
// actor (sandbox.Service.Dial authorizes via authz).
type internalDialer struct {
	sandbox *sandbox.Service
}

func (d internalDialer) Dial(ctx context.Context, sandboxID string, destPort int) (net.Conn, error) {
	ctx = authz.WithActor(ctx, authz.Actor{Username: "roundpend", Admin: true})
	return d.sandbox.Dial(ctx, sandboxID, destPort)
}

// oauthRefresher refreshes expiring federated tokens and re-injects the git
// credentials of the affected users' running agent sandboxes.
func oauthRefresher(ctx context.Context, svc *oauth.Service, envs *userenv.Service, logger *slog.Logger) {
	const interval = 10 * time.Minute
	// Refresh anything expiring within 30 minutes; injected tokens must stay
	// usable for a sandbox that runs long between EnsureAgent calls.
	const horizon = 30 * time.Minute
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			users, err := svc.RefreshExpiring(ctx, time.Now().Add(horizon))
			if err != nil {
				logger.Warn("oauth refresh", slog.Any("err", err))
				continue
			}
			for _, user := range users {
				envs.ReinjectGit(ctx, user)
			}
			if len(users) > 0 {
				logger.Info("oauth tokens refreshed", slog.Int("users", len(users)))
			}
		}
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// abortOnKeyMismatch stops startup when the master key cannot open secrets
// sealed by an earlier run (usually a different ROUNDPEN_DATA_ROOT). Reads
// would blank those fields and the next save would destroy the stored secret,
// so the daemon refuses to boot unless ROUNDPEN_ALLOW_KEY_MISMATCH=1 asks for
// the recovery flow where the key is gone and the secrets are re-entered by hand.
func abortOnKeyMismatch(cfg *config.Config, logger *slog.Logger, err error) {
	keySource := filepath.Join(cfg.DataRoot, "secret.key")
	if strings.TrimSpace(cfg.SecretKey) != "" {
		keySource = "ROUNDPEN_SECRET_KEY"
	}
	logger.Error("secrets master key cannot open stored secrets",
		slog.Any("err", err), "data_root", cfg.DataRoot, "key_source", keySource)
	if cfg.AllowKeyMismatch {
		logger.Warn("ROUNDPEN_ALLOW_KEY_MISMATCH=1: starting with blanked secrets")
		return
	}
	os.Exit(1)
}
