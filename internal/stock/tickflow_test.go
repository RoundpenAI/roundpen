package stock

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

type fakeTransport func(*http.Request) (*http.Response, error)

func (f fakeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestTickFlow(t *testing.T) {
	s := New()
	v := codeOnly("00700")[0]
	now := time.Date(2025, 12, 10, 10, 10, 0, 0, cst)
	expected := "test-key"
	s.client.Transport = fakeTransport(func(r *http.Request) (*http.Response, error) {
		expectedHost := "api.tickflow.org"
		if expected == "" {
			expectedHost = "free-api.tickflow.org"
		}
		if r.URL.Host != expectedHost || r.Header.Get("x-api-key") != expected || strings.Contains(r.URL.String(), "test-key") {
			t.Error("incorrect credential transport")
		}
		var body string
		switch r.URL.Path {
		case "/v1/quotes":
			if r.URL.Query().Get("symbols") != "00700.HK" {
				t.Error("symbol")
			}
			body = fmt.Sprintf(`{"data":[{"symbol":"00700.HK","last_price":101,"prev_close":100,"timestamp":%d}]}`, now.UnixMilli())
		case "/v1/klines":
			if r.URL.Query().Get("symbol") != "00700.HK" || r.URL.Query().Get("adjust") != "none" {
				t.Error("days")
			}
			body = fmt.Sprintf(`{"data":{"timestamp":[%d,%d],"close":[95,100]}}`, now.Add(-48*time.Hour).UnixMilli(), now.Add(-24*time.Hour).UnixMilli())
		default:
			t.Fatal("unexpected path")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	q := s.feedQuote(t.Context(), expected, v)
	if q == nil || q.Price != 101 || q.Historical || q.Currency != "HKD" || len(q.History) != 3 || q.Time != "2025-12-10 10:10:00" {
		t.Fatal(q)
	}
	expected = ""
	q = s.feedQuote(t.Context(), expected, v)
	if q == nil || q.Price != 100 || !q.Historical || len(q.History) != 2 {
		t.Fatal(q)
	}
	s.client.Transport = fakeTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.tickflow.org" {
			t.Fatal("followed redirect")
		}
		return &http.Response{StatusCode: 302, Header: http.Header{"Location": {"https://example.invalid"}}, Body: http.NoBody}, nil
	})
	if s.feedQuote(t.Context(), "test-key", v) != nil {
		t.Fatal("invalid redirect")
	}
}

func TestFreeDaily(t *testing.T) {
	if os.Getenv("STOCK_LIVE_TEST") != "1" {
		t.Skip("live data")
	}
	s := New()
	for _, code := range []string{"AAPL", "600519", "00700"} {
		q := s.feedQuote(t.Context(), "", codeOnly(code)[0])
		if q == nil || !q.Historical || q.MA60 == nil {
			t.Errorf("no daily bars %s", code)
		}
	}
}
