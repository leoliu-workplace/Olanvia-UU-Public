package main

import (
	"net"
	"net/netip"

	"github.com/pion/transport/v5"
	"github.com/pion/transport/v5/stdnet"
	"github.com/pion/webrtc/v4"
)

// Only the already-bound UDP socket can be used for ICE. On Windows each
// Interface.Addrs call otherwise walks every adapter, once per interface.
// Keep real stdnet socket operations but give each session a fresh, verified
// view of that single address. No shared snapshots survive a network change.
type boundICENet struct {
	stdnet.Net
	nic *transport.Interface
}

func (n *boundICENet) Interfaces() ([]*transport.Interface, error) {
	return []*transport.Interface{n.nic}, nil
}
func (n *boundICENet) InterfaceByName(name string) (*transport.Interface, error) {
	if name == n.nic.Name {
		return n.nic, nil
	}
	return nil, transport.ErrInterfaceNotFound
}
func (n *boundICENet) InterfaceByIndex(idx int) (*transport.Interface, error) {
	if idx == n.nic.Index {
		return n.nic, nil
	}
	return nil, transport.ErrInterfaceNotFound
}

func boundInterface(ip net.IP, nic *net.Interface, addrs []net.Addr) *boundICENet {
	a, ok := netip.AddrFromSlice(ip)
	if !ok || !tailIPv4.Contains(a.Unmap()) || nic == nil || nic.Index <= 0 ||
		nic.Flags&net.FlagUp == 0 || nic.Flags&net.FlagLoopback != 0 {
		return nil
	}
	for _, addr := range addrs {
		if v, ok := addr.(*net.IPNet); ok && v != nil && v.IP.Equal(ip) {
			iface := transport.NewInterface(*nic)
			iface.AddAddress(v)
			return &boundICENet{nic: iface}
		}
	}
	return nil
}

func configureBoundICE(se *webrtc.SettingEngine, conn *net.UDPConn, ip net.IP) {
	local, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok || ip.To4() == nil || ip.IsUnspecified() || !local.IP.Equal(ip) {
		return
	}
	se.SetIPFilter(ip.Equal)
	// Unavailable or changing adapters use Pion's normal discovery with
	// the same IP filter. Never invent a candidate or bind a wildcard.
	if n := platformICE(ip); n != nil {
		se.SetNet(n)
	}
}
