package stock

import (
	"context"
	"encoding/json"
	"html"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

type Finance struct {
	End        string   `json:"end"`
	Period     string   `json:"period"`
	Currency   string   `json:"currency,omitempty"`
	Revenue    *float64 `json:"revenue,omitempty"`
	Profit     *float64 `json:"profit,omitempty"`
	RevenueYOY *float64 `json:"revenueYOY,omitempty"`
	ProfitYOY  *float64 `json:"profitYOY,omitempty"`
	Margin     *float64 `json:"margin,omitempty"`
}

func (s *Service) finance(ctx context.Context, v Security) *Finance {
	report := "RPT_F10_FINANCE_MAINFINADATA"
	switch v.symbol[:2] {
	case "hk":
		report = "RPT_HKF10_FN_MAININDICATOR"
	case "us":
		report = "RPT_USF10_FN_GMAININDICATOR"
	}
	params := url.Values{"reportName": {report}, "columns": {"ALL"}, "filter": {`(SECURITY_CODE="` + v.Code + `")`}, "sortColumns": {"REPORT_DATE"}, "sortTypes": {"-1"}, "pageNumber": {"1"}, "pageSize": {"3"}, "source": {"SECURITIES"}, "client": {"PC"}}
	raw, err := s.get(ctx, "https://datacenter.eastmoney.com/securities/api/data/v1/get", params)
	if err != nil {
		return nil
	}
	var data struct {
		Result struct {
			Data []struct {
				SECURITY_CODE, REPORT_DATE, REPORT_TYPE, CURRENCY, CURRENCY_ABBR, NOTICE_DATE                                                 string
				TOTALOPERATEREVE, TOTALOPERATEREVETZ, PARENTNETPROFIT, PARENTNETPROFITTZ, XSJLL                                               *float64
				OPERATE_INCOME, OPERATE_INCOME_YOY, PARENT_HOLDER_NETPROFIT, PARENT_HOLDER_NETPROFIT_YOY, HOLDER_PROFIT_YOY, NET_PROFIT_RATIO *float64
			}
		}
	}
	if json.Unmarshal(raw, &data) != nil {
		return nil
	}
	for _, row := range data.Result.Data {
		if !strings.EqualFold(row.SECURITY_CODE, v.Code) || len(row.REPORT_DATE) < 10 {
			continue
		}
		if d, e := time.Parse(time.DateOnly, row.REPORT_DATE[:10]); e != nil || d.After(time.Now()) {
			continue
		}
		if len(row.NOTICE_DATE) >= 10 && row.NOTICE_DATE[:10] > time.Now().UTC().Add(8*time.Hour).Format(time.DateOnly) {
			continue
		}
		f := &Finance{End: row.REPORT_DATE[:10], Period: row.REPORT_TYPE, Currency: row.CURRENCY, Revenue: row.TOTALOPERATEREVE, Profit: row.PARENTNETPROFIT, RevenueYOY: row.TOTALOPERATEREVETZ, ProfitYOY: row.PARENTNETPROFITTZ, Margin: row.XSJLL}
		switch v.symbol[:2] {
		case "hk":
			// The listing currency may differ from the issuer's reporting currency.
			f.Currency = ""
			f.Revenue = nil
			f.Profit = nil
			f.RevenueYOY = row.OPERATE_INCOME_YOY
			f.ProfitYOY = row.HOLDER_PROFIT_YOY
			f.Margin = row.NET_PROFIT_RATIO
		case "us":
			f.Currency = row.CURRENCY_ABBR
			f.Revenue = row.OPERATE_INCOME
			f.Profit = row.PARENT_HOLDER_NETPROFIT
			f.RevenueYOY = row.OPERATE_INCOME_YOY
			f.ProfitYOY = row.PARENT_HOLDER_NETPROFIT_YOY
			f.Margin = row.NET_PROFIT_RATIO
		}
		if f.Currency == "" {
			f.Revenue = nil
			f.Profit = nil
		}
		if f.Revenue != nil || f.Profit != nil || f.ProfitYOY != nil || f.RevenueYOY != nil || f.Margin != nil {
			return f
		}
	}
	return nil
}

type Article struct {
	Date  string `json:"date"`
	Title string `json:"title"`
	Media string `json:"media"`
	URL   string `json:"url"`
}

var markup = regexp.MustCompile("<[^>]*>")

func clean(text string) string {
	return strings.Join(strings.Fields(markup.ReplaceAllString(html.UnescapeString(text), "")), " ")
}
func (s *Service) news(ctx context.Context, v Security) []Article {
	key := v.Name
	if strings.HasPrefix(v.symbol, "us") {
		key = v.Code
	}
	const kind = "cmsArticleWebOld"
	payload, _ := json.Marshal(map[string]any{"uid": "", "keyword": key, "type": []string{kind}, "client": "web", "clientType": "web", "clientVersion": "curr", "param": map[string]any{kind: map[string]any{"searchScope": "default", "sort": "default", "pageIndex": 1, "pageSize": 20, "preTag": "", "postTag": ""}}})
	raw, err := s.get(ctx, "https://search-api-web.eastmoney.com/search/jsonp", url.Values{"param": {string(payload)}, "cb": {"jQuery"}})
	if err != nil {
		return nil
	}
	text := strings.TrimSpace(string(raw))
	body, ok := strings.CutPrefix(text, "jQuery(")
	if !ok {
		return nil
	}
	body, ok = strings.CutSuffix(strings.TrimSuffix(body, ";"), ")")
	var response struct {
		Result map[string][]struct{ Date, Title, Content, MediaName, URL string }
	}
	if !ok || json.Unmarshal([]byte(body), &response) != nil {
		return nil
	}
	var news []Article
	seen := map[string]bool{}
	now := time.Now().UTC().Add(8 * time.Hour)
	for _, item := range response.Result[kind] {
		u, err := url.Parse(item.URL)
		if err != nil || u.Scheme != "https" || u.User != nil || !strings.HasSuffix(u.Hostname(), ".eastmoney.com") || u.Port() != "" {
			continue
		}
		d, err := time.Parse(time.DateTime, item.Date)
		if err != nil || d.After(now) || d.Before(now.AddDate(0, 0, -90)) {
			continue
		}
		title := clean(item.Title)
		if title == "" || len(title) > 500 || seen[title] || seen[item.URL] {
			continue
		}
		if !strings.Contains(strings.ToUpper(clean(title+item.Content)), strings.ToUpper(key)) {
			continue
		}
		seen[title] = true
		seen[item.URL] = true
		news = append(news, Article{item.Date[:16], title, clean(item.MediaName), item.URL})
	}
	slices.SortStableFunc(news, func(a, b Article) int {
		directA := strings.Contains(a.Title, v.Name) || strings.Contains(a.Title, v.Code)
		directB := strings.Contains(b.Title, v.Name) || strings.Contains(b.Title, v.Code)
		if directA != directB {
			if directA {
				return -1
			}
			return 1
		}
		return strings.Compare(b.Date, a.Date)
	})
	return news[:min(4, len(news))]
}
