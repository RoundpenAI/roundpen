package gitcred

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/RoundpenAI/roundpen/internal/policy"
)

// An account may configure its own Git hosts. Reaching an internal Git
// server through the daemon additionally requires an operator-approved host.
func gitTransport(privateHosts string) *http.Transport {
	trusted := map[string]bool{}
	for _, host := range strings.Split(privateHosts, ",") {
		if host = normalizeHost(host); host != "" {
			if !strings.Contains(host, ":") {
				host += ":443"
			}
			trusted[host] = true
		}
	}
	return &http.Transport{
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil {
				return nil, err
			}
			dialer := net.Dialer{Timeout: 10 * time.Second}
			for _, addr := range addrs {
				addr = addr.Unmap()
				if !policy.AddressAllowed(addr, trusted[address]) {
					continue
				}
				// Dial the verified IP, keeping the original host for TLS.
				c, err := dialer.DialContext(ctx, network, net.JoinHostPort(addr.String(), port))
				if err == nil {
					return c, nil
				}
			}
			return nil, fmt.Errorf("Git host unreachable or blocked")
		},
	}
}
