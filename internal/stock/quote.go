package stock

import (
	"context"
	"encoding/json"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type Point struct {
	Date    string   `json:"date"`
	Close   float64  `json:"close"`
	Average *float64 `json:"average,omitempty"`
}
type Quote struct {
	Source     string   `json:"source,omitempty"`
	Historical bool     `json:"historical,omitempty"`
	Time       string   `json:"time"`
	Currency   string   `json:"currency"`
	Price      float64  `json:"price"`
	Day        *float64 `json:"day,omitempty"`
	History    []Point  `json:"history,omitempty"`
	Adjusted   bool     `json:"adjusted"`
	MA5        *float64 `json:"ma5,omitempty"`
	MA20       *float64 `json:"ma20,omitempty"`
	MA60       *float64 `json:"ma60,omitempty"`
	Return20   *float64 `json:"return20,omitempty"`
	RSI        *float64 `json:"rsi,omitempty"`
}

func number(raw string) float64 {
	n, err := strconv.ParseFloat(raw, 64)
	if err != nil || n <= 0 || math.IsInf(n, 0) || math.IsNaN(n) || n > 1e10 {
		return 0
	}
	return n
}
func average(h []Point, n int) *float64 {
	if len(h) < n {
		return nil
	}
	var sum float64
	for _, p := range h[len(h)-n:] {
		sum += p.Close
	}
	v := sum / float64(n)
	return &v
}

// Wilder's smoothed RSI with an initial 14-change simple mean.
func rsi(h []Point) *float64 {
	if len(h) < 15 {
		return nil
	}
	gain, loss := 0.0, 0.0
	for i := 1; i < len(h); i++ {
		d := h[i].Close - h[i-1].Close
		if i > 14 {
			gain *= 13.0 / 14
			loss *= 13.0 / 14
		}
		gain += max(0, d) / 14
		loss += max(0, -d) / 14
	}
	if gain+loss == 0 {
		return nil
	}
	v := 100 * gain / (gain + loss)
	return &v
}
func (q *Quote) calculate(h []Point) {
	q.MA5 = average(h, 5)
	q.MA20 = average(h, 20)
	q.MA60 = average(h, 60)
	q.RSI = rsi(h)
	if len(h) >= 21 {
		v := (h[len(h)-1].Close/h[len(h)-21].Close - 1) * 100
		q.Return20 = &v
	}
	for i := range h {
		h[i].Average = average(h[:i+1], 20)
	}
	q.History = h[max(0, len(h)-60):]
}
func (s *Service) quote(ctx context.Context, v Security) *Quote {
	raw, err := s.get(ctx, "https://web.ifzq.gtimg.cn/appstock/app/fqkline/get", url.Values{"param": {v.symbol + ",day,,,120,qfq"}})
	if err != nil {
		return nil
	}
	var data struct {
		Data map[string]struct {
			Qfqday, Day [][]json.RawMessage
			QT          map[string]json.RawMessage
		}
	}
	if json.Unmarshal(raw, &data) != nil {
		return nil
	}
	stock := data.Data[v.symbol]
	var tick []string
	if json.Unmarshal(stock.QT[v.symbol], &tick) != nil || len(tick) < 33 || tick[2] != v.symbol[2:] {
		return nil
	}
	q := &Quote{Price: number(tick[3]), Currency: "CNY"}
	if q.Price == 0 {
		return nil
	}
	if prev := number(tick[4]); prev > 0 {
		pct := (q.Price/prev - 1) * 100
		q.Day = &pct
	}
	if strings.HasPrefix(v.symbol, "us") {
		q.Currency = "USD"
	}
	if strings.HasPrefix(v.symbol, "hk") {
		q.Currency = "HKD"
		for _, str := range tick {
			if str == "CNY" || str == "USD" {
				q.Currency = str
			}
		}
	}
	for _, format := range []string{"20060102150405", "2006/01/02 15:04:05", "2006-01-02 15:04:05"} {
		if tm, e := time.Parse(format, tick[30]); e == nil {
			q.Time = tm.Format("2006-01-02 15:04:05")
			break
		}
	}
	if q.Time == "" {
		return nil
	}
	rows := stock.Day
	if len(stock.Qfqday) > 0 {
		q.Adjusted = true
		rows = stock.Qfqday
	}
	var history []Point
	for _, row := range rows {
		if len(row) < 3 {
			return q
		}
		var d string
		if json.Unmarshal(row[0], &d) != nil {
			return q
		}
		if _, err := time.Parse(time.DateOnly, d); err != nil || d > q.Time[:10] || len(history) > 0 && d <= history[len(history)-1].Date {
			return q
		}
		close := number(strings.Trim(string(row[2]), "\""))
		if close == 0 {
			return q
		}
		history = append(history, Point{Date: d, Close: close})
	}
	q.calculate(history)
	return q
}
