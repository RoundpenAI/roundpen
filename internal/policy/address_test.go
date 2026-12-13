package policy

import (
	"net/netip"
	"testing"
)

func TestAddressAllowed(t *testing.T) {
	for _, ip := range []string{
		"127.0.0.1", "::1", "::", "169.254.169.254", "168.63.129.16", "100.64.0.2",
		"0.0.0.1", "192.0.2.5", "198.18.1.1", "203.0.113.1", "240.0.1.2", "224.0.0.1",
		"::ffff:127.0.0.1", "::ffff:100.64.0.2", "::10.0.0.1", "64:ff9b::a00:1",
		"64:ff9b:1::a00:1", "2002:7f00:1::1", "2001:db8::2", "2001::fe", "fd00:ec2::254",
		"fe80::dead", "ff02::2", "2607:f8b0::1%eth0",
	} {
		addr := netip.MustParseAddr(ip)
		if AddressAllowed(addr, true) || AddressAllowed(addr, false) {
			t.Errorf("permitted reserved address %s", ip)
		}
	}
	for _, ip := range []string{"10.0.0.3", "172.16.0.1", "fd00::1", "::ffff:192.168.1.2"} {
		addr := netip.MustParseAddr(ip)
		if AddressAllowed(addr, false) || !AddressAllowed(addr, true) {
			t.Errorf("incorrect private host policy for %s", ip)
		}
	}
	for _, ip := range []string{"1.1.1.1", "8.8.8.8", "::ffff:8.8.8.8", "2606:4700:4700::1111"} {
		addr := netip.MustParseAddr(ip)
		if !AddressAllowed(addr, false) || !AddressAllowed(addr, true) {
			t.Errorf("blocked public address %s", ip)
		}
	}
}
