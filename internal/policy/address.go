package policy

import "net/netip"

var (
	globalIPv6       = netip.MustParsePrefix("2000::/3")
	reservedNetworks = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("100.64.0.0/10"),    // shared address space
		netip.MustParsePrefix("168.63.129.16/32"), // Azure platform endpoint
		netip.MustParsePrefix("192.0.0.0/24"),
		netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("192.88.99.0/24"),
		netip.MustParsePrefix("198.18.0.0/15"),
		netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("240.0.0.0/4"),
		netip.MustParsePrefix("2001::/23"), // special assignments including Teredo
		netip.MustParsePrefix("2001:db8::/32"),
		netip.MustParsePrefix("2002::/16"), // 6to4
		netip.MustParsePrefix("3fff::/20"),
		netip.MustParsePrefix("fd00:ec2::254/128"), // AWS instance metadata
	}
)

// AddressAllowed checks a resolved address before the caller dials that
// exact IP. Only operators may opt a specific host into private routing.
// Restrict IPv6 to global unicast allocations, excluding NAT64, mapped
// private addresses and transition ranges that could bypass IPv4 checks.
func AddressAllowed(addr netip.Addr, trusted bool) bool {
	if addr.Zone() != "" {
		return false
	}
	addr = addr.Unmap()
	if !addr.IsGlobalUnicast() {
		return false
	}
	for _, prefix := range reservedNetworks {
		if prefix.Contains(addr) {
			return false
		}
	}
	if addr.IsPrivate() {
		return trusted
	}
	return addr.Is4() || globalIPv6.Contains(addr)
}
