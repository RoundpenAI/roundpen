package sysagent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// ErrLLMNotConfigured is returned when the system agent has no relay BaseURL
// (LLM gateway disabled or no provider bound to the sysagent slot).
var ErrLLMNotConfigured = errors.New("尚未配置模型。请在「系统管理 → 模型服务」启用 Roundpen 免费体验，或添加其他模型服务。")

// ErrFreeQuotaExceeded is the relay's lifetime device quota, not a transient rate limit.
var ErrFreeQuotaExceeded = errors.New("本设备的 Roundpen 免费体验已用尽。所有用户终身共享 100 轮，不按天重置。可在对话中选择「OpenCode 免费」，或请管理员在「系统管理 → 模型服务」更换默认服务。")

// ErrInstallAuthFailed is returned when the FREE cloud entry rejects this
// install's rp1 identity (HTTP 401 — bad/expired token, missing pubkey header,
// or cloud registration failure). Reinstall with a new key is accepted by the
// cloud (reinstallCount++); this error is for other auth failures.
var ErrInstallAuthFailed = errors.New("Roundpen 免费体验的安装身份校验失败。请确认 install-identity 完整，或在「系统管理 → 模型服务」更换默认服务。")

// LLMConfig configures OpenAI-compatible chat via llmgw loopback.
type LLMConfig struct {
	BaseURL      string // e.g. http://127.0.0.1:19001/llmgw/openai
	APIKey       string
	Model        string
	DefaultModel func() string
	HTTPClient   *http.Client
	// UserID is sent as X-Roundpen-User on relayed FREE completions for per-user accounting.
	UserID string
	// QuotaUnitID is sent as X-Roundpen-Quota-Unit so tool-loop completions in one
	// user turn share a single turn from the device's lifetime allowance.
	QuotaUnitID string
	// OnUsage is called once per completion when the upstream reports token usage.
	OnUsage func(TokenUsage)
}

// TokenUsage is one chat completion's reported token counts.
type TokenUsage struct {
	Prompt     int
	Completion int
	Total      int
}

type chatMessage struct {
	referenceOnly bool   // Exclude project reference text from authorization decisions.
	Role          string `json:"role"`
	Content       string `json:"content,omitempty"`
	// ContentParts, when set, is marshaled as the OpenAI multimodal content array
	// (text + image_url) and Content is ignored for the wire format.
	ContentParts []contentPart `json:"-"`
	ToolCalls    []toolCall    `json:"tool_calls,omitempty"`
	ToolCallID   string        `json:"tool_call_id,omitempty"`
	Name         string        `json:"name,omitempty"`
}

type contentPart struct {
	Type     string        `json:"type"`
	Text     string        `json:"text,omitempty"`
	ImageURL *imageURLPart `json:"image_url,omitempty"`
}

type imageURLPart struct {
	URL string `json:"url"`
}

func (m chatMessage) MarshalJSON() ([]byte, error) {
	type wire struct {
		Role       string     `json:"role"`
		Content    any        `json:"content,omitempty"`
		ToolCalls  []toolCall `json:"tool_calls,omitempty"`
		ToolCallID string     `json:"tool_call_id,omitempty"`
		Name       string     `json:"name,omitempty"`
	}
	w := wire{
		Role:       m.Role,
		ToolCalls:  m.ToolCalls,
		ToolCallID: m.ToolCallID,
		Name:       m.Name,
	}
	if len(m.ContentParts) > 0 {
		w.Content = m.ContentParts
	} else if m.Content != "" {
		w.Content = m.Content
	}
	return json.Marshal(w)
}

type toolCall struct {
	ID       string     `json:"id"`
	Type     string     `json:"type"`
	Function toolCallFn `json:"function"`
}

type toolCallFn struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type chatRequest struct {
	Model    string           `json:"model"`
	Messages []chatMessage    `json:"messages"`
	Tools    []map[string]any `json:"tools,omitempty"`
	Stream   bool             `json:"stream,omitempty"`
}

