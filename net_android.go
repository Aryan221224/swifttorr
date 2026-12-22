package main

import (
	"net"

	"github.com/anacrolix/upnp"
	"github.com/wlynxg/anet"
)

// setupMobileNet: since Android 11 an app can't list network interfaces through netlink, which is
// what Go does; anet reads them the way Android allows. Port forwarding needs them.
func setupMobileNet() {
	upnp.Interfaces = anet.Interfaces
	upnp.LocalIPv4 = func(ifi *net.Interface) net.IP {
		addrs, err := anet.InterfaceAddrsByInterface(ifi)
		if err != nil {
			return nil
		}
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok {
				if v4 := n.IP.To4(); v4 != nil && !v4.IsLoopback() && !v4.IsLinkLocalUnicast() {
					return v4
				}
			}
		}
		return nil
	}
}
