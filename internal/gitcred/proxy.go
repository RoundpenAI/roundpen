package gitcred

import (
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RoundpenAI/roundpen/internal/policy"
)

const (
	ProxyPath   = "/_git/"
	leaseHeader = "X-Roundpen-Git"
	leaseTTL    = 10 * time.Minute
)

type credentialSource interface {
	bindings(context.Context, string) ([]binding, error)
	Get(context.Context, string, string) (*Cred, error)
}

// Proxy keeps PATs on the control plane. Each exec or terminal receives a
// short-lived grant for the currently allowed Git hosts, never a PAT.
type Proxy struct {
	store     credentialSource
	baseURL   string
	transport http.RoundTripper
	leases    sync.Map // random token -> *lease
}

type lease struct {
	ctx     context.Context
	user    string
	tunnel  *policy.Profile
	canPush bool
	hosts   map[string]string // credential ID -> host at issuance
}

func NewProxy(store *Store, baseURL, privateHosts string) *Proxy {
	return &Proxy{
		store:     store,
		baseURL:   strings.TrimRight(baseURL, "/"),
		transport: gitTransport(privateHosts),
	}
}

// ExecEnv uses command-scoped Git config. Git saves the original origin URL
// in .git/config. Only Git HTTP requests to this proxy carry the lease header.
func (p *Proxy) ExecEnv(ctx context.Context, user string, terminal bool) (map[string]string, func(), error) {
	profile := policy.FromContext(ctx)
	if profile != nil && profile.NetworkTier == policy.NetworkNone {
		return nil, nil, nil
	}
	creds, err := p.store.bindings(ctx, user)
	if err != nil {
		return nil, nil, err
	}
	var tunnel *policy.Profile
	base := p.baseURL
	if profile != nil && profile.NetworkTier != policy.NetworkAll {
		tunnel = profile
		// Handled by the restricted container's loopback HTTP proxy.
		base = "http://roundpen-git.invalid"
	}
	base += ProxyPath
	hosts := make(map[string]string)
	env := make(map[string]string)
	n := 0
	add := func(key, value string) {
		env["GIT_CONFIG_KEY_"+strconv.Itoa(n)] = key
		env["GIT_CONFIG_VALUE_"+strconv.Itoa(n)] = value
		n++
	}
	for _, c := range creds {
		if c.ID == "" || c.Host == "" || normalizeHost(c.Host) != c.Host {
			continue
		}
		if profile != nil && !policy.CheckNetwork(profile, "https://"+c.Host).Allowed {
			continue
		}
		hosts[c.ID] = c.Host
		key := "url." + base + c.ID + "/.insteadOf"
		add(key, "https://"+c.Host+"/")
		add(key, "git@"+c.Host+":")
		add(key, "ssh://git@"+c.Host+"/")
	}
	if len(hosts) == 0 {
		return nil, nil, nil
	}
	token := rand.Text()
	add("http."+base+".extraHeader", leaseHeader+": "+token)
	add("http."+base+".followRedirects", "false")
	env["GIT_CONFIG_COUNT"] = strconv.Itoa(n)
	env["GIT_TERMINAL_PROMPT"] = "0"

	leaseCtx, cancel := context.WithTimeout(ctx, leaseTTL)
	p.leases.Store(token, &lease{ctx: leaseCtx, user: user, tunnel: tunnel, canPush: terminal && profile == nil, hosts: hosts})
	revoke := func() { cancel(); p.leases.Delete(token) }
	context.AfterFunc(leaseCtx, func() { p.leases.Delete(token) })
	return env, revoke, nil
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.ServeProxy(w, r, nil)
}

// ServeProxy only accepts Smart HTTP RPCs, authenticated by the exec grant.
// Requests from restricted containers must arrive via the policy proxy.
func (p *Proxy) ServeProxy(w http.ResponseWriter, r *http.Request, profile *policy.Profile) {
	entry, ok := p.leases.Load(r.Header.Get(leaseHeader))
	if !ok {
		http.Error(w, "invalid Git grant", http.StatusUnauthorized)
		return
	}
	grant := entry.(*lease)
	if grant.ctx.Err() != nil || grant.tunnel != profile {
		http.Error(w, "invalid Git grant", http.StatusForbidden)
		return
	}
	suffix, prefixed := strings.CutPrefix(r.URL.Path, ProxyPath)
	id, rpc, found := strings.Cut(suffix, "/")
	host, allowed := grant.hosts[id]
	if !prefixed || !found || !allowed || (profile != nil && !policy.CheckNetwork(profile, "https://"+host).Allowed) {
		http.Error(w, "Git host not granted", http.StatusForbidden)
		return
	}
	wantType := rpcResponseType(r, rpc)
	if wantType == "" {
		http.Error(w, "expected Git smart HTTP", http.StatusBadRequest)
		return
	}

	if !grant.canPush && strings.HasPrefix(wantType, "application/x-git-receive-pack-") {
		http.Error(w, "Git push requires the owner's terminal", http.StatusForbidden)
		return
	}

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(grant.ctx, cancel)
	defer stop()
	// Re-read on every request so deletion revokes access immediately and
	// editing a credential cannot retarget an existing grant to another host.
	c, err := p.store.Get(ctx, grant.user, id)
	if err != nil || c == nil || c.Host != host || c.Token == "" {
		http.Error(w, "Git credentials unavailable", http.StatusForbidden)
		return
	}
	remote, err := http.NewRequestWithContext(ctx, r.Method, "https://"+host, r.Body)
	if err != nil {
		http.Error(w, "invalid Git request", http.StatusBadRequest)
		return
	}
	remote.URL.Path = "/" + rpc
	remote.URL.RawQuery = r.URL.RawQuery
	remote.ContentLength = r.ContentLength
	for _, key := range []string{"Content-Type", "Content-Encoding", "Git-Protocol"} {
		if value := r.Header.Get(key); value != "" {
			remote.Header.Set(key, value)
		}
	}
	remote.SetBasicAuth(authUsername(c.Provider, c.Username), c.Token)
	// A single RoundTrip cannot follow redirects with the user's credentials.
	resp, err := p.transport.RoundTrip(remote)
	if err != nil {
		http.Error(w, "Git upstream unavailable", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != wantType {
		http.Error(w, fmt.Sprintf("Git upstream rejected request (HTTP %d)", resp.StatusCode), http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", wantType)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, resp.Body)
}

func rpcResponseType(r *http.Request, rpc string) string {
	if rpc == "" || strings.HasPrefix(rpc, "/") || path.Clean(rpc) != rpc || strings.HasPrefix(rpc, "../") || strings.ContainsAny(rpc, "\\\x00\r\n") {
		return ""
	}
	for _, service := range []string{"git-upload-pack", "git-receive-pack"} {
		if r.Method == "GET" && r.ContentLength == 0 && strings.HasSuffix(rpc, "/info/refs") && r.URL.RawQuery == "service="+service {
			return "application/x-" + service + "-advertisement"
		}
		if r.Method == "POST" && strings.HasSuffix(rpc, "/"+service) && r.URL.RawQuery == "" && r.Header.Get("Content-Type") == "application/x-"+service+"-request" {
			return "application/x-" + service + "-result"
		}
	}
	return ""
}
