// Package stock builds a user-initiated single-company snapshot on the NAS.
// Background checks require a separate opt-in and a personal rule.
package stock

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/RoundpenAI/roundpen/internal/api/auth"
	"github.com/RoundpenAI/roundpen/internal/httpx"
	"github.com/RoundpenAI/roundpen/internal/skillruntime"
	"golang.org/x/time/rate"
)

type Security struct {
	Code   string `json:"code"`
	Name   string `json:"name"`
	Market string `json:"market"`
	symbol string
}
type Report struct {
	revision string
	Security
	Fetched time.Time `json:"fetched"`
	Quote   *Quote    `json:"quote,omitempty"`
	Finance *Finance  `json:"finance,omitempty"`
	News    []Article `json:"news,omitempty"`
}
type result struct {
	Choices []Security `json:"choices,omitempty"`
	Report  *Report    `json:"report,omitempty"`
}
type Service struct {
	personal bool
	key      *skillruntime.Credential
	client   *http.Client
	limit    *rate.Limiter
	mu       sync.Mutex
	cached   map[string]*Report
}

func New() *Service {
	return &Service{personal: true, client: &http.Client{Timeout: 7 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, limit: rate.NewLimiter(1, 8), cached: map[string]*Report{}}
}

var queryRE = regexp.MustCompile(`^[\p{Han}a-zA-Z0-9.*_-]{1,26}$`)
var usRE = regexp.MustCompile(`^[A-Z]{1,6}([.][A-Z])?$`)
var cnRE = regexp.MustCompile(`^[0-9]{6}$`)
var hkRE = regexp.MustCompile(`^[0-9]{1,5}$`)

func normalize(q string) string {
	q = strings.ToUpper(strings.TrimSpace(q))
	for _, market := range []string{"SH", "SZ", "BJ", "HK", "SS"} {
		n := strings.TrimSuffix(strings.TrimPrefix(q, market), "."+market)
		if cnRE.MatchString(n) || hkRE.MatchString(n) {
			q = n
			break
		}
	}
	if hkRE.MatchString(q) {
		return strings.Repeat("0", 5-len(q)) + q
	}
	return strings.TrimSuffix(q, ".US")
}

func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	u := auth.GetUser(r.Context())
	if u == nil {
		httpx.WriteErr(w, 401, "unauthorized")
		return
	}
	var req struct{ Query string }
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 512)).Decode(&req) != nil || !queryRE.MatchString(strings.TrimSpace(req.Query)) {
		httpx.WriteErr(w, 400, "请输入股票代码或公司简称")
		return
	}
	q := normalize(req.Query)
	binding, err := s.binding(r.Context(), u.Username)
	if err != nil {
		httpx.WriteErr(w, 503, "凭证不可用，请重新绑定")
		return
	}
	if binding.Key != "" && auth.GetSessionID(r.Context()) == "" {
		httpx.WriteErr(w, 403, "请在本机控制台登录后使用个人凭证")
		return
	}
	cacheKey := u.Username + "\x00" + binding.Revision + "\x00" + q
	s.mu.Lock()
	cached := s.cached[cacheKey]
	s.mu.Unlock()
	if cached != nil && time.Since(cached.Fetched) < time.Minute {
		httpx.WriteJSON(w, 200, result{Report: cached})
		return
	}
	if !s.limit.Allow() {
		httpx.WriteErr(w, 429, "查询过于频繁，请稍后重试")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	out, err := s.lookup(ctx, q, binding)
	if binding.Key != "" && (err != nil || out.Report != nil && out.Report.Quote == nil) {
		httpx.WriteErr(w, 502, "TickFlow 行情不可用，请检查密钥、调用频率和服务状态")
		return
	}
	if err != nil {
		httpx.WriteErr(w, 502, "暂时无法取得数据，请稍后重试或粘贴资料")
		return
	}
	if out.Report == nil && len(out.Choices) == 0 {
		httpx.WriteErr(w, 404, "没有匹配的股票，请核对代码或公司简称")
		return
	}
	if out.Report != nil {
		s.mu.Lock()
		if len(s.cached) >= 64 {
			clear(s.cached)
		}
		s.cached[cacheKey] = out.Report
		s.mu.Unlock()
	}
	httpx.WriteJSON(w, 200, out)
}

