package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/RoundpenAI/roundpen/internal/browser"
	"github.com/RoundpenAI/roundpen/internal/userenv"
)

// BrowserSlot starts the user's Browser environment (Chrome / CDP).
type BrowserSlot interface {
	EnsureBrowser(ctx context.Context, userID string) (*userenv.BrowserTarget, error)
	BrowserSourceFor(userID string) browser.Source
}

// BrowserBinder attaches a browser Engine for System Agent sessions.
type BrowserBinder struct {
	Hub         *browser.Hub
	Slots       BrowserSlot
	SessionID   string
	AssistantID string
	Temporary   bool
	Workspace   *AgentBinder
}

func (b *BrowserBinder) resolveID(ctx context.Context, userID string) (string, error) {
	if b != nil && b.Slots != nil && strings.TrimSpace(userID) != "" {
		target, err := b.Slots.EnsureBrowser(ctx, userID)
		if err != nil {
			return "", fmt.Errorf("ensure browser environment: %w", err)
		}
		if target == nil || target.Key == "" {
			return "", fmt.Errorf("browser is not available")
		}
		return target.Key, nil
	}
	if b == nil {
		return browser.AgentBrowserID(""), nil
	}
	return browser.AgentBrowserID(b.SessionID), nil
}

type browserSessionKey struct{}

func (b *BrowserBinder) wrap(t Tool) Tool {
	if t.Name == "browser_click" || t.Name == "browser_press" || t.Name == "browser_type" {
		t.PrepareTarget = func(ctx context.Context, actor Actor, args json.RawMessage) (string, func(context.Context) context.Context, error) {
			if b.Hub == nil {
				return "", nil, browser.ErrPageChanged
			}
			id, err := b.resolveID(ctx, actor.Username)
			if err != nil {
				return "", nil, browser.ErrPageChanged
			}
			var in struct{ Ref string }
			if json.Unmarshal(args, &in) != nil {
				return "", nil, browser.ErrPageChanged
			}
			return b.Hub.PrepareAction(ctx, id, b.SessionID, in.Ref)
		}
	}
	call := t.Call
	t.Call = func(ctx context.Context, actor Actor, args json.RawMessage) (string, error) {
		if t.PrepareTarget != nil && !browser.HasActionTarget(ctx) {
			return "", fmt.Errorf("此操作需要本人单次确认")
		}
		if b.Hub == nil {
			return "", fmt.Errorf("browser hub not configured")
		}
		id, err := b.resolveID(ctx, actor.Username)
		if err != nil {
			if wrapped := WrapBrowserEnsure(err); wrapped != err {
				return "", wrapped
			}
			return "", fmt.Errorf("浏览器环境尚未就绪，请检查服务配置")
		}
		var src browser.Source
		profile := browser.Profile{ID: "ephemeral:" + id}
		if b.Slots != nil && actor.Username != "" {
			src = b.Slots.BrowserSourceFor(actor.Username)
			if b.AssistantID != "" && !b.Temporary {
				profile = browser.ScopedProfile(b.Hub.ProfileRoot(), actor.Username, b.AssistantID, "", src)
			}
		}
		return b.Hub.WithAgent(ctx, id, b.SessionID, actor.Username, b.AssistantID, src, profile, func(sess *browser.Session) (string, error) {
			return call(context.WithValue(ctx, browserSessionKey{}, sess), actor, args)
		})
	}
	return t
}