func (c LLMConfig) model() string {
	m := strings.TrimSpace(c.Model)
	if m == "" && c.DefaultModel != nil {
		m = strings.TrimSpace(c.DefaultModel())
	}
	if m == "" {
		m = "default"
	}
	return m
}

func (c LLMConfig) chat(ctx context.Context, messages []chatMessage, tools []map[string]any) (chatMessage, string, error) {
	return c.chatStream(ctx, messages, tools, nil, nil)
}

// Run executes a tool-less chat completion and returns the assistant text.
// It satisfies tools.ModelRunner for WebFetch page extraction.
func (c LLMConfig) Run(ctx context.Context, system, user string) (string, error) {
	msgs := make([]chatMessage, 0, 2)
	if strings.TrimSpace(system) != "" {
		msgs = append(msgs, chatMessage{Role: "system", Content: system})
	}
	msgs = append(msgs, chatMessage{Role: "user", Content: user})
	msg, _, err := c.chat(ctx, msgs, nil)
	if err != nil {
		return "", err
	}
	return msg.Content, nil
}

// chatStream calls OpenAI-compatible chat completions with stream=true.
// onContent receives each text delta (may be nil to accumulate silently).
// onReasoning receives reasoning deltas (reasoning_content / reasoning) if the
// upstream model streams them; it is never treated as assistant content.
func (c LLMConfig) chatStream(ctx context.Context, messages []chatMessage, tools []map[string]any, onContent, onReasoning func(string) error) (chatMessage, string, error) {
	base := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	if base == "" {
		return chatMessage{}, "", ErrLLMNotConfigured
	}
	body, err := json.Marshal(chatRequest{
		Model:    c.model(),
		Messages: messages,
		Tools:    tools,
		Stream:   true,
	})
	if err != nil {
		return chatMessage{}, "", err
	}
	// Upstream OpenAI base may or may not already include "/v1" (settings differ).
	paths := []string{"/v1/chat/completions", "/chat/completions"}
	var lastErr error
	for _, path := range paths {
		msg, finish, err := c.chatStreamOnce(ctx, base+path, body, onContent, onReasoning)
		if err == nil {
			return msg, finish, nil
		}
		lastErr = err
		if isInstallAuthFailure(err) {
			return chatMessage{}, "", ErrInstallAuthFailed
		}
		if !isHTTPStatus(err, 404) {
			return chatMessage{}, "", err
		}
	}
	return chatMessage{}, "", lastErr
}

type httpStatusError struct {
	code int
	body string
}

func (e *httpStatusError) Error() string {
	return fmt.Sprintf("llm HTTP %d: %s", e.code, e.body)
}

func isHTTPStatus(err error, code int) bool {
	var he *httpStatusError
	return errors.As(err, &he) && he.code == code
}

// isInstallAuthFailure detects FREE cloud TOFU rejection (rp1 / install pub).
func isInstallAuthFailure(err error) bool {
	var he *httpStatusError
	if !errors.As(err, &he) || he.code != http.StatusUnauthorized {
		return false
	}
	body := strings.ToLower(he.body)
	return strings.Contains(body, "install auth") ||
		strings.Contains(body, "public key mismatch") ||
		strings.Contains(body, "install_id is already bound")
}

