package httplisten

import (
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestLocalIPsFromOmitsPublicAddresses(t *testing.T) {
	addrs := []net.Addr{
		&net.IPNet{IP: net.ParseIP("10.10.1.3"), Mask: net.CIDRMask(24, 32)},
		&net.IPNet{IP: net.ParseIP("172.17.0.1"), Mask: net.CIDRMask(16, 32)},
		&net.IPNet{IP: net.ParseIP("192.168.1.8"), Mask: net.CIDRMask(24, 32)},
		&net.IPNet{IP: net.ParseIP("8.8.8.8"), Mask: net.CIDRMask(32, 32)},
		&net.IPNet{IP: net.ParseIP("240e:3bd:32b6:9d20:3b9d:2bf1:bc9a:a883"), Mask: net.CIDRMask(64, 128)},
		&net.IPNet{IP: net.ParseIP("fd12:3456:789a:1::3"), Mask: net.CIDRMask(64, 128)},
		&net.IPNet{IP: net.ParseIP("fe80::1"), Mask: net.CIDRMask(64, 128)},
		&net.IPNet{IP: net.ParseIP("100.64.1.2"), Mask: net.CIDRMask(10, 32)},
	}
	got := localIPsFrom(addrs)
	want := map[string]bool{
		"127.0.0.1":           true,
		"::1":                 true,
		"10.10.1.3":           true,
		"172.17.0.1":          true,
		"192.168.1.8":         true,
		"fd12:3456:789a:1::3": true,
	}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %d local addresses", ipStrings(got), len(want))
	}
	for _, ip := range got {
		if !want[ip.String()] {
			t.Errorf("unexpected address %s", ip)
		}
		if ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLoopback() {
			t.Errorf("public address leaked into local listen set: %s", ip)
		}
	}
}

func TestListenLocalBindsLoopbackOnlyForPublicCheck(t *testing.T) {
	lns, err := ListenLocal("0")
	if err != nil {
		t.Fatal(err)
	}
	defer closeAll(lns)

	var loopback string
	for _, ln := range lns {
		host, port, err := net.SplitHostPort(ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		ip := net.ParseIP(host)
		if ip == nil {
			t.Fatalf("listener addr %s", ln.Addr())
		}
		if !isLocalIP(ip) {
			t.Fatalf("listener bound non-local address %s", ip)
		}
		if ip.Equal(net.IPv4(127, 0, 0, 1)) || ip.Equal(net.ParseIP("127.0.0.1")) {
			loopback = net.JoinHostPort("127.0.0.1", port)
		}
	}
	if loopback == "" {
		t.Fatal("missing IPv4 loopback listener")
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok")
	})
	srv := &http.Server{Handler: mux}
	defer srv.Close()
	for _, ln := range lns {
		ln := ln
		go srv.Serve(ln)
	}

	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get("http://" + loopback + "/health")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || string(body) != "ok" {
		t.Fatalf("health: %d %q", resp.StatusCode, body)
	}
}

func TestLocalPort(t *testing.T) {
	port, err := LocalPort("local:9527")
	if err != nil || port != "9527" {
		t.Fatalf("got %q %v", port, err)
	}
	if _, err := LocalPort(":9527"); err == nil {
		t.Fatal("expected error for non-local spec")
	}
}

func ipStrings(ips []net.IP) []string {
	out := make([]string, len(ips))
	for i, ip := range ips {
		out[i] = ip.String()
	}
	return out
}

func closeAll(lns []net.Listener) {
	for _, ln := range lns {
		_ = ln.Close()
	}
}
