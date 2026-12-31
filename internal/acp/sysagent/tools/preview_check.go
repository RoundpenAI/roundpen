package tools

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/RoundpenAI/roundpen/internal/browser"
)

// Deliberately separate from browser_click and browser_type. The target is
// the server-bound project, never a supplied URL, account or current page.
func registerPreviewCheck(reg *Registry, s SessionSurface) {
	if s.Browser == nil || s.API == nil || s.Agent == nil || !projectNumber.MatchString(s.ProjectKey) {
		return
	}
	reg.Register(Tool{
		Name:        "browser_test_preview",
		Description: "Test the current project's built site in real isolated Chrome with no network or sign-in. Use after GetProjectHosting. Read the built HTML for CSS selectors. Supply synthetic steps: fill (selector,value), click (selector), visible (selector), text (selector,value substring), value (selector,exact value), reload. Include assertions after actions. Temporary _data JSON survives reload within this call only. Check ok, completed, runtimeErrors and horizontalOverflow. Never pass credentials or personal data.",
		Parameters: objectSchema(map[string]any{
			"width": map[string]any{"type": "integer", "description": "320–1920 CSS pixels, default 1280. Also check 390 for mobile."},
			"steps": map[string]any{"type": "array", "maxItems": 16, "items": objectSchema(map[string]any{
				"action":   map[string]any{"type": "string", "enum": []string{"fill", "click", "text", "value", "visible", "reload"}},
				"selector": map[string]any{"type": "string", "description": "CSS selector within the preview, e.g. #save"},
				"value":    map[string]any{"type": "string", "description": "Synthetic input or expected value"},
			}, "action")},
		}, "steps"),
		Call: func(ctx context.Context, actor Actor, args json.RawMessage) (string, error) {
			var in struct {
				Width int
				Steps []browser.PreviewStep
			}
			if json.Unmarshal(args, &in) != nil {
				return "", errors.New("invalid preview check")
			}
			if in.Width == 0 {
				in.Width = 1280
			}
			if err := browser.ValidatePreviewCheck(in.Width, in.Steps); err != nil {
				return "", err
			}
			if actor.Username == "" || actor.APIKey == "" || s.Browser.Hub == nil || s.Browser.Slots == nil {
				return "", errors.New("an authenticated project and managed Chrome are required")
			}
			src := s.Browser.Slots.BrowserSourceFor(actor.Username)
			if src.EffectiveProvider() != "docker" && !(src.EffectiveProvider() == "host" && src.Endpoint == "") {
				return "", errors.New("project tests require local Chrome. Do not upload a private build elsewhere")
			}
			payload, err := s.API.doLimit(ctx, actor, http.MethodGet, "/v1/projects/"+s.ProjectKey+"/preview?check=1", nil, 48<<20)
			if err != nil {
				return "", err
			}
			var page struct{ Document string }
			if json.Unmarshal([]byte(payload), &page) != nil || page.Document == "" {
				return "", errors.New("no testable preview. Check GetProjectHosting")
			}
			id, err := s.Browser.resolveID(ctx, actor.Username)
			if err != nil {
				return "", errors.New("managed Chrome could not start")
			}
			s.Browser.Hub.SetSource(id, src)
			report, err := s.Browser.Hub.CheckProject(ctx, id, page.Document, in.Width, in.Steps)
			if err != nil {
				return "", err
			}
			raw, err := json.Marshal(report)
			if !report.OK {
				return string(raw), errors.New("preview check failed")
			}
			return string(raw), err
		},
	})
}