func (c LLMConfig) chatStreamOnce(ctx context.Context, url string, body []byte, onContent, onReasoning func(string) error) (chatMessage, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return chatMessage{}, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	if u := strings.TrimSpace(c.UserID); u != "" {
		req.Header.Set("X-Roundpen-User", u)
	}
	if q := strings.TrimSpace(c.QuotaUnitID); q != "" {
		req.Header.Set("X-Roundpen-Quota-Unit", q)
	}
	resp, err := c.streamClient().Do(req)
	if err != nil {
		return chatMessage{}, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if resp.StatusCode == http.StatusTooManyRequests {
			// The Roundpen relay returns this exact text when its counter is full.
			// Other 429s can come from any upstream, including a paid provider.
			if strings.TrimSpace(string(raw)) == "free quota exceeded" {
				return chatMessage{}, "", ErrFreeQuotaExceeded
			}
			return chatMessage{}, "", &httpStatusError{code: resp.StatusCode, body: "模型服务已限流，请稍后重试或检查该服务的额度。"}
		}
		return chatMessage{}, "", &httpStatusError{code: resp.StatusCode, body: strings.TrimSpace(string(raw))}
	}
	br := bufio.NewReader(resp.Body)
	peek, _ := br.Peek(32)
	trimmed := bytes.TrimSpace(peek)
	// Some gateways ignore stream=true and return a full JSON object.
	if len(trimmed) > 0 && trimmed[0] == '{' && !bytes.Contains(peek, []byte("data:")) {
		return readChatJSON(br, onContent, onReasoning, c.OnUsage)
	}
	return readChatSSE(ctx, br, onContent, onReasoning, c.OnUsage)
}

func readChatJSON(r io.Reader, onContent, onReasoning func(string) error, onUsage func(TokenUsage)) (chatMessage, string, error) {
	raw, err := io.ReadAll(io.LimitReader(r, 4<<20))
	if err != nil {
		return chatMessage{}, "", err
	}
	var out struct {
		Choices []struct {
			Message struct {
				chatMessage
				ReasoningContent any `json:"reasoning_content"`
				Reasoning        any `json:"reasoning"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage *struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
			TotalTokens      int `json:"total_tokens"`
		} `json:"usage,omitempty"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error,omitempty"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return chatMessage{}, "", fmt.Errorf("decode llm response: %w", err)
	}
	if out.Error != nil && out.Error.Message != "" {
		return chatMessage{}, "", fmt.Errorf("llm error: %s", out.Error.Message)
	}
	if len(out.Choices) == 0 {
		return chatMessage{}, "", fmt.Errorf("llm returned no choices")
	}
	msg := out.Choices[0].Message.chatMessage
	if text := extractReasoning(out.Choices[0].Message.ReasoningContent, out.Choices[0].Message.Reasoning); text != "" && onReasoning != nil {
		if err := onReasoning(text); err != nil {
			return chatMessage{}, "", err
		}
	}
	if msg.Content != "" && onContent != nil {
		if err := onContent(msg.Content); err != nil {
			return chatMessage{}, "", err
		}
	}
	emitUsage(onUsage, out.Usage)
	return msg, out.Choices[0].FinishReason, nil
}

func emitUsage(onUsage func(TokenUsage), u *struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}) {
	if onUsage == nil || u == nil {
		return
	}
	total := u.TotalTokens
	if total == 0 {
		total = u.PromptTokens + u.CompletionTokens
	}
	if total > 0 {
		onUsage(TokenUsage{Prompt: u.PromptTokens, Completion: u.CompletionTokens, Total: total})
	}
}

func (c LLMConfig) streamClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	// Rely on request context for cancel; avoid cutting long streams short.
	return &http.Client{Timeout: 0}
}

