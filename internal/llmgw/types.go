package llmgw

import "time"

// Upstream is one configured LLM provider as the relay sees it: projected
// from a setting item, held in memory, and keyed by the item id (which is the
// /llmgw/<id>/ path segment and the value logged in transactions).
type Upstream struct {
	Provider string `json:"provider"`
	// Protocol is the wire format: openai | anthropic.
	Protocol      string            `json:"protocol"`
	BaseURL       string            `json:"base_url"`
	APIKey        string            `json:"-"`
	AuthMode      string            `json:"auth_mode,omitempty"` // api_key (default) | install_identity
	ProxyURL      string            `json:"proxy_url,omitempty"` // optional egress proxy
	ModelMap      map[string]string `json:"model_map"`
	ModelPatterns []ModelPattern    `json:"model_patterns"`
	DefaultModel  string            `json:"default_model,omitempty"`
	Enabled       bool              `json:"enabled"`
	UpdatedAt     time.Time         `json:"updated_at"`
}

// ModelPattern maps downstream model names via glob or regex.
type ModelPattern struct {
	Pattern string `json:"pattern"`
	Regex   bool   `json:"regex"`
	Target  string `json:"target"`
}

// VirtualKey is a client-facing credential replaced with the upstream key on relay.
type VirtualKey struct {
	Key       string    `json:"key"`
	Name      string    `json:"name"`
	Enabled   bool      `json:"enabled"`
	CreatedAt time.Time `json:"created_at"`
}

// TransactionBodies holds truncated request/response payloads for a log row.
type TransactionBodies struct {
	Request                  string `json:"request"`
	Response                 string `json:"response"`
	UpstreamRequest          string `json:"upstream_request,omitempty"`
	RequestTruncated         bool   `json:"request_truncated"`
	ResponseTruncated        bool   `json:"response_truncated"`
	UpstreamRequestTruncated bool   `json:"upstream_request_truncated,omitempty"`
}

// Transaction is one relay attempt (success or failure).
type Transaction struct {
	ID            int64     `json:"id"`
	RequestID     string    `json:"request_id"`
	VirtualKey    string    `json:"virtual_key"`
	VirtualName   string    `json:"virtual_name"`
	Provider      string    `json:"provider"`
	Method        string    `json:"method"`
	Path          string    `json:"path"`
	UpstreamURL   string    `json:"upstream_url,omitempty"`
	StatusCode    int       `json:"status_code"`
	RequestBytes  int64     `json:"request_bytes"`
	ResponseBytes int64     `json:"response_bytes"`
	DurationMS    int64     `json:"duration_ms"`
	Error           string    `json:"error,omitempty"`
	UserID          string    `json:"user_id,omitempty"`
	PromptTokens    int       `json:"prompt_tokens,omitempty"`
	CompletionTokens int      `json:"completion_tokens,omitempty"`
	TotalTokens     int       `json:"total_tokens,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
}

// FreeUsage is cumulative built-in FREE token usage for one user.
type FreeUsage struct {
	UserID           string    `json:"user_id"`
	PromptTokens     int64     `json:"prompt_tokens"`
	CompletionTokens int64     `json:"completion_tokens"`
	TotalTokens      int64     `json:"total_tokens"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// ListOptions filters transaction queries.
type ListOptions struct {
	VirtualKey string
	Provider   string
	Limit      int
	Offset     int
}

// Stats aggregates relay traffic.
type Stats struct {
	TotalRequests      int64   `json:"total_requests"`
	TotalRequestBytes  int64   `json:"total_request_bytes"`
	TotalResponseBytes int64   `json:"total_response_bytes"`
	AvgDurationMS      float64 `json:"avg_duration_ms"`
	ErrorCount         int64   `json:"error_count"`
	TotalTokens        int64   `json:"total_tokens,omitempty"`
	PromptTokens       int64   `json:"prompt_tokens,omitempty"`
	CompletionTokens   int64   `json:"completion_tokens,omitempty"`
}
