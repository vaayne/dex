// Package publichttp dials only public unicast addresses. MCP OAuth discovery and plugin
// fetches use it for destinations that a third party chooses.
package publichttp

import (
	"context"
	"errors"
	"net"
	"net/netip"
)

// ErrNotPublic means that the host has no public address.
var ErrNotPublic = errors.New("the destination has no public address")

var nonPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"), netip.MustParsePrefix("2002::/16"),
}

// IsPublic reports whether ip is a global unicast address outside private and special ranges.
func IsPublic(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	for _, prefix := range nonPublic {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

// DialContext resolves the host and dials its public addresses in order. It checks the
// address that the socket uses, not a separate DNS answer before the dial.
func DialContext(dial *net.Dialer) func(ctx context.Context, network, address string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
		err = ErrNotPublic
		for _, ip := range ips {
			if !IsPublic(ip) {
				continue
			}
			conn, dialErr := dial.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
			if dialErr == nil {
				return conn, nil
			}
			err = dialErr
		}
		return nil, err
	}
}
