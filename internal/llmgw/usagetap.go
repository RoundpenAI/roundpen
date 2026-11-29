package llmgw

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
)

// TokenCounts is OpenAI-compatible usage from one completion.
type TokenCounts struct {
	Prompt     int `json:"prompt_tokens"`
	Completion int `json:"completion_tokens"`
	Total      int `json:"total_tokens"`
}

// usageTap parses token usage from a relayed OpenAI-compatible body (SSE or JSON).
type usageTap struct {
	buf   []byte
	usage TokenCounts
}

func newUsageTap() *usageTap {
	return &usageTap{buf: make([]byte, 0, 4096)}
}

func (t *usageTap) Write(p []byte) (int, error) {
	n := len(p)
	t.buf = append(t.buf, p...)
	for {
		i := bytes.IndexByte(t.buf, '\n')
		if i < 0 {
			break
		}
		line := t.buf[:i]
		t.buf = t.buf[i+1:]
		if len(line) > 0 && line[len(line)-1] == '\r' {
			line = line[:len(line)-1]
		}
		t.feedLine(line)
	}
	return n, nil
}

func (t *usageTap) feedLine(line []byte) {
	trim := bytes.TrimSpace(line)
	if len(trim) == 0 {
		return
	}
	if !bytes.HasPrefix(trim, []byte("data:")) {
		if len(trim) > 0 && trim[0] == '{' {
			t.ingestJSON(trim)
		}
		return
	}
	payload := bytes.TrimSpace(trim[len("data:"):])
	if bytes.Equal(payload, []byte("[DONE]")) {
		return
	}
	t.ingestJSON(payload)
}

func (t *usageTap) ingestJSON(payload []byte) {
	var raw struct {
		Usage *struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
			TotalTokens      int `json:"total_tokens"`
		} `json:"usage,omitempty"`
	}
	if err := json.Unmarshal(payload, &raw); err != nil {
		return
	}
	if raw.Usage == nil {
		return
	}
	total := raw.Usage.TotalTokens
	if total == 0 {
		total = raw.Usage.PromptTokens + raw.Usage.CompletionTokens
	}
	if total > 0 {
		t.usage = TokenCounts{
			Prompt:     raw.Usage.PromptTokens,
			Completion: raw.Usage.CompletionTokens,
			Total:      total,
		}
	}
}

// Finish drains a trailing line without a newline (non-SSE JSON bodies).
func (t *usageTap) Finish() {
	if len(t.buf) > 0 {
		t.feedLine(t.buf)
		t.buf = nil
	}
	t.usage = normalizeUsage(t.usage)
}

func (t *usageTap) Usage() TokenCounts { return t.usage }

func normalizeUsage(u TokenCounts) TokenCounts {
	if u.Total == 0 && (u.Prompt > 0 || u.Completion > 0) {
		u.Total = u.Prompt + u.Completion
	}
	return u
}

// relayUserID attributes FREE usage to a Roundpen user when possible.
func relayUserID(r *http.Request, vk VirtualKey) string {
	if u := strings.TrimSpace(r.Header.Get("X-Roundpen-User")); u != "" {
		return u
	}
	const prefix = "agent-"
	if strings.HasPrefix(vk.Name, prefix) {
		return strings.TrimPrefix(vk.Name, prefix)
	}
	return ""
}