package main

import (
	"errors"
	"net"
	"testing"

	"github.com/pion/transport/v5"
)

func TestBoundICEExposesOnlyTheBoundAddress(t *testing.T) {
	ip := net.ParseIP("100.64.0.7")
	nic := &net.Interface{Index: 4, Flags: net.FlagUp, Name: "Tailscale"}
	addrs := []net.Addr{
		&net.IPNet{IP: net.ParseIP("192.168.1.5"), Mask: net.CIDRMask(24, 32)},
		&net.IPNet{IP: ip.To4(), Mask: net.CIDRMask(32, 32)},
		&net.IPNet{IP: net.ParseIP("100.64.0.77"), Mask: net.CIDRMask(32, 32)},
	}
	n := boundInterface(ip, nic, addrs)
	if n == nil {
		t.Fatal("valid binding rejected")
	}
	var network transport.Net = n
	ifaces, err := network.Interfaces()
	if err != nil || len(ifaces) != 1 {
		t.Fatal("unexpected interface set")
	}
	got, err := ifaces[0].Addrs()
	if err != nil || len(got) != 1 || got[0] != addrs[1] {
		t.Fatal("unexpected address set")
	}
	if x, err := network.InterfaceByName("Tailscale"); err != nil || x != ifaces[0] {
		t.Fatal("lost adapter name")
	}
	if x, err := network.InterfaceByIndex(4); err != nil || x != ifaces[0] {
		t.Fatal("lost adapter index")
	}
	if _, err = network.InterfaceByIndex(3); !errors.Is(err, transport.ErrInterfaceNotFound) {
		t.Fatal("unrelated adapter exposed")
	}
	if _, err = network.InterfaceByName("Wi-Fi"); !errors.Is(err, transport.ErrInterfaceNotFound) {
		t.Fatal("unrelated network exposed")
	}
	if boundInterface(nil, nic, addrs) != nil || boundInterface(ip, nic, nil) != nil ||
		boundInterface(ip, nil, addrs) != nil || boundInterface(net.ParseIP("192.168.1.5"), nic, addrs) != nil ||
		boundInterface(net.ParseIP("100.64.0.8"), nic, addrs) != nil {
		t.Fatal("unverified address accepted")
	}
	for _, flags := range []net.Flags{0, net.FlagUp | net.FlagLoopback} {
		nic.Flags = flags
		if boundInterface(ip, nic, addrs) != nil {
			t.Fatal("inactive or loopback adapter accepted")
		}
	}
	// Session one's snapshot must not follow later changes to the adapter.
	if ifaces[0].Flags != net.FlagUp {
		t.Fatal("adapter changed in an existing session")
	}
}
