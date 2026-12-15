package sysagent

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestChatStreamMapsTrialQuotaResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "free quota exceeded", http.StatusTooManyRequests)
	}))
	t.Cleanup(srv.Close)

	_, _, err := LLMConfig{
		BaseURL:    srv.URL,
		APIKey:     "k",
		Model:      "m",
		HTTPClient: srv.Client(),
	}.chat(context.Background(), []chatMessage{{Role: "user", Content: "hi"}}, nil)
	if !errors.Is(err, ErrFreeQuotaExceeded) {
		t.Fatalf("got %v, want ErrFreeQuotaExceeded", err)
	}
	if isTransientLLMError(err) || !strings.Contains(err.Error(), "终身共享 100 轮") || !strings.Contains(err.Error(), "系统管理 → 模型服务") {
		t.Fatalf("expected a permanent device limit with model settings guidance: %v", err)
	}
}

func TestChatStreamKeepsProviderRateLimitSeparate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"message":"rate limited"}}`, http.StatusTooManyRequests)
	}))
	t.Cleanup(srv.Close)
	_, _, err := LLMConfig{BaseURL: srv.URL, Model: "m", HTTPClient: srv.Client()}.
		chat(context.Background(), []chatMessage{{Role: "user", Content: "hi"}}, nil)
	if !isHTTPStatus(err, http.StatusTooManyRequests) || errors.Is(err, ErrFreeQuotaExceeded) || isTransientLLMError(err) {
		t.Fatalf("expected a provider rate limit without a trial warning or automatic retry: %v", err)
	}
}

func TestChatStreamMaps401InstallAuthToInstallAuthFailed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "install auth: public key mismatch", http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)

	_, _, err := LLMConfig{
		BaseURL:    srv.URL,
		APIKey:     "k",
		Model:      "m",
		HTTPClient: srv.Client(),
	}.chat(context.Background(), []chatMessage{{Role: "user", Content: "hi"}}, nil)
	if !errors.Is(err, ErrInstallAuthFailed) {
		t.Fatalf("got %v, want ErrInstallAuthFailed", err)
	}
	if !strings.Contains(err.Error(), "系统管理 → 模型服务") {
		t.Fatalf("message should point at 模型服务: %v", err)
	}
	if !strings.Contains(err.Error(), "安装身份校验失败") {
		t.Fatalf("message should explain install identity: %v", err)
	}
}

func TestChatStreamKeepsGeneric401(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"message":"invalid api key"}}`, http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)

	_, _, err := LLMConfig{
		BaseURL:    srv.URL,
		APIKey:     "k",
		Model:      "m",
		HTTPClient: srv.Client(),
	}.chat(context.Background(), []chatMessage{{Role: "user", Content: "hi"}}, nil)
	if errors.Is(err, ErrInstallAuthFailed) {
		t.Fatal("generic 401 must not map to ErrInstallAuthFailed")
	}
	var he *httpStatusError
	if !errors.As(err, &he) || he.code != http.StatusUnauthorized {
		t.Fatalf("got %v, want httpStatusError 401", err)
	}
}