type streamDelta struct {
	Choices []struct {
		Delta struct {
			Role             string `json:"role"`
			Content          string `json:"content"`
			ReasoningContent any    `json:"reasoning_content"`
			Reasoning        any    `json:"reasoning"`
			ToolCalls        []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		TotalTokens      int `json:"total_tokens"`
	} `json:"usage,omitempty"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

// extractReasoning normalizes provider-specific reasoning deltas into text.
// Supports deepseek/dashscope-style `reasoning_content` strings and the
// OpenAI `reasoning` array (string entries or {".": text} blobs).
func extractReasoning(reasoningContent, reasoning any) string {
	var b strings.Builder
	for _, v := range []any{reasoningContent, reasoning} {
		switch t := v.(type) {
		case string:
			b.WriteString(t)
		case []any:
			for _, item := range t {
				switch e := item.(type) {
				case string:
					b.WriteString(e)
				case map[string]any:
					if s, ok := e["."].(string); ok {
						b.WriteString(s)
					}
				}
			}
		}
	}
	return b.String()
}

func readChatSSE(ctx context.Context, r io.Reader, onContent, onReasoning func(string) error, onUsage func(TokenUsage)) (chatMessage, string, error) {
	br := newLineReader(r)
	var content strings.Builder
	toolAcc := map[int]*toolCall{}
	var finish string
	role := "assistant"
	var lastUsage *struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		TotalTokens      int `json:"total_tokens"`
	}

	for {
		if err := ctx.Err(); err != nil {
			return chatMessage{}, "", err
		}
		line, err := br.ReadLine()
		if err == io.EOF {
			break
		}
		if err != nil {
			return chatMessage{}, "", err
		}
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "[DONE]" {
			break
		}
		var chunk streamDelta
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			continue
		}
		if chunk.Error != nil && chunk.Error.Message != "" {
			return chatMessage{}, "", fmt.Errorf("llm error: %s", chunk.Error.Message)
		}
		if chunk.Usage != nil {
			lastUsage = chunk.Usage
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		ch := chunk.Choices[0]
		if ch.FinishReason != nil && *ch.FinishReason != "" {
			finish = *ch.FinishReason
		}
		d := ch.Delta
		if d.Role != "" {
			role = d.Role
		}
		if d.Content != "" {
			content.WriteString(d.Content)
			if onContent != nil {
				if err := onContent(d.Content); err != nil {
					return chatMessage{}, "", err
				}
			}
		}
		if text := extractReasoning(d.ReasoningContent, d.Reasoning); text != "" {
			if onReasoning != nil {
				if err := onReasoning(text); err != nil {
					return chatMessage{}, "", err
				}
			}
		}
		for _, tc := range d.ToolCalls {
			acc, ok := toolAcc[tc.Index]
			if !ok {
				acc = &toolCall{Type: "function"}
				toolAcc[tc.Index] = acc
			}
			if tc.ID != "" {
				acc.ID = tc.ID
			}
			if tc.Type != "" {
				acc.Type = tc.Type
			}
			if tc.Function.Name != "" {
				acc.Function.Name = tc.Function.Name
			}
			if tc.Function.Arguments != "" {
				acc.Function.Arguments += tc.Function.Arguments
			}
		}
	}

	msg := chatMessage{Role: role, Content: content.String()}
	if len(toolAcc) > 0 {
		// Preserve index order.
		maxIdx := -1
		for i := range toolAcc {
			if i > maxIdx {
				maxIdx = i
			}
		}
		for i := 0; i <= maxIdx; i++ {
			if tc, ok := toolAcc[i]; ok {
				msg.ToolCalls = append(msg.ToolCalls, *tc)
			}
		}
		if finish == "" {
			finish = "tool_calls"
		}
	}
	if finish == "" {
		finish = "stop"
	}
	emitUsage(onUsage, lastUsage)
	return msg, finish, nil
}

// lineReader reads SSE lines without pulling the whole body into memory.
type lineReader struct {
	r   io.Reader
	buf []byte
	eof bool
}

func newLineReader(r io.Reader) *lineReader {
	return &lineReader{r: r, buf: make([]byte, 0, 4096)}
}

func (l *lineReader) ReadLine() (string, error) {
	for {
		if i := bytes.IndexByte(l.buf, '\n'); i >= 0 {
			line := string(l.buf[:i])
			l.buf = l.buf[i+1:]
			if strings.HasSuffix(line, "\r") {
				line = line[:len(line)-1]
			}
			return line, nil
		}
		if l.eof {
			// Trailing chunk without a final newline.
			if len(l.buf) == 0 {
				return "", io.EOF
			}
			line := string(l.buf)
			l.buf = nil
			return line, nil
		}
		tmp := make([]byte, 4096)
		n, err := l.r.Read(tmp)
		if n > 0 {
			l.buf = append(l.buf, tmp[:n]...)
		}
		if err != nil {
			if err != io.EOF {
				return "", err
			}
			// A read may return the final bytes together with EOF; keep
			// splitting the buffered lines instead of gluing them into one.
			l.eof = true
		}
	}
}
