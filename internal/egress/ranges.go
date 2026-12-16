package egress

import (
	"net/netip"
	"slices"
)

// SharedRanges lists non-public IPv4 blocks (including 0.0.0.0/8) that neither IsPrivate nor smokescreen's private list covers.
var SharedRanges = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("198.18.0.0/15"),
}

var (
	nat64Prefix = netip.MustParsePrefix("64:ff9b::/96")
	sixToFour   = netip.MustParsePrefix("2002::/16")

	// embeddedDeny4 are the IPv4 blocks refused when carried inside a NAT64 or 6to4 address.
	embeddedDeny4 = append([]netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("127.0.0.0/8"),
		netip.MustParsePrefix("169.254.0.0/16"),
		netip.MustParsePrefix("172.16.0.0/12"),
		netip.MustParsePrefix("192.168.0.0/16"),
	}, SharedRanges...)
)

// IsSharedRange reports whether ip is inside a block of SharedRanges.
func IsSharedRange(ip netip.Addr) bool {
	ip = ip.Unmap()
	return slices.ContainsFunc(SharedRanges, func(p netip.Prefix) bool { return p.Contains(ip) })
}

// EmbeddedIPv4 extracts the IPv4 address carried by a NAT64 (64:ff9b::/96) or 6to4 (2002::/16) address.
func EmbeddedIPv4(ip netip.Addr) (netip.Addr, bool) {
	if !ip.Is6() || ip.Is4In6() {
		return netip.Addr{}, false
	}
	b := ip.As16()
	switch {
	case nat64Prefix.Contains(ip):
		return netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]}), true
	case sixToFour.Contains(ip):
		return netip.AddrFrom4([4]byte{b[2], b[3], b[4], b[5]}), true
	}
	return netip.Addr{}, false
}

// DenyRanges returns the CIDRs smokescreen refuses for roles that may reach any public host.
func DenyRanges() []string {
	out := make([]string, 0, len(SharedRanges)+2*len(embeddedDeny4))
	for _, p := range SharedRanges {
		out = append(out, p.String())
	}
	for _, p := range embeddedDeny4 {
		out = append(out, embedPrefix(nat64Prefix.Addr().As16(), 12, 96, p), embedPrefix(sixToFour.Addr().As16(), 2, 16, p))
	}
	return out
}

// embedPrefix places an IPv4 prefix at byte offset off of a 16-byte base whose fixed prefix is baseBits long.
func embedPrefix(base [16]byte, off, baseBits int, v4 netip.Prefix) string {
	a := v4.Addr().As4()
	copy(base[off:], a[:])
	return netip.PrefixFrom(netip.AddrFrom16(base), baseBits+v4.Bits()).String()
}
