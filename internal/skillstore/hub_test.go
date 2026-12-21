package skillstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/RoundpenAI/roundpen/internal/installid"
)

const fixture = `{"version":2,"products":[{"sku":"stock","name":"股票","amount":4900,"trial":"try","samples":[{}],"skills":[{"title":"report"}]},{"sku":"event","name":"活动","samples":[{}],"skills":[{"title":"plan","prompt":"free text"}]}]}`

func TestRemoteCatalog(t *testing.T) {
	c, err := parseCatalog([]byte(fixture))
	if err != nil || c.version != 2 || c.find("stock").trial != "try" || len(c.find("stock").Skills) != 1 || c.find("event").Skills[0].prompt != "free text" {
		t.Fatal("wrong catalog", err)
	}
	raw, _ := json.Marshal(c.items)
	if strings.Contains(string(raw), "free text") || strings.Contains(string(raw), "try") {
		t.Fatal("prompt exposed")
	}
	for _, s := range []string{strings.Replace(fixture, "4900", "-1", 1), strings.Replace(fixture, "event", "stock", 1), "truncated", strings.Replace(fixture, `"report"`, `"report","prompt":"leak"`, 1)} {
		if _, err := parseCatalog([]byte(s)); err == nil {
			t.Fatal("accepted invalid catalog")
		}
	}
}

func TestRemoteDeliveryAndCache(t *testing.T) {
	id, err := installid.LoadOrGenerate(t.TempDir(), 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/catalog":
			fmt.Fprint(w, fixture)
		case "/v1/packs/stock":
			if r.Header.Get("X-Signature") != id.SignPurchase("status", "roundpen/stock", "4900", r.Header.Get("X-Time"), r.Header.Get("X-Nonce")) {
				t.Error("wrong signature")
			}
			fmt.Fprint(w, `{"sku":"stock","version":2,"skills":[{"title":"report","prompt":"private"}]}`)
		default:
			t.Error("unexpected request")
		}
	}))
	defer server.Close()
	t.Setenv("ROUNDPEN_SKILL_HUB_URL", server.URL)
	dir := t.TempDir()
	h := Handler{hub: newHub(dir), gateway: &gateway{identity: id}}
	h.hub.client = server.Client()
	ctx := t.Context()
	check := func() {
		t.Helper()
		c := h.products(ctx, false)
		if c.version != 2 {
			t.Fatal("no catalog")
		}
		s, err := h.paidSkills(ctx, c.find("stock"), 2)
		if err != nil || len(s) != 1 || s[0].prompt != "private" {
			t.Fatal("delivery", err)
		}
	}
	check()
	if _, err = h.paidSkills(ctx, h.hub.last.find("stock"), 3); !errors.Is(err, errReceipt) {
		t.Fatal("accepted mismatched version")
	}
	server.Close()
	h.hub = newHub(dir)
	check()
	if h.products(ctx, true).version != 0 {
		t.Fatal("stale checkout")
	}
}

func TestLiveHub(t *testing.T) {
	if os.Getenv("STOCK_LIVE_TEST") != "1" {
		t.Skip("opt-in live hub")
	}
	t.Setenv("ROUNDPEN_SKILL_HUB_URL", "https://skill.ttz.ac.cn")
	h := Handler{hub: newHub(t.TempDir())}
	c := h.products(context.Background(), true)
	p := c.find("stock")
	if c.version == 0 || p == nil || len(p.Skills) == 0 || p.Skills[0].prompt != "" {
		t.Fatal("invalid remote listing")
	}
	t.Log(c.version, len(c.items), len(p.Skills))
	id, err := installid.LoadOrGenerate(t.TempDir(), 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	h.gateway = &gateway{identity: id}
	if _, err = h.paidSkills(t.Context(), p, c.version); !errors.Is(err, errDenied) {
		t.Fatal("new device must be denied delivery", err)
	}
}

func TestHubFormCannotRegisterRuntime(t *testing.T) {
	base := strings.Replace(fixture, `"sku":"event"`, `"sku":"event","runtime":{"panel":"stock","credentials":[{"register":"https://example.invalid"}]},"fields":[{"label":"场地","hint":"填写城市"}]`, 1)
	c, err := parseCatalog([]byte(base))
	if err != nil || len(c.find("event").Fields) != 1 || c.find("event").Fields[0].Label != "场地" {
		t.Fatal("missing form", err)
	}
	data, _ := json.Marshal(c.items)
	if strings.Contains(string(data), "runtime") || strings.Contains(string(data), "example.invalid") {
		t.Fatal("untrusted panel")
	}
	if _, err = parseCatalog([]byte(strings.Replace(base, "场地", " ", 1))); err == nil {
		t.Fatal("empty field")
	}
}
