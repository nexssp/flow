package netguard

import (
	"context"
	"net"
	"net/netip"
	"strings"
)

// HostIsInternal reports whether a host name or address points to a local,
// private, link-local, or otherwise non-global destination.
func HostIsInternal(ctx context.Context, host string) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return true
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return AddrIsInternal(ip)
	}
	addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(addresses) == 0 {
		return true
	}
	for _, address := range addresses {
		ip, ok := netip.AddrFromSlice(address.IP)
		if !ok || AddrIsInternal(ip) {
			return true
		}
	}
	return false
}

// AddrIsInternal applies the shared global-unicast/private address rule.
func AddrIsInternal(ip netip.Addr) bool {
	ip = ip.Unmap()
	return !ip.IsGlobalUnicast() || ip.IsPrivate()
}
