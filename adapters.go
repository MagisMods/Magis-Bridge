package main

import (
	"net"
	"strings"

	"github.com/pion/ice/v4"
)

// usableAdapters lists real network adapters with their own address, such as
// Ethernet and Wi-Fi. Virtual and VPN adapters share a physical one.
var usableAdapters = func() []string {
	list, e := net.Interfaces()
	if e != nil {
		return nil
	}
	var out []string
	for _, i := range list {
		low := strings.ToLower(i.Name)
		skip := i.Flags&net.FlagUp == 0 || i.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0
		for _, v := range []string{"vethernet", "virtual", "vmware", "vbox", "docker", "wsl", "tailscale", "zerotier", "hamachi", "loopback", "bluetooth", "vpn", "tap", "tun", "wintun"} {
			skip = skip || strings.Contains(low, v)
		}
		if skip {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && n.IP.IsGlobalUnicast() && !n.IP.IsLinkLocalUnicast() {
				out = append(out, i.Name)
				break
			}
		}
	}
	return out
}

// adapterOf names the adapter that a connection ended up using.
func adapterOf(a *ice.Agent) string {
	if a == nil {
		return ""
	}
	p, e := a.GetSelectedCandidatePair()
	if e != nil || p == nil {
		return ""
	}
	ip := p.Local.Address()
	if r := p.Local.RelatedAddress(); r != nil && r.Address != "" {
		ip = r.Address
	}
	return adapterByIP(ip)
}

var adapterByIP = func(ip string) string {
	list, _ := net.Interfaces()
	for _, i := range list {
		addrs, _ := i.Addrs()
		for _, x := range addrs {
			if n, ok := x.(*net.IPNet); ok && n.IP.String() == ip {
				return i.Name
			}
		}
	}
	return ""
}

// laneAdapter spreads added lanes over the adapters used least so far.
func laneAdapter(used []string) string {
	if !currentSettings().Multipath {
		return ""
	}
	list := usableAdapters()
	if len(list) < 2 {
		return ""
	}
	best, fewest := "", 1<<30
	for _, name := range list {
		n := 0
		for _, u := range used {
			if u == name {
				n++
			}
		}
		if n < fewest {
			best, fewest = name, n
		}
	}
	return best
}
