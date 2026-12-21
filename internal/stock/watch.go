package stock

import (
	"fmt"
	"math"
	"strings"
	"time"
	_ "time/tzdata"
)

// All comparisons are between observations, not ticks. Retain the last valid
// baseline across outages and persist per-condition deduplication across boots.
type Rules struct {
	Above       float64 `json:"above"`
	Below       float64 `json:"below"`
	Move        float64 `json:"move"`
	MA          string  `json:"ma"`
	Filings     bool    `json:"filings"`
	Daily       bool    `json:"daily"`
	Reason      string  `json:"reason"`
	Destination string  `json:"destination,omitempty"`
	Push        bool    `json:"push"`
}

func (r Rules) valid() bool {
	return (r.Above > 0 || r.Below > 0 || r.Move > 0 || r.MA != "" || r.Filings || r.Daily) &&
		r.Above >= 0 && r.Above <= 1e10 && r.Below >= 0 && r.Below <= 1e10 &&
		(r.Above == 0 || r.Above > r.Below) && r.Move >= 0 && r.Move <= 10000 &&
		(r.MA == "" || r.MA == "up" || r.MA == "down" || r.MA == "both") && len([]rune(r.Reason)) <= 120
}

type Config struct {
	Security
	Symbol   string `json:"symbol"`
	Revision string `json:"revision,omitempty"`
	Rules
}
type Notice struct {
	Time time.Time `json:"time"`
	Text string    `json:"text"`
}
type Snapshot struct {
	Last          *Quote            `json:"last,omitempty"`
	Checked       time.Time         `json:"checked"`
	Issue         string            `json:"issue,omitempty"`
	DeliveryIssue string            `json:"deliveryIssue,omitempty"`
	Period        string            `json:"period,omitempty"`
	FinanceCheck  string            `json:"financeCheck,omitempty"`
	Sent          map[string]string `json:"sent,omitempty"`
	Notices       []Notice          `json:"notices,omitempty"`
}
type Watch struct {
	Config
	Paused bool `json:"paused"`
	Snapshot
	user, version string
}

var ny, _ = time.LoadLocation("America/New_York")
var cst = time.FixedZone("UTC+8", 8*3600)

func marketTime(symbol string, now time.Time) (time.Time, int) {
	switch {
	case strings.HasPrefix(symbol, "us"):
		return now.In(ny), 16 * 60
	case strings.HasPrefix(symbol, "hk"):
		return now.In(cst), 16 * 60
	default:
		return now.In(cst), 15 * 60
	}
}
func (w *Watch) due(now time.Time) (quote, finance bool) {
	if w.Paused {
		return
	}
	t, closeMinute := marketTime(w.Symbol, now)
	if t.Weekday() == time.Saturday || t.Weekday() == time.Sunday {
		return
	}
	minute := t.Hour()*60 + t.Minute()
	if minute < 570 || minute > closeMinute+40 {
		return
	}
	date := t.Format(time.DateOnly)
	finance = w.Filings && minute >= closeMinute+10 && w.FinanceCheck != date
	if !strings.HasPrefix(w.Symbol, "us") {
		stop, resume := 690, 780
		if strings.HasPrefix(w.Symbol, "hk") {
			stop = 720
		}
		if minute > stop+15 && minute < resume {
			return
		}
	}
	intraday := w.Above > 0 || w.Below > 0 || w.Move > 0 || w.MA != ""
	quote = (intraday || w.Daily && minute >= closeMinute) && w.Sent["daily"] != date
	return
}

func compact(q *Quote) *Quote {
	if q == nil {
		return nil
	}
	cp := *q
	cp.History = nil
	if len(q.Time) < 10 || len(q.History) == 0 || q.History[len(q.History)-1].Date != q.Time[:10] {
		cp.MA20 = nil
	}
	return &cp
}

