// Package tracker adds source subscriptions and personal deadlines to local
// skill panels. No upstream URL, search term or file is supplied to a crawler.
package tracker

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/time/rate"
)

type Source struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

var sources = map[string]Source{
	"bid":       {"南京大学招标办公室 · 采购信息", "https://zb.nju.edu.cn/"},
	"video":     {"IT之家 · 科技资讯", "https://www.ithome.com/rss/"},
	"office":    {"国家统计局 · 最新发布", "https://www.stats.gov.cn/sj/zxfb/"},
	"sales":     {"国家会展中心（上海）· 展览排期", "https://www.neccsh.com/cecsh/exhibitioninfo/exhibitionlist.jspx?v=1"},
	"insurance": {"中国保险行业协会 · 协会要闻", "https://www.iachina.cn/col/col22/index.html"},
}

type Entry struct {
	Title string `json:"title"`
	Date  string `json:"date"`
	URL   string `json:"url"`
}
type Result struct {
	Source
	Fetched time.Time `json:"fetched"`
	Items   []Entry   `json:"items"`
}

type feed struct {
	sku    string
	client *http.Client
	mu     sync.Mutex
	cached Result
	retry  time.Time
	limit  *rate.Limiter
}

func newFeed(sku string) *feed {
	return &feed{sku: sku, limit: rate.NewLimiter(1, 6), client: &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

var unavailable = errors.New("source unavailable")

// One cache per source for the whole installation. Failed fetches never
// invalidate saved baselines or masquerade as an empty list.
func (f *feed) get(ctx context.Context, now time.Time) (Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.cached.Items) > 0 && now.Before(f.cached.Fetched.Add(15*time.Minute)) {
		return f.cached, nil
	}
	if now.Before(f.retry) {
		return Result{}, unavailable
	}
	src := sources[f.sku]
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src.URL, nil)
	if err != nil {
		return Result{}, unavailable
	}
	req.Header.Set("User-Agent", "Roundpen/2.6 (user-requested public index)")
	f.retry = now.Add(time.Minute)
	res, err := f.client.Do(req)
	if err != nil {
		return Result{}, unavailable
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return Result{}, unavailable
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 2<<20))
	if err != nil || len(raw) >= 2<<20 {
		return Result{}, unavailable
	}
	entries := parse(f.sku, raw)
	if len(entries) == 0 {
		return Result{}, unavailable
	}
	f.cached = Result{src, now, entries}
	return f.cached, nil
}

var day = regexp.MustCompile(`[12][0-9]{3}-[01][0-9]-[0-3][0-9]`)
var records = regexp.MustCompile(`(?s)<record><!\[CDATA\[(.*?)\]\]></record>`)
var china = time.FixedZone("UTC+8", 8*3600)

func parse(sku string, raw []byte) []Entry {
	base, _ := url.Parse(sources[sku].URL)
	seen := map[Entry]bool{}
	var entries []Entry
	add := func(title, date, href string) {
		title = strings.Join(strings.Fields(title), " ")
		date = strings.TrimSpace(date)
		u, e := base.Parse(strings.TrimSpace(href))
		if e != nil || href == "" || u.Scheme != "https" || u.Host != base.Host || u.User != nil || len(u.String()) > 512 || title == "" || len([]rune(title)) > 220 || len(entries) >= 80 {
			return
		}
		dates := day.FindAllString(date, -1)
		if len(dates) < 1 || len(dates) > 2 {
			return
		}
		for _, d := range dates {
			if _, e = time.Parse(time.DateOnly, d); e != nil {
				return
			}
		}
		row := Entry{title, strings.Join(dates, " 至 "), u.String()}
		if !seen[row] {
			seen[row] = true
			entries = append(entries, row)
		}
	}
	if sku == "video" {
		var rss struct {
			Items []struct {
				Title string `xml:"title"`
				Link  string `xml:"link"`
				Date  string `xml:"pubDate"`
			} `xml:"channel>item"`
		}
		if xml.Unmarshal(raw, &rss) != nil {
			return nil
		}
		for _, i := range rss.Items {
			tm, err := http.ParseTime(i.Date)
			if err == nil {
				add(i.Title, tm.In(china).Format("2006-01-02"), i.Link)
			}
		}
		return entries
	}
	if sku == "insurance" {
		var html bytes.Buffer
		for _, r := range records.FindAllSubmatch(raw, 80) {
			html.Write(r[1])
		}
		raw = html.Bytes()
	}
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	switch sku {
	case "bid":
		doc.Find("dd[rdate] a[href^='/cgxx']").Each(func(_ int, a *goquery.Selection) {
			title := a.AttrOr("title", "")
			if title != "" {
				add(a.Find("span").Text()+" "+title, a.Parent().AttrOr("rdate", ""), a.AttrOr("href", ""))
			}
		})
	case "office":
		doc.Find("a.pc_1600[href]").Each(func(_ int, a *goquery.Selection) {
			add(a.AttrOr("title", a.Text()), a.SiblingsFiltered("span").Text(), a.AttrOr("href", ""))
		})
	case "insurance":
		doc.Find(".xhyw-con").Each(func(_ int, s *goquery.Selection) {
			a := s.Find(".xhyw-title a").First()
			add(a.Text(), s.Find(".xhyw-detail span").Text(), a.AttrOr("href", ""))
		})
	case "sales":
		doc.Find("tr").Each(func(_ int, tr *goquery.Selection) {
			add(tr.Find(".exhibit-name").Text(), tr.ChildrenFiltered("td").Eq(1).Text(), base.String())
		})
	}
	return entries
}
