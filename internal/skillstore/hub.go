package skillstore

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

type collection struct {
	version int64
	items   []product
}

func (c collection) find(s string) *product {
	for i := range c.items {
		if c.items[i].SKU == s {
			return &c.items[i]
		}
	}
	return nil
}

type hub struct {
	base, dir string
	client    *http.Client
	mu        sync.Mutex
	last      collection
	next      time.Time
}
type remoteSkill struct{ Title, Prompt string }
type bundle struct {
	Version int64
	SKU     string
	Skills  []remoteSkill
}

var validSKU = regexp.MustCompile("^[a-z0-9][a-z0-9_-]{0,47}$")

func parseCatalog(raw []byte) (collection, error) {
	var wire struct {
		Version  int64
		Products []struct {
			product
			Trial  string        `json:"trial"`
			Skills []remoteSkill `json:"skills"`
		}
	}
	bad := errors.New("invalid catalog")
	if json.Unmarshal(raw, &wire) != nil || wire.Version < 1 || len(wire.Products) < 1 || len(wire.Products) > 150 {
		return collection{}, bad
	}
	c := collection{version: wire.Version}
	for _, w := range wire.Products {
		p := w.product
		if !validSKU.MatchString(p.SKU) || c.find(p.SKU) != nil || p.Amount < 0 || p.Name == "" || len(p.Samples) == 0 || (!p.Preview && len(w.Skills) == 0) {
			return collection{}, bad
		}
		if len(p.Fields) > 8 {
			return collection{}, bad
		}
		for _, f := range p.Fields {
			if strings.TrimSpace(f.Label) == "" || len(f.Label) > 96 || len(f.Hint) > 300 {
				return collection{}, bad
			}
		}
		p.trial = w.Trial
		for _, s := range w.Skills {
			if s.Title == "" || (!p.Retired && !p.Preview && p.Amount == 0 && s.Prompt == "") || (p.Amount > 0 && s.Prompt != "") {
				return collection{}, bad
			}
			p.Skills = append(p.Skills, skill{s.Title, s.Prompt})
		}
		c.items = append(c.items, p)
	}
	return c, nil
}
func newHub(root string) *hub {
	base := strings.TrimRight(os.Getenv("ROUNDPEN_SKILL_HUB_URL"), "/")
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil
	}
	h := &hub{base: base, dir: filepath.Join(root, "skill-hub"), client: &http.Client{Timeout: 6 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	raw, _ := os.ReadFile(filepath.Join(h.dir, "catalog.json"))
	h.last, _ = parseCatalog(raw)
	return h
}
func (h *hub) save(name string, raw []byte) {
	if os.MkdirAll(h.dir, 0700) != nil {
		return
	}
	f, err := os.CreateTemp(h.dir, ".cache-*")
	if err != nil {
		return
	}
	defer os.Remove(f.Name())
	_, err = f.Write(raw)
	if f.Close() == nil && err == nil {
		_ = os.Rename(f.Name(), filepath.Join(h.dir, name))
	}
}
func (h *hub) fetch(req *http.Request) ([]byte, error) {
	res, err := h.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode == 403 || res.StatusCode == 401 {
		return nil, errDenied
	}
	if res.StatusCode != 200 {
		return nil, errors.New("hub unavailable")
	}
	return io.ReadAll(io.LimitReader(res.Body, 2<<20))
}
func (h *Handler) products(ctx context.Context, refresh bool) collection {
	remote := h.hub
	if remote == nil {
		return collection{items: catalog}
	}
	remote.mu.Lock()
	defer remote.mu.Unlock()
	if refresh || time.Now().After(remote.next) {
		updated := false
		remote.next = time.Now().Add(20 * time.Second)
		req, err := http.NewRequestWithContext(ctx, "GET", remote.base+"/v1/catalog", nil)
		if err == nil {
			if raw, err := remote.fetch(req); err == nil {
				if c, err := parseCatalog(raw); err == nil {
					if c.version != remote.last.version {
						remote.save("catalog.json", raw)
					}
					remote.last = c
					updated = true
				}
			}
		}
		if refresh && !updated {
			return collection{}
		}
	}
	if remote.last.version == 0 {
		return collection{items: catalog}
	}
	return remote.last
}

var errDenied = errors.New("hub denied delivery")

func (h *Handler) paidSkills(ctx context.Context, p *product, version int64) ([]skill, error) {
	// Owned receipts are verified by the caller even on a cache hit.
	name := "pack-" + p.SKU + ".json"
	parse := func(raw []byte) ([]skill, error) {
		var b bundle
		if json.Unmarshal(raw, &b) != nil || b.SKU != p.SKU || b.Version != version || len(b.Skills) != len(p.Skills) {
			return nil, errReceipt
		}
		var out []skill
		for i, s := range b.Skills {
			if s.Title != p.Skills[i].Title || s.Prompt == "" {
				return nil, errReceipt
			}
			out = append(out, skill{s.Title, s.Prompt})
		}
		return out, nil
	}
	raw, _ := os.ReadFile(filepath.Join(h.hub.dir, name))
	if skills, err := parse(raw); err == nil {
		return skills, nil
	}
	req, _, err := h.gateway.signedRequest(ctx, p, "status", h.hub.base+"/v1/packs/"+p.SKU)
	if err != nil {
		return nil, err
	}
	raw, err = h.hub.fetch(req)
	if err != nil {
		return nil, err
	}
	skills, err := parse(raw)
	if err == nil {
		h.hub.save(name, raw)
	}
	return skills, err
}