func (w *Watch) observe(now time.Time, wantQuote, wantFinance bool, q *Quote, f *Finance) bool {
	local, closeMinute := marketTime(w.Symbol, now)
	date := local.Format(time.DateOnly)
	var events, issues []string
	if w.Sent == nil {
		w.Sent = map[string]string{}
	}
	add := func(kind, text string) {
		if w.Sent[kind] != date {
			events = append(events, text)
			w.Sent[kind] = date
		}
	}
	if wantFinance {
		if f == nil {
			issues = append(issues, "财报查询失败")
		} else {
			if w.Period != "" && f.End > w.Period {
				msg := "财报更新至 " + f.End
				if f.RevenueYOY != nil {
					msg += fmt.Sprintf("，营收同比 %+.2f%%", *f.RevenueYOY)
				}
				if f.ProfitYOY != nil {
					msg += fmt.Sprintf("，归母净利同比 %+.2f%%", *f.ProfitYOY)
				}
				add("filings", msg+"（东方财富）")
			}
			if f.End > w.Period {
				w.Period = f.End
			}
			w.FinanceCheck = date
		}
	}
	if wantQuote {
		var stamp time.Time
		if q != nil {
			stamp, _ = time.ParseInLocation(time.DateTime, q.Time, local.Location())
		}
		prev := w.Last
		switch {
		case q == nil:
			issues = append(issues, "行情查询失败")
		case stamp.Format(time.DateOnly) != date || stamp.After(now.Add(time.Minute)) || now.Sub(stamp) > 40*time.Minute || stamp.Hour()*60+stamp.Minute() < 570:
			issues = append(issues, "暂无当日有效报价，可能休市或数据延迟")
		case prev != nil && (prev.Currency != q.Currency || q.Time < prev.Time):
			issues = append(issues, "报价币种变更或时间倒退")
		default:
			q = compact(q)
			if w.Move > 0 && q.Day == nil {
				issues = append(issues, "缺少涨跌幅")
			}
			if w.MA != "" && q.MA20 == nil {
				issues = append(issues, "缺少当日均线")
			}
			start := len(events)
			if prev != nil && len(prev.Time) >= 10 && q.Time > prev.Time {
				if w.Above > 0 && prev.Price < w.Above && q.Price >= w.Above {
					add("above", fmt.Sprintf("上穿 %g", w.Above))
				}
				if w.Below > 0 && prev.Price > w.Below && q.Price <= w.Below {
					add("below", fmt.Sprintf("下穿 %g", w.Below))
				}
				if w.Move > 0 && q.Day != nil && (prev.Day != nil || prev.Time[:10] != date) {
					old := 0.0
					if prev.Time[:10] == date {
						old = *prev.Day
					}
					if *q.Day+1e-9 >= w.Move && old+1e-9 < w.Move {
						add("rise", fmt.Sprintf("日涨幅达到 %g%%", w.Move))
					}
					if *q.Day-1e-9 <= -w.Move && old-1e-9 > -w.Move {
						add("fall", fmt.Sprintf("日跌幅达到 %g%%", w.Move))
					}
				}
				if w.MA != "" && q.MA20 != nil && prev.MA20 != nil && q.Adjusted == prev.Adjusted {
					if w.MA != "down" && prev.Price <= *prev.MA20 && q.Price > *q.MA20 {
						add("up", fmt.Sprintf("上穿 MA20（%.3f）", *q.MA20))
					}
					if w.MA != "up" && prev.Price >= *prev.MA20 && q.Price < *q.MA20 {
						add("down", fmt.Sprintf("下穿 MA20（%.3f）", *q.MA20))
					}
				}
			}
			if w.Daily && stamp.Hour()*60+stamp.Minute() >= closeMinute {
				msg := "收盘复盘"
				if q.MA20 != nil && *q.MA20 > 0 {
					msg += fmt.Sprintf("，偏离 MA20 %+.2f%%", math.Round((q.Price / *q.MA20 - 1)*10000)/100)
				}
				add("daily", msg)
			}
			if len(events) > start {
				source := q.Source
				if source == "" {
					source = "腾讯行情"
				}
				info := fmt.Sprintf("%s %s，当地时间，%g %s", source, q.Time, q.Price, q.Currency)
				if q.Day != nil {
					info += fmt.Sprintf("（%+.2f%%）", *q.Day)
				}
				events = append(events, info)
			}
			w.Last = q
		}
	}
	w.Checked = now.UTC()
	w.Issue = strings.Join(issues, "。")
	if len(events) == 0 {
		return false
	}
	w.Notices = append([]Notice{{Time: w.Checked, Text: strings.Join(events, " · ")}}, w.Notices...)
	w.Notices = w.Notices[:min(20, len(w.Notices))]
	return true
}
