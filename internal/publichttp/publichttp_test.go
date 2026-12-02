package publichttp

import (
	"net/netip"
	"testing"
)

func TestIsPublicKeepsLocalAndSpecialRangesOut(t *testing.T) {
	t.Parallel()
	for addr, want := range map[string]bool{
		"8.8.8.8": true, "2001:4860:4860::8888": true, "::ffff:8.8.8.8": true,
		"127.0.0.1": false, "::1": false, "10.0.0.1": false, "192.168.1.1": false, "169.254.1.1": false,
		"100.64.0.1": false, "fd00::1": false, "fe80::1": false, "0.0.0.0": false, "64:ff9b::808:808": false,
	} {
		if got := IsPublic(netip.MustParseAddr(addr)); got != want {
			t.Errorf("IsPublic(%s) = %v, want %v", addr, got, want)
		}
	}
}
