package stock

import (
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestSeries(t *testing.T) {
	var history []Point
	for i := 1; i <= 80; i++ {
		history = append(history, Point{Close: float64(i)})
	}
	var q Quote
	q.calculate(history)
	if *q.MA5 != 78 || *q.MA20 != 70.5 || *q.MA60 != 50.5 || math.Abs(*q.RSI-100) > 1e-7 || math.Abs(*q.Return20-100.0/3) > 1e-7 || len(q.History) != 60 {
		t.Fatal("incorrect indicators")
	}
	for i := range history {
		history[i].Close = 1
	}
	if rsi(history) != nil || average(history[:3], 5) != nil || rsi(history[:14]) != nil {
		t.Fatal("false indicator")
	}
	if normalize("hk0700") != "00700" || normalize("600519.SH") != "600519" || normalize(" aapl ") != "AAPL" {
		t.Fatal("normalizing")
	}
}
func TestUnauthenticated(t *testing.T) {
	w := httptest.NewRecorder()
	New().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"query":"AAPL"}`)))
	if w.Code != 401 {
		t.Fatal(w.Code)
	}
}
func TestThreeMarkets(t *testing.T) {
	if os.Getenv("STOCK_LIVE_TEST") != "1" {
		t.Skip("opt-in live data")
	}
	s := New()
	for _, key := range []string{"600519", "00700", "AAPL", "000001", "BABA", "NVDA"} {
		r, err := s.research(t.Context(), key)
		if err != nil || r.Report == nil {
			t.Errorf("%s %v", key, err)
			continue
		}
		x := r.Report
		t.Log(key, x.Name, "quote", x.Quote != nil, "finance", x.Finance != nil, "news", len(x.News))
		if x.Quote == nil || x.Quote.MA60 == nil || x.Finance == nil || len(x.News) == 0 {
			t.Errorf("partial %s", key)
		}
	}
}
