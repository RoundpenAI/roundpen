package tools

import (
	"errors"
	"fmt"
	"strings"
)

// InfraError is a broken environment, not a page-level failure. Callers should
// not retry the same browser_* tool.
type InfraError struct {
	Kind string
	Msg  string
}

func (e *InfraError) Error() string {
	if e == nil {
		return "infrastructure error"
	}
	return e.Msg
}

// WrapBrowserEnsure rewrites CDP attach failures into a stable, non-retryable error.
func WrapBrowserEnsure(err error) error {
	if err == nil {
		return nil
	}
	var infra *InfraError
	if errors.As(err, &infra) {
		return err
	}
	msg := err.Error()
	if !isCDPInfraMessage(msg) {
		return err
	}
	return &InfraError{
		Kind: "cdp_unavailable",
		Msg:  "Browser DevTools is not reachable. Check the Docker Browserless or remote CDP configuration before retrying.",
	}
}

func isCDPInfraMessage(msg string) bool {
	s := strings.ToLower(msg)
	switch {
	case strings.Contains(s, "browser is not configured"),
		strings.Contains(s, "cdp discovery"),
		strings.Contains(s, "cdp attach"),
		strings.Contains(s, "chrome not found"),
		strings.Contains(s, "browser hub not configured"),
		strings.Contains(s, "connection reset"),
		strings.Contains(s, "remote cdp"):
		return true
	default:
		return false
	}
}

// InfraKind extracts a stable class from a tool result string.
func InfraKind(result string) string {
	s := strings.ToLower(result)
	if strings.Contains(s, "cdp_unavailable") ||
		strings.Contains(s, "browser cdp is down") ||
		strings.Contains(s, "devtools is not reachable") ||
		(strings.Contains(s, "cdp") && (strings.Contains(s, "nothing listening") ||
			strings.Contains(s, "cdp attach") ||
			strings.Contains(s, "connection reset") ||
			strings.Contains(s, "chrome not found") ||
			strings.Contains(s, "remote cdp"))) {
		return "cdp_unavailable"
	}
	return ""
}

// FormatToolError is what the model sees after a failed Call.
func FormatToolError(err error) string {
	if err == nil {
		return ""
	}
	var infra *InfraError
	if errors.As(err, &infra) {
		return fmt.Sprintf("error: %s", infra.Error())
	}
	return "error: " + err.Error()
}
