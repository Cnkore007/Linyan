package device

import "net"

// NetworkAvailable checks local link state without sending any traffic or
// exposing addresses. A working link does not guarantee Internet access.
func NetworkAvailable() bool {
	links, err := net.Interfaces()
	if err != nil {
		return false
	}
	for _, link := range links {
		if link.Flags&(net.FlagUp|net.FlagRunning|net.FlagLoopback) != net.FlagUp|net.FlagRunning {
			continue
		}
		addresses, err := link.Addrs()
		if err == nil && hasNetworkAddress(addresses) {
			return true
		}
	}
	return false
}

func hasNetworkAddress(addresses []net.Addr) bool {
	for _, addr := range addresses {
		if network, ok := addr.(*net.IPNet); ok && network.IP.IsGlobalUnicast() {
			return true
		}
	}
	return false
}
