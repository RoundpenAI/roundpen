package skillstore

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/RoundpenAI/roundpen/internal/api/auth"
	"github.com/RoundpenAI/roundpen/internal/installid"
	"github.com/RoundpenAI/roundpen/internal/storage"
	"github.com/google/uuid"
)

func TestCatalog(t *testing.T) {
	seen := map[string]bool{}
	for _, p := range catalog {
		if seen[p.SKU] || p.SKU == "" || len(p.Samples) == 0 || !p.Preview && len(p.Skills) == 0 || p.Amount > 0 && p.trial == "" {
			t.Fatalf("invalid product %s", p.SKU)
		}
		seen[p.SKU] = true
		data, _ := json.Marshal(p)
		for _, s := range p.Skills {
			if s.prompt == "" || strings.Contains(string(data), s.prompt) {
				t.Fatal("missing or exposed instruction")
			}
		}
	}
	if find("event").Amount != 0 || find("stock").Amount != 4900 || find("bid").Amount != 9900 {
		t.Fatal("catalog prices")
	}
}

func TestReceipts(t *testing.T) {
	id, err := installid.LoadOrGenerate(t.TempDir(), 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	key, priv, _ := ed25519.GenerateKey(nil)
	g := gateway{key: key, identity: id}
	p := find("stock")
	o := receipt{App: "roundpen", SKU: p.SKU, Device: id.PublicKeyHex(), State: "paid", Amount: p.Amount, Number: "A1", Nonce: "new"}
	raw, _ := json.Marshal(o)
	data, _ := json.Marshal(map[string]any{"payload": raw, "signature": hex.EncodeToString(ed25519.Sign(priv, raw))})
	if _, err = g.verify(data, p, "new"); err != nil {
		t.Fatal(err)
	}
	if _, err = g.verify(data, p, "old"); err == nil {
		t.Fatal("replayed response")
	}
	if _, err = g.verify(data, find("bid"), ""); err == nil {
		t.Fatal("cross-product")
	}
	g.identity, _ = installid.LoadOrGenerate(t.TempDir(), 0, nil)
	if _, err = g.verify(data, p, ""); err == nil {
		t.Fatal("cross-device")
	}
	g.identity = id
	g.key, _, _ = ed25519.GenerateKey(nil)
	if _, err = g.verify(data, p, ""); err == nil {
		t.Fatal("wrong signing key")
	}
}

func TestStoreIntegration(t *testing.T) {
	dsn := os.Getenv("ROUNDPEN_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set ROUNDPEN_TEST_DATABASE_URL")
	}
	ctx := context.Background()
	db, err := storage.OpenPostgres(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = db.MigrateEmbedded(ctx); err != nil {
		t.Fatal(err)
	}
	id, err := installid.LoadOrGenerate(t.TempDir(), 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.SQL.Exec("DELETE FROM skill_pack_receipts WHERE device=$1", id.PublicKeyHex())
	h := &Handler{db: db.SQL}
	mux := http.NewServeMux()
	h.mount(mux)
	a, b := uuid.NewString(), uuid.NewString()
	for _, u := range []string{a, b} {
		if _, err = db.SQL.Exec("INSERT INTO users(username,api_key) VALUES ($1,$2)", u, "rp-"+u); err != nil {
			t.Fatal(err)
		}
		defer db.SQL.Exec("DELETE FROM users WHERE username=$1", u)
	}
	call := func(user, path string, code int) string {
		t.Helper()
		method := "POST"
		if path == "/v1/me/skill-store" {
			method = "GET"
		}
		req := httptest.NewRequest(method, path, nil)
		if user != "" {
			req = req.WithContext(auth.WithUser(req.Context(), &storage.User{Username: user, Role: storage.RoleUser}))
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != code {
			t.Fatalf("%s got %d %s", path, w.Code, w.Body)
		}
		return w.Body.String()
	}
	draft := func(user, sku string) string {
		t.Helper()
		var d struct{ AssistantID, Prompt string }
		if err := json.Unmarshal([]byte(call(user, "/v1/me/skill-store/"+sku+"/draft/0", 200)), &d); err != nil || d.AssistantID == "" || d.Prompt == "" {
			t.Fatal("invalid assistant")
		}
		return d.AssistantID
	}
	call("", "/v1/me/skill-store", 401)
	call(a, "/v1/admin/skill-store/stock/checkout", 403)
	call(a, "/v1/me/skill-store/stock/draft/0", 403)
	call(a, "/v1/me/skill-store/stock/draft/trial", 200)
	x := draft(a, "event")
	if x != draft(a, "event") || x == draft(b, "event") {
		t.Fatal("assistant mapping not idempotent or personal")
	}
	if strings.Contains(call(b, "/v1/me/skill-store", 200), x) {
		t.Fatal("other user's assistant")
	}
	pub, priv, _ := ed25519.GenerateKey(nil)
	state := "paid"
	svc := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nonce := r.Header.Get("X-Nonce")
		if r.Header.Get("X-Signature") != id.SignPurchase("status", "roundpen/stock", "4900", r.Header.Get("X-Time"), nonce) {
			t.Error("bad request signature")
		}
		raw, _ := json.Marshal(receipt{App: "roundpen", SKU: "stock", Device: id.PublicKeyHex(), State: state, Amount: 4900, Number: "A1", Nonce: nonce})
		json.NewEncoder(w).Encode(map[string]any{"payload": raw, "signature": hex.EncodeToString(ed25519.Sign(priv, raw))})
	}))
	defer svc.Close()
	h.gateway = &gateway{identity: id, key: pub, client: svc.Client(), base: svc.URL}
	if _, err = h.sync(ctx, find("stock"), "status"); err != nil {
		t.Fatal(err)
	}
	if draft(a, "stock") == draft(b, "stock") {
		t.Fatal("shared user data")
	}
	call(a, "/v1/me/skill-store/bid/draft/0", 403)
	state = "refunded"
	if _, err = h.sync(ctx, find("stock"), "status"); err != nil {
		t.Fatal(err)
	}
	call(a, "/v1/me/skill-store/stock/draft/0", 403)
}