// RegisterBrowser adds browser_* tools (aligned with Browser MCP).
// Raw screenshots and arbitrary script evaluation are not agent tools.
func RegisterBrowser(r *Registry, binder *BrowserBinder) {
	if r == nil || binder == nil {
		return
	}
	register := func(t Tool) {
		r.Register(binder.wrap(t))
	}
	if binder.Workspace != nil {
		register(binder.downloadTool())
	}
	register(Tool{
		Name:        "browser_start",
		Description: "Start or resume the System Agent browser environment (Chrome container). Call this first if other browser tools report the environment is stopped.",
		Mutating:    true,
		Parameters:  objectSchema(map[string]any{}),
		Call: func(ctx context.Context, actor Actor, _ json.RawMessage) (string, error) {
			sess := ctx.Value(browserSessionKey{}).(*browser.Session)
			return fmt.Sprintf(`{"ok":true,"url":%q,"hubId":%q}`, browser.PublicURL(sess.Engine.URL()), sess.SandboxID), nil
		},
	})
	register(Tool{
		Name: "browser_navigate",
		Description: "Navigate the System Agent browser to a URL. " +
			"For read-only page content, prefer WebFetch first unless the user asked for the browser; " +
			"use this after WebFetch fails or when interaction / login / JS rendering is required.",
		Mutating: true,
		Parameters: objectSchema(map[string]any{
			"url": map[string]any{"type": "string"},
		}, "url"),
		Call: func(ctx context.Context, actor Actor, args json.RawMessage) (string, error) {
			var in struct {
				URL string `json:"url"`
			}
			if err := json.Unmarshal(args, &in); err != nil || strings.TrimSpace(in.URL) == "" {
				return "", fmt.Errorf("url is required")
			}
			sess := ctx.Value(browserSessionKey{}).(*browser.Session)
			if err := browser.ValidateStartURL(in.URL); err != nil {
				return "", err
			}
			if err := sess.Engine.Navigate(ctx, in.URL); err != nil {
				return "", err
			}
			return fmt.Sprintf(`{"ok":true,"url":%q}`, browser.PublicURL(sess.Engine.URL())), nil
		},
	})
	register(Tool{
		Name:        "browser_snapshot",
		Description: "Read current controls, their exact refs and an excerpt of visible page text. Refresh after a page change, before retrying a stale ref, or to verify the outcome of a click or submit. If about:blank after reconnect, navigate to the intended page first.",
		Parameters:  objectSchema(map[string]any{}),
		Call: func(ctx context.Context, actor Actor, _ json.RawMessage) (string, error) {
			sess := ctx.Value(browserSessionKey{}).(*browser.Session)
			snap, err := sess.Engine.Snapshot(ctx)
			if err != nil {
				return "", err
			}
			raw, err := json.Marshal(snap)
			return string(raw), err
		},
	})
	register(Tool{
		Name:        "browser_hover",
		Description: "Hover an element by snapshot ref so CSS :hover and mouseover handlers can reveal hidden actions.",
		Parameters: objectSchema(map[string]any{
			"ref": map[string]any{"type": "string"},
		}, "ref"),
		Call: func(ctx context.Context, actor Actor, args json.RawMessage) (string, error) {
			var in struct {
				Ref string `json:"ref"`
			}
			if err := json.Unmarshal(args, &in); err != nil || in.Ref == "" {
				return "", fmt.Errorf("ref is required")
			}
			sess := ctx.Value(browserSessionKey{}).(*browser.Session)
			if err := sess.Engine.Hover(ctx, in.Ref); err != nil {
				return "", err
			}
			return `{"ok":true}`, nil
		},
	})
	register(Tool{
		Name:        "browser_explore",
		Description: "Read-only inspection of one URL. Never clicks, hovers or submits. Use browser_snapshot to read the result. Authentication requires the user to complete private takeover. Never request credentials in chat.",
		Mutating:    true,
		Parameters:  objectSchema(map[string]any{"url": map[string]any{"type": "string"}}, "url"),
		Call: func(ctx context.Context, actor Actor, args json.RawMessage) (string, error) {
			var in struct {
				URL string `json:"url"`
			}
			if err := json.Unmarshal(args, &in); err != nil || strings.TrimSpace(in.URL) == "" {
				return "", fmt.Errorf("url is required")
			}
			sess := ctx.Value(browserSessionKey{}).(*browser.Session)
			rep, err := browser.Explore(ctx, sess.Engine, browser.ExploreOpts{
				StartURL: in.URL,
			})
			if err != nil {
				return "", err
			}
			raw, err := json.Marshal(rep)
			return string(raw), err
		},
	})
	register(Tool{
		Name:        "browser_click",
		Description: "Click once using an exact ref from the latest browser_snapshot. Check the result before repeating an action.",
		Mutating:    true,
		Parameters: objectSchema(map[string]any{
			"ref": map[string]any{"type": "string"},
		}, "ref"),
		Call: func(ctx context.Context, actor Actor, args json.RawMessage) (string, error) {
			var in struct {
				Ref string `json:"ref"`
			}
			if err := json.Unmarshal(args, &in); err != nil || in.Ref == "" {
				return "", fmt.Errorf("ref is required")
			}
			sess := ctx.Value(browserSessionKey{}).(*browser.Session)
			if err := sess.Engine.Click(ctx, in.Ref); err != nil {
				return "", err
			}
			return fmt.Sprintf(`{"ok":true,"url":%q}`, browser.PublicURL(sess.Engine.URL())), nil
		},
	})
	register(Tool{
		Name:        "browser_type",
		Description: "Never type passwords, verification codes or other credentials. Fill a non-sensitive editable field by exact snapshot ref. Set submit=true to press Enter once after filling.",
		Mutating:    true,
		Parameters: objectSchema(map[string]any{
			"ref":    map[string]any{"type": "string"},
			"text":   map[string]any{"type": "string"},
			"submit": map[string]any{"type": "boolean"},
		}, "ref", "text"),
		Call: func(ctx context.Context, actor Actor, args json.RawMessage) (string, error) {
			var in struct {
				Ref    string  `json:"ref"`
				Text   *string `json:"text"`
				Submit bool    `json:"submit"`
			}
			if err := json.Unmarshal(args, &in); err != nil || in.Ref == "" || in.Text == nil {
				return "", fmt.Errorf("ref and text are required")
			}
			sess := ctx.Value(browserSessionKey{}).(*browser.Session)
			if err := sess.Engine.Type(ctx, in.Ref, *in.Text, in.Submit); err != nil {
				return "", err
			}
			return fmt.Sprintf(`{"ok":true,"url":%q}`, browser.PublicURL(sess.Engine.URL())), nil
		},
	})
	register(Tool{
		Name: "browser_press", Mutating: true,
		Description: "Press a key (e.g. Enter, Tab).",
		Parameters: objectSchema(map[string]any{
			"key": map[string]any{"type": "string"},
		}, "key"),
		Call: func(ctx context.Context, actor Actor, args json.RawMessage) (string, error) {
			var in struct {
				Key string `json:"key"`
			}
			if err := json.Unmarshal(args, &in); err != nil || in.Key == "" {
				return "", fmt.Errorf("key is required")
			}
			sess := ctx.Value(browserSessionKey{}).(*browser.Session)
			if err := sess.Engine.Press(ctx, in.Key); err != nil {
				return "", err
			}
			return fmt.Sprintf(`{"ok":true,"url":%q}`, browser.PublicURL(sess.Engine.URL())), nil
		},
	})
	register(Tool{
		Name:        "browser_set_viewport",
		Description: "Set browser viewport size.",
		Parameters: objectSchema(map[string]any{
			"width":  map[string]any{"type": "integer"},
			"height": map[string]any{"type": "integer"},
		}, "width", "height"),
		Call: func(ctx context.Context, actor Actor, args json.RawMessage) (string, error) {
			var in struct {
				Width  int `json:"width"`
				Height int `json:"height"`
			}
			if err := json.Unmarshal(args, &in); err != nil || in.Width <= 0 || in.Height <= 0 {
				return "", fmt.Errorf("width and height are required")
			}
			sess := ctx.Value(browserSessionKey{}).(*browser.Session)
			if err := binder.Hub.SetViewport(ctx, sess, in.Width, in.Height); err != nil {
				return "", err
			}
			return `{"ok":true}`, nil
		},
	})

}