func (s *Service) get(ctx context.Context, endpoint string, params url.Values) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", endpoint+"?"+params.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Roundpen/2.6 (personal stock research)")
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, errors.New("data unavailable")
	}
	return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
}
func (s *Service) resolve(ctx context.Context, q string) ([]Security, error) {
	raw, err := s.get(ctx, "https://searchapi.eastmoney.com/api/suggest/get", url.Values{"input": {q}, "type": {"14"}, "count": {"20"}})
	var data struct {
		QuotationCodeTable struct {
			Data []struct{ Code, Name, JYS, MktNum, SecurityTypeName string }
		}
	}
	if err != nil || json.Unmarshal(raw, &data) != nil {
		return nil, errors.New("lookup failed")
	}
	var choices []Security
	for _, row := range data.QuotationCodeTable.Data {
		v := Security{Code: row.Code, Name: row.Name}
		switch {
		case row.MktNum == "1" && cnRE.MatchString(row.Code) && strings.HasPrefix(row.Code, "6"):
			v.symbol = "sh" + row.Code
			v.Market = "沪市"
		case row.MktNum == "0" && row.SecurityTypeName == "京A" && cnRE.MatchString(row.Code):
			v.symbol = "bj" + row.Code
			v.Market = "北交所"
		case row.MktNum == "0" && cnRE.MatchString(row.Code) && (strings.HasPrefix(row.Code, "0") || strings.HasPrefix(row.Code, "3")) && !strings.Contains(row.SecurityTypeName, "指数"):
			v.symbol = "sz" + row.Code
			v.Market = "深市"
		case row.JYS == "HK" && row.SecurityTypeName == "港股" && len(row.Code) == 5 && hkRE.MatchString(row.Code):
			v.symbol = "hk" + row.Code
			v.Market = "港股"
		case row.SecurityTypeName == "美股" && usRE.MatchString(row.Code):
			suffix := map[string]string{"NYSE": ".N", "NASDAQ": ".OQ", "AMEX": ".A"}[row.JYS]
			if suffix == "" {
				continue
			}
			v.symbol = "us" + row.Code + suffix
			v.Market = row.JYS
		default:
			continue
		}
		if v.Code == q {
			return []Security{v}, nil
		}
		if !slices.Contains(choices, v) && len(choices) < 6 {
			choices = append(choices, v)
		}
	}
	// Never silently substitute a similar ticker for an unknown one.
	if cnRE.MatchString(q) || hkRE.MatchString(q) {
		return nil, nil
	}
	return choices, nil
}
func (s *Service) research(ctx context.Context, q string) (result, error) {
	return s.lookup(ctx, q, skillruntime.Binding{})
}
func (s *Service) lookup(ctx context.Context, q string, binding skillruntime.Binding) (result, error) {
	list := codeOnly(q)
	var err error
	if s.personal {
		list, err = s.resolve(ctx, q)
	}
	if err != nil {
		return result{}, err
	}
	if len(list) != 1 || list[0].Code != q && list[0].Name != q {
		return result{Choices: list}, nil
	}
	v := list[0]
	r := &Report{revision: binding.Revision, Security: v, Fetched: time.Now().UTC()}
	var wg sync.WaitGroup
	wg.Go(func() { r.Quote = s.readQuote(ctx, binding, v) })
	if s.personal {
		wg.Go(func() { r.Finance = s.finance(ctx, v) })
		wg.Go(func() { r.News = s.news(ctx, v) })
	}
	wg.Wait()
	if r.Quote == nil && r.Finance == nil && len(r.News) == 0 {
		return result{}, errors.New("no sources")
	}
	return result{Report: r}, nil
}
