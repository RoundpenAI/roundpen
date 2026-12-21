package skillstore

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RoundpenAI/roundpen/internal/installid"
)

type gateway struct {
	base     string
	key      ed25519.PublicKey
	identity *installid.Identity
	client   *http.Client
	mu       sync.Mutex
}
type receipt struct {
	App     string `json:"app"`
	SKU     string `json:"sku"`
	Device  string `json:"device"`
	Number  string `json:"number"`
	Amount  int64  `json:"amount"`
	State   string `json:"state"`
	Expires int64  `json:"expires"`
	CodeURL string `json:"codeUrl,omitempty"`
	Nonce   string `json:"nonce"`
	Seller  string `json:"seller"`
}

func configuredGateway(id *installid.Identity) *gateway {
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("ROUNDPEN_PAY_GATEWAY_URL")), "/")
	key, _ := hex.DecodeString(strings.TrimSpace(os.Getenv("ROUNDPEN_PAY_PUBLIC_KEY")))
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || len(key) != ed25519.PublicKeySize || id == nil {
		return nil
	}
	return &gateway{base: base, key: key, identity: id, client: &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

var errReceipt = errors.New("invalid purchase receipt")

func (g *gateway) verify(data []byte, p *product, nonce string) (receipt, error) {
	var env struct {
		Payload   []byte
		Signature string
	}
	var o receipt
	if json.Unmarshal(data, &env) != nil {
		return o, errReceipt
	}
	sig, err := hex.DecodeString(env.Signature)
	if err != nil || !ed25519.Verify(g.key, env.Payload, sig) || json.Unmarshal(env.Payload, &o) != nil ||
		o.App != "roundpen" || o.Device != g.identity.PublicKeyHex() || o.SKU != p.SKU ||
		(nonce != "" && o.Nonce != nonce) || o.Amount <= 0 || (o.State != "none" && o.Number == "") {
		return receipt{}, errReceipt
	}
	switch o.State {
	case "pending":
		if o.CodeURL != "" && !strings.HasPrefix(o.CodeURL, "weixin://") {
			return receipt{}, errReceipt
		}
	case "paid", "refunded", "closed", "none":
	default:
		return receipt{}, errReceipt
	}
	return o, nil
}

func (h *Handler) owned(ctx context.Context, p *product) (bool, error) {
	if p.Preview {
		return false, nil
	}
	if p.Amount == 0 {
		return true, nil
	}
	g := h.gateway
	if g == nil {
		return false, nil
	}
	var raw []byte
	err := h.db.QueryRowContext(ctx, "SELECT receipt FROM skill_pack_receipts WHERE device=$1 AND sku=$2", g.identity.PublicKeyHex(), p.SKU).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	o, err := g.verify(raw, p, "")
	return err == nil && o.State == "paid", nil
}

// A later poll must not overwrite a paid receipt with a stale pending result.
func (h *Handler) sync(ctx context.Context, p *product, action string) (receipt, error) {
	g := h.gateway
	g.mu.Lock()
	defer g.mu.Unlock()
	req, n, err := g.signedRequest(ctx, p, action, g.base+"/v1/orders/roundpen/"+p.SKU+"/"+action)
	if err != nil {
		return receipt{}, err
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return receipt{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 409 || resp.StatusCode == 404 {
		return receipt{}, errChanged
	}
	if resp.StatusCode != 200 {
		return receipt{}, errReceipt
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<10))
	if err != nil {
		return receipt{}, err
	}
	o, err := g.verify(data, p, n)
	if err != nil {
		return receipt{}, err
	}
	if action == "checkout" && o.State == "pending" && o.Amount != p.Amount {
		return receipt{}, errChanged
	}
	if o.State == "paid" || o.State == "refunded" || o.State == "pending" || o.State == "closed" {
		_, err = h.db.ExecContext(ctx, `INSERT INTO skill_pack_receipts(device,sku,receipt) VALUES ($1,$2,$3)
   ON CONFLICT(device,sku) DO UPDATE SET receipt=excluded.receipt,updated_at=now()`, o.Device, o.SKU, data)
	}
	if err == nil {
		h.metrics.payment(ctx, action, o)
	}
	return o, err
}

// Only check previously initiated orders. Browsing never initiates a gateway request.
func (h *Handler) reconcile(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		items := h.products(ctx, false).items
		for i := range items {
			p := &items[i]
			if p.Preview || p.Amount == 0 {
				continue
			}
			var raw []byte
			var updated time.Time
			if h.db.QueryRowContext(ctx, "SELECT receipt, updated_at FROM skill_pack_receipts WHERE device=$1 AND sku=$2", h.gateway.identity.PublicKeyHex(), p.SKU).Scan(&raw, &updated) != nil {
				continue
			}
			o, err := h.gateway.verify(raw, p, "")
			if err == nil && (o.State == "pending" || o.State == "paid" && time.Since(updated) > 24*time.Hour) {
				_, _ = h.sync(ctx, p, "status")
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (g *gateway) signedRequest(ctx context.Context, p *product, action, endpoint string) (*http.Request, string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return nil, "", err
	}
	n := hex.EncodeToString(b[:])
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	amount := strconv.FormatInt(p.Amount, 10)
	sku := "roundpen/" + p.SKU
	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("X-Device", g.identity.PublicKeyHex())
	req.Header.Set("X-Time", ts)
	req.Header.Set("X-Amount", amount)
	req.Header.Set("X-Nonce", n)
	req.Header.Set("X-Signature", g.identity.SignPurchase(action, sku, amount, ts, n))
	return req, n, nil
}
