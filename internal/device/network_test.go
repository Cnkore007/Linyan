package device

import (
	"net"
	"testing"
)

func TestNetworkAddress(t *testing.T) {
	for ip, want := range map[string]bool{"127.0.0.1": false, "::1": false, "169.254.11.1": false, "fe80::1": false, "192.168.1.10": true, "fd01::2": true} {
		if hasNetworkAddress([]net.Addr{&net.IPNet{IP: net.ParseIP(ip)}}) != want {
			t.Errorf("unexpected link state for %s", ip)
		}
	}
}
