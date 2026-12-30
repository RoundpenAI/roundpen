package tools

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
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
	Hub       *browser.Hub
	Slots     BrowserSlot
	SessionID string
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

func (b *BrowserBinder) ensure(ctx context.Context, actor Actor, control bool) (*browser.Session, error) {
	if b == nil || b.Hub == nil {
		return nil, WrapBrowserEnsure(fmt.Errorf("browser hub not configured"))
	}
	id, err := b.resolveID(ctx, actor.Username)
	if err != nil {
		return nil, WrapBrowserEnsure(err)
	}
	if control && b.Hub.Takeover(id) {
		return nil, errBrowserTakeover
	}
	if b.Slots != nil && strings.TrimSpace(actor.Username) != "" {
		src := b.Slots.BrowserSourceFor(actor.Username)
		profile, err := browser.EnsureProfile(b.Hub.ProfileRoot(), actor.Username)
		if err != nil {
			b.Hub.SetSource(id, src)
		} else {
			b.Hub.Bind(id, src, profile)
		}
	}
	sess, err := b.Hub.Ensure(ctx, id)
	if err != nil {
		return nil, WrapBrowserEnsure(err)
	}
	if control && b.Hub.Takeover(id) {
		return nil, errBrowserTakeover
	}
	return sess, nil
}

var errBrowserTakeover = errors.New("browser under human takeover. Wait for the user to select Resume agent in the browser panel before continuing")

