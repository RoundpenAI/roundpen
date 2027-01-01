package browser

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/RoundpenAI/roundpen/internal/preview"
	pw "github.com/mxschmitt/playwright-go"
)

// Only local, disposable test data is accepted. No URLs, expressions, arbitrary
// page reads, browser cookies or access to an active tab are part of this API.
type PreviewStep struct {
	Action   string `json:"action"`
	Selector string `json:"selector"`
	Value    string `json:"value"`
}

type PreviewReport struct {
	OK                  bool   `json:"ok"`
	Width               int    `json:"width"`
	Completed           int    `json:"completed"`
	Assertions          int    `json:"assertions"`
	Interactions        int    `json:"interactions"`
	VerifiedInteraction bool   `json:"verifiedInteraction"`
	RuntimeErrors       int32  `json:"runtimeErrors"`
	Overflow            bool   `json:"horizontalOverflow"`
	Problem             string `json:"problem,omitempty"`
}

func ValidatePreviewCheck(width int, steps []PreviewStep) error {
	if width < 320 || width > 1920 || len(steps) > 16 {
		return errors.New("use width 320-1920 and up to 16 steps")
	}
	for _, step := range steps {
		if len(step.Value) > 500 || len(step.Selector) > 160 || strings.Contains(step.Selector, ">>") {
			return errors.New("use short CSS selectors and synthetic test values")
		}
		if step.Action == "reload" {
			continue
		}
		if strings.TrimSpace(step.Selector) == "" {
			return errors.New("missing CSS selector")
		}
		switch step.Action {
		case "click", "fill", "visible", "value":
		case "text":
			if step.Value == "" {
				return errors.New("text requires an expected substring")
			}
		default:
			return errors.New("use fill, click, visible, text, value or reload")
		}
	}
	return nil
}

func (h *Hub) CheckProject(ctx context.Context, id, doc string, width int, steps []PreviewStep) (PreviewReport, error) {
	if err := ValidatePreviewCheck(width, steps); err != nil {
		return PreviewReport{}, err
	}
	s, err := h.Ensure(ctx, id)
	if err != nil {
		return PreviewReport{}, err
	}
	engine, ok := s.Engine.(*PlaywrightEngine)
	if !ok || s.Runtime.Kind != RuntimeDocker && s.Runtime.Kind != RuntimeHost {
		return PreviewReport{}, errors.New("project checks require managed local Chrome")
	}
	return engine.checkProject(ctx, doc, width, steps)
}

func (e *PlaywrightEngine) checkProject(ctx context.Context, doc string, width int, steps []PreviewStep) (PreviewReport, error) {
	result := PreviewReport{Width: width}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	bc, err := e.browser.NewContext(pw.BrowserNewContextOptions{
		Viewport: &pw.Size{Width: width, Height: 800}, Offline: pw.Bool(true),
		AcceptDownloads: pw.Bool(false),
	})
	if err != nil {
		return result, errors.New("cannot create isolated Chrome context")
	}
	stop := context.AfterFunc(ctx, func() { _ = bc.Close() })
	defer func() {
		if stop() {
			_ = bc.Close()
		}
	}()
	const target = "https://preview.roundpen.invalid/"
	err = bc.Route("**/*", func(route pw.Route) {
		if route.Request().URL() != target || !route.Request().IsNavigationRequest() {
			_ = route.Abort()
			return
		}
		_ = route.Fulfill(pw.RouteFulfillOptions{Status: pw.Int(200), ContentType: pw.String("text/html; charset=utf-8"), Body: doc, Headers: map[string]string{"Content-Security-Policy": preview.FramePolicy}})
	})
	if err != nil {
		return result, errors.New("cannot isolate preview requests")
	}
	page, err := bc.NewPage()
	if err != nil {
		return result, errors.New("cannot open test page")
	}
	page.SetDefaultTimeout(3000)
	var runtimeErrors atomic.Int32
	page.OnPageError(func(_ error) { runtimeErrors.Add(1) })
	page.OnConsole(func(m pw.ConsoleMessage) {
		if m.Type() == "error" {
			runtimeErrors.Add(1)
		}
	})
	load := func() (pw.Frame, error) {
		if _, err := page.Goto(target, pw.PageGotoOptions{Timeout: pw.Float(10000)}); err != nil {
			return nil, err
		}
		frame := page.MainFrame().ChildFrames()
		if len(frame) != 1 {
			return nil, errors.New("missing isolated frame")
		}
		if err := frame[0].Locator("body").WaitFor(); err != nil {
			return nil, err
		}
		return frame[0], nil
	}
	frame, err := load()
	if err != nil {
		return result, errors.New("Chrome could not render preview body")
	}
	for i, step := range steps {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		loc := frame.Locator("css=" + step.Selector)
		switch step.Action {
		case "reload":
			frame, err = load()
		case "click":
			err = loc.Click()
		case "fill":
			err = loc.Fill(step.Value)
		case "visible":
			err = loc.WaitFor()
		case "value", "text":
			err = loc.WaitFor()
			if err == nil {
				err = loc.WaitForFunction("(el, test) => test.action === 'text' ? el.innerText.includes(test.value) : el.value === test.value", map[string]any{"action": step.Action, "value": step.Value})
			}
		}
		if err != nil {
			result.Problem = fmt.Sprintf("step %d (%s) failed: check selector, visibility and expected state", i+1, step.Action)
			break
		}
		result.Completed++
		switch step.Action {
		case "click", "fill":
			result.Interactions++
			result.VerifiedInteraction = false
		case "visible", "text", "value":
			result.Assertions++
			result.VerifiedInteraction = result.Interactions > 0
		}
	}
	if result.Problem == "" {
		overflow, err := frame.Evaluate("() => document.documentElement.scrollWidth > innerWidth + 1")
		if err != nil {
			return result, errors.New("page disappeared during layout check")
		}
		result.Overflow = overflow == true
	}
	result.RuntimeErrors = runtimeErrors.Load()
	result.OK = result.Problem == "" && !result.Overflow && result.RuntimeErrors == 0
	return result, nil
}
