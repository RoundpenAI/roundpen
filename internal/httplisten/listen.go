// Package httplisten binds the control-plane HTTP server.
//
// The fnOS package uses the "local:<port>" form so :9527 stays on loopback
// and private LAN / Docker-bridge addresses. Public IPv4 and global IPv6
// are left unbound.
package httplisten

import (
	"fmt"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
)

const localPrefix = "local:"

// IsLocal reports whether addr is the fnOS local-only listen spec.
func IsLocal(addr string) bool {
	return strings.HasPrefix(strings.TrimSpace(addr), localPrefix)
}

// LocalPort extracts the port from a "local:<port>" listen spec.
func LocalPort(addr string) (string, error) {
	addr = strings.TrimSpace(addr)
	if !strings.HasPrefix(addr, localPrefix) {
		return "", fmt.Errorf("httplisten: not a local listen spec: %q", addr)
	}
	port := strings.TrimSpace(strings.TrimPrefix(addr, localPrefix))
	if port == "" {
		return "", fmt.Errorf("httplisten: local listen spec missing port")
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 0 || n > 65535 {
		return "", fmt.Errorf("httplisten: invalid port %q", port)
	}
	return port, nil
}

// Serve listens according to addr. Ordinary addresses use ListenAndServe.
// "local:<port>" binds loopback plus private unicast addresses only.
func Serve(srv *http.Server, addr string) error {
	if srv == nil {
		return fmt.Errorf("httplisten: nil server")
	}
	if !IsLocal(addr) {
		srv.Addr = addr
		return srv.ListenAndServe()
	}
	port, err := LocalPort(addr)
	if err != nil {
		return err
	}
	lns, err := ListenLocal(port)
	if err != nil {
		return err
	}
	errCh := make(chan error, len(lns))
	for _, ln := range lns {
		ln := ln
		go func() {
			errCh <- srv.Serve(ln)
		}()
	}
	err = <-errCh
	if err == nil || err == http.ErrServerClosed {
		return err
	}
	_ = srv.Close()
	return err
}

// ListenLocal opens TCP listeners on loopback and private addresses for port.
// IPv4 loopback is required; other addresses that fail to bind are skipped.
func ListenLocal(port string) ([]net.Listener, error) {
	ips := LocalIPs()
	var lns []net.Listener
	loopbackOK := false
	var firstErr error
	for _, ip := range ips {
		ln, err := listenIP(ip, port)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if ip.Equal(net.IPv4(127, 0, 0, 1)) || (ip.To4() != nil && ip.IsLoopback()) {
			loopbackOK = true
		}
		lns = append(lns, ln)
	}
	if !loopbackOK {
		for _, ln := range lns {
			_ = ln.Close()
		}
		if firstErr != nil {
			return nil, fmt.Errorf("httplisten: bind 127.0.0.1:%s: %w", port, firstErr)
		}
		return nil, fmt.Errorf("httplisten: bind 127.0.0.1:%s failed", port)
	}
	return lns, nil
}

// LocalIPs returns loopback and private unicast addresses currently assigned
// to up interfaces. Public IPv4 and global IPv6 are omitted.
func LocalIPs() []net.IP {
	return localIPsFrom(interfaceAddrs())
}

func listenIP(ip net.IP, port string) (net.Listener, error) {
	network := "tcp4"
	if ip.To4() == nil {
		network = "tcp6"
	}
	return net.Listen(network, net.JoinHostPort(ip.String(), port))
}

func interfaceAddrs() []net.Addr {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []net.Addr
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		out = append(out, addrs...)
	}
	return out
}

func localIPsFrom(addrs []net.Addr) []net.IP {
	seen := map[string]net.IP{}
	add := func(ip net.IP) {
		ip = normalizeIP(ip)
		if ip == nil || !isLocalIP(ip) {
			return
		}
		seen[ip.String()] = ip
	}
	add(net.IPv4(127, 0, 0, 1))
	add(net.IPv6loopback)
	for _, addr := range addrs {
		add(addrIP(addr))
	}
	out := make([]net.IP, 0, len(seen))
	for _, ip := range seen {
		out = append(out, ip)
	}
	sort.Slice(out, func(i, j int) bool {
		return ipLess(out[i], out[j])
	})
	return out
}

func addrIP(addr net.Addr) net.IP {
	switch v := addr.(type) {
	case *net.IPNet:
		return v.IP
	case *net.IPAddr:
		return v.IP
	default:
		host, _, err := net.SplitHostPort(addr.String())
		if err != nil {
			return net.ParseIP(addr.String())
		}
		return net.ParseIP(host)
	}
}

func normalizeIP(ip net.IP) net.IP {
	if ip == nil {
		return nil
	}
	if ip4 := ip.To4(); ip4 != nil {
		return append(net.IP(nil), ip4...)
	}
	if ip16 := ip.To16(); ip16 != nil {
		return append(net.IP(nil), ip16...)
	}
	return nil
}

func isLocalIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate()
}

func ipLess(a, b net.IP) bool {
	a4, b4 := a.To4() != nil, b.To4() != nil
	if a4 != b4 {
		return a4
	}
	if a.IsLoopback() != b.IsLoopback() {
		return a.IsLoopback()
	}
	return a.String() < b.String()
}
