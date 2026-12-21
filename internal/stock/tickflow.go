package stock

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/RoundpenAI/roundpen/internal/skillruntime"
)

var errFeed = errors.New("market feed unavailable")

func (s *Service) binding(ctx context.Context, user string) (skillruntime.Binding, error) {
	if s.key == nil {
		return skillruntime.Binding{}, nil
	}
	return s.key.Load(ctx, user)
}

// No provider URL or HTTP header comes from Hub metadata. Reject redirects.
func (s *Service) tick(ctx context.Context, key, path string, params url.Values, out any) error {
	host := "https://free-api.tickflow.org"
	if key != "" {
		host = "https://api.tickflow.org"
	}
	req, err := http.NewRequestWithContext(ctx, "GET", host+"/v1/"+path+"?"+params.Encode(), nil)
	if err != nil {
		return errFeed
	}
	if key != "" {
		req.Header.Set("x-api-key", key)
	}
	res, err := s.client.Do(req)
	if err != nil {
		return errFeed
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(out) != nil {
		return errFeed
	}
	return nil
}

func feedSymbol(v Security) string {
	suffix := strings.ToUpper(v.symbol[:2])
	return v.Code + "." + suffix
}

func codeOnly(q string) []Security {
	v := Security{Code: q, Name: q}
	switch {
	case hkRE.MatchString(q) && len(q) == 5:
		v.Market = "港股"
		v.symbol = "hk" + q
	case usRE.MatchString(q):
		v.Market = "美股"
		v.symbol = "us" + q
	case cnRE.MatchString(q):
		switch q[0] {
		case '6':
			v.Market = "沪市"
			v.symbol = "sh" + q
		case '0', '3':
			v.Market = "深市"
			v.symbol = "sz" + q
		case '4', '8', '9':
			v.Market = "北交所"
			v.symbol = "bj" + q
		default:
			return nil
		}
	default:
		return nil
	}
	return []Security{v}
}

func (s *Service) liveQuote(ctx context.Context, key string, v Security) (*Quote, error) {
	var response struct {
		Data []struct {
			Symbol    string
			Price     float64 `json:"last_price"`
			Prev      float64 `json:"prev_close"`
			Timestamp int64
		}
	}
	symbol := feedSymbol(v)
	if key == "" || s.tick(ctx, key, "quotes", url.Values{"symbols": {symbol}}, &response) != nil || len(response.Data) != 1 {
		return nil, errFeed
	}
	r := response.Data[0]
	local, _ := marketTime(v.symbol, time.UnixMilli(r.Timestamp))
	if r.Symbol != symbol || r.Price <= 0 || r.Timestamp <= 0 || local.After(time.Now().Add(time.Minute)) {
		return nil, errFeed
	}
	q := &Quote{Price: r.Price, Source: "TickFlow", Currency: currency(v), Time: local.Format(time.DateTime)}
	if r.Prev > 0 {
		pct := (r.Price/r.Prev - 1) * 100
		q.Day = &pct
	}
	return q, nil
}
func currency(v Security) string {
	if strings.HasPrefix(v.symbol, "us") {
		return "USD"
	}
	if strings.HasPrefix(v.symbol, "hk") {
		return "HKD"
	}
	return "CNY"
}
func (s *Service) days(ctx context.Context, key string, v Security) ([]Point, error) {
	var response struct {
		Data struct {
			Timestamp []int64
			Close     []float64
		}
	}
	if s.tick(ctx, key, "klines", url.Values{"symbol": {feedSymbol(v)}, "period": {"1d"}, "count": {"120"}, "adjust": {"none"}}, &response) != nil {
		return nil, errFeed
	}
	rows := response.Data
	if len(rows.Close) == 0 || len(rows.Timestamp) != len(rows.Close) {
		return nil, errFeed
	}
	var days []Point
	for i, price := range rows.Close {
		tm, _ := marketTime(v.symbol, time.UnixMilli(rows.Timestamp[i]))
		date := tm.Format(time.DateOnly)
		if price <= 0 || rows.Timestamp[i] <= 0 || tm.After(time.Now().Add(time.Minute)) || i > 0 && days[i-1].Date >= date {
			return nil, errFeed
		}
		days = append(days, Point{Date: date, Close: price})
	}
	return days, nil
}
func (s *Service) feedQuote(ctx context.Context, key string, v Security) *Quote {
	var q *Quote
	if key != "" {
		live, err := s.liveQuote(ctx, key, v)
		if err != nil {
			return nil
		}
		q = live
	}
	days, err := s.days(ctx, key, v)
	if err != nil {
		return q
	}
	last := days[len(days)-1]
	if q == nil {
		q = &Quote{Source: "TickFlow", Historical: true, Time: last.Date, Price: last.Close, Currency: currency(v)}
		if len(days) > 1 {
			pct := (last.Close/days[len(days)-2].Close - 1) * 100
			q.Day = &pct
		}
	} else {
		date := q.Time[:10]
		if last.Date > date {
			return q
		}
		if last.Date == date {
			days[len(days)-1].Close = q.Price
		} else {
			days = append(days, Point{Date: date, Close: q.Price})
		}
	}
	q.calculate(days)
	return q
}

func (s *Service) readQuote(ctx context.Context, b skillruntime.Binding, v Security) *Quote {
	if b.Key != "" || !s.personal {
		return s.feedQuote(ctx, b.Key, v)
	}
	return s.quote(ctx, v)
}