// BrowserInputForDisplay is the only argument representation sent to ACP,
// approval tickets and persisted tool history.
func BrowserInputForDisplay(name string, args json.RawMessage) json.RawMessage {
	if !strings.HasPrefix(name, "browser_") {
		return args
	}
	if name == "browser_test_preview" {
		var request struct {
			Width int
			Steps []browser.PreviewStep
		}
		if json.Unmarshal(args, &request) != nil {
			return json.RawMessage("{}")
		}
		if request.Width == 0 {
			request.Width = 1280
		}
		if browser.ValidatePreviewCheck(request.Width, request.Steps) != nil {
			return json.RawMessage("{}")
		}
		actions := make([]string, len(request.Steps))
		for i, step := range request.Steps {
			actions[i] = step.Action
		}
		out, _ := json.Marshal(map[string]any{"width": request.Width, "actions": actions})
		return out
	}
	var input struct {
		Ref        string `json:"ref,omitempty"`
		URL        string `json:"url,omitempty"`
		Key        string `json:"key,omitempty"`
		Submit     bool   `json:"submit,omitempty"`
		DownloadID string `json:"downloadId,omitempty"`
	}
	if json.Unmarshal(args, &input) != nil {
		return json.RawMessage("{}")
	}
	input.URL = browser.PublicURL(input.URL)
	if len(input.Key) == 1 || len(input.Key) > 24 {
		input.Key = "[hidden]"
	}
	out, _ := json.Marshal(input)
	return out
}