// RegisterBrowser adds browser_* tools (aligned with Browser MCP).
// Mutating tools: navigate, click, type, evaluate.
func RegisterBrowser(r *Registry, binder *BrowserBinder) {
	if r == nil || binder == nil {
		return
	}
	r.Register(Tool{
		Name:        "browser_start",
		Description: "Start or resume the System Agent browser environment (Chrome container). Call this first if other browser tools report the environment is stopped.",
		Mutating:    true,
		Parameters:  objectSchema(map[string]any{}),
		Call: func(ctx context.Context, actor Actor, _ json.RawMessage) (string, error) {
			sess, err := binder.ensure(ctx, actor, false)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf(`{"ok":true,"url":%q,"hubId":%q}`, sess.Engine.URL(), sess.SandboxID), nil
		},
	})
	r.Register(Tool{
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
			sess, err := binder.ensure(ctx, actor, true)
			if err != nil {
				return "", err
			}
			if err := sess.Engine.Navigate(ctx, in.URL); err != nil {
				return "", err
			}
			return fmt.Sprintf(`{"ok":true,"url":%q}`, sess.Engine.URL()), nil
		},
	})
	r.Register(Tool{
		Name:        "browser_snapshot",
		Description: "Read current controls and their exact refs. Refresh after a page change, before retrying a stale ref, or to verify the outcome of a click or submit. If about:blank after reconnect, navigate to the intended page first.",
		Parameters:  objectSchema(map[string]any{}),
		Call: func(ctx context.Context, actor Actor, _ json.RawMessage) (string, error) {
			sess, err := binder.ensure(ctx, actor, false)
			if err != nil {
				return "", err
			}
			snap, err := sess.Engine.Snapshot(ctx)
			if err != nil {
				return "", err
			}
			raw, err := json.Marshal(snap)
			return string(raw), err
		},
	})
	r.Register(Tool{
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
			sess, err := binder.ensure(ctx, actor, true)
			if err != nil {
				return "", err
			}
			if err := sess.Engine.Hover(ctx, in.Ref); err != nil {
				return "", err
			}
			return `{"ok":true}`, nil
		},
	})
	r.Register(Tool{
		Name:        "browser_explore",
		Description: "Structural walk of a URL: hover to reveal hidden controls, click interactive elements, report dead clicks and page errors. Prefer this before ad-hoc clicking when exploring or verifying a product.",
		Mutating:    true,
		Parameters: objectSchema(map[string]any{
			"url":       map[string]any{"type": "string"},
			"maxClicks": map[string]any{"type": "integer"},
			"maxHovers": map[string]any{"type": "integer"},
			"maxPages":  map[string]any{"type": "integer"},
		}, "url"),
		Call: func(ctx context.Context, actor Actor, args json.RawMessage) (string, error) {
			var in struct {
				URL       string `json:"url"`
				MaxClicks int    `json:"maxClicks"`
				MaxHovers int    `json:"maxHovers"`
				MaxPages  int    `json:"maxPages"`
			}
			if err := json.Unmarshal(args, &in); err != nil || strings.TrimSpace(in.URL) == "" {
				return "", fmt.Errorf("url is required")
			}
			sess, err := binder.ensure(ctx, actor, true)
			if err != nil {
				return "", err
			}
			rep, err := browser.Explore(ctx, sess.Engine, browser.ExploreOpts{
				StartURL:  in.URL,
				MaxClicks: in.MaxClicks,
				MaxHovers: in.MaxHovers,
				MaxPages:  in.MaxPages,
				CheckControl: func() error {
					if binder.Hub.Takeover(sess.ID) {
						return errBrowserTakeover
					}
					return nil
				},
			})
			if err != nil {
				return "", err
			}
			raw, err := json.Marshal(rep)
			return string(raw), err
		},
	})
	r.Register(Tool{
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
			sess, err := binder.ensure(ctx, actor, true)
			if err != nil {
				return "", err
			}
			if err := sess.Engine.Click(ctx, in.Ref); err != nil {
				return "", err
			}
			return fmt.Sprintf(`{"ok":true,"url":%q}`, sess.Engine.URL()), nil
		},
	})
	r.Register(Tool{
		Name:        "browser_type",
		Description: "Fill an editable field by exact snapshot ref. Set submit=true to press Enter once after filling.",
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
			sess, err := binder.ensure(ctx, actor, true)
			if err != nil {
				return "", err
			}
			if err := sess.Engine.Type(ctx, in.Ref, *in.Text, in.Submit); err != nil {
				return "", err
			}
			return fmt.Sprintf(`{"ok":true,"url":%q}`, sess.Engine.URL()), nil
		},
	})
	r.Register(Tool{
		Name:        "browser_press",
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
			sess, err := binder.ensure(ctx, actor, true)
			if err != nil {
				return "", err
			}
			if err := sess.Engine.Press(ctx, in.Key); err != nil {
				return "", err
			}
			return fmt.Sprintf(`{"ok":true,"url":%q}`, sess.Engine.URL()), nil
		},
	})
	r.Register(Tool{
		Name:        "browser_screenshot",
		Description: "Take a PNG screenshot; returns base64 data.",
		Parameters:  objectSchema(map[string]any{}),
		Call: func(ctx context.Context, actor Actor, _ json.RawMessage) (string, error) {
			sess, err := binder.ensure(ctx, actor, false)
			if err != nil {
				return "", err
			}
			png, err := sess.Engine.Screenshot(ctx)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf(`{"mime":"image/png","base64":%q}`, base64.StdEncoding.EncodeToString(png)), nil
		},
	})
	r.Register(Tool{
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
			sess, err := binder.ensure(ctx, actor, true)
			if err != nil {
				return "", err
			}
			if err := binder.Hub.SetViewport(ctx, sess, in.Width, in.Height); err != nil {
				return "", err
			}
			return `{"ok":true}`, nil
		},
	})
	r.Register(Tool{
		Name:        "browser_evaluate",
		Description: "Evaluate a JavaScript expression in the page.",
		Mutating:    true,
		Parameters: objectSchema(map[string]any{
			"expression": map[string]any{"type": "string"},
		}, "expression"),
		Call: func(ctx context.Context, actor Actor, args json.RawMessage) (string, error) {
			var in struct {
				Expression string `json:"expression"`
			}
			if err := json.Unmarshal(args, &in); err != nil || strings.TrimSpace(in.Expression) == "" {
				return "", fmt.Errorf("expression is required")
			}
			sess, err := binder.ensure(ctx, actor, true)
			if err != nil {
				return "", err
			}
			raw, err := sess.Engine.Evaluate(ctx, in.Expression)
			if err != nil {
				return "", err
			}
			return string(raw), nil
		},
	})
}
