package main

import (
	"net"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Use one read-only IPv4 table query and fetch just the owning interface.
// Looking up every adapter's addresses separately is slow on Windows VPN hosts.
func platformICE(ip net.IP) *boundICENet {
	if ip.To4() == nil || ip.IsLoopback() || ip.IsUnspecified() {
		return nil
	}
	var table *windows.MibUnicastIpAddressTable
	if windows.GetUnicastIpAddressTable(windows.AF_INET, &table) != nil || table == nil {
		return nil
	}
	defer windows.FreeMibTable(unsafe.Pointer(table))
	// The Windows API returns NumEntries contiguous rows. Copy the address
	// out of the SOCKADDR_INET union before the table is released.
	rows := unsafe.Slice(&table.Table[0], table.NumEntries)
	for i := range rows {
		r := &rows[i]
		if r.Address.Family != windows.AF_INET || r.DadState != windows.IpDadStatePreferred ||
			r.OnLinkPrefixLength > 32 || r.InterfaceIndex == 0 || r.InterfaceLuid == 0 {
			continue
		}
		v4 := (*windows.RawSockaddrInet4)(unsafe.Pointer(&r.Address)).Addr
		if !ip.Equal(net.IP(v4[:])) {
			continue
		}
		adapter := windows.MibIfRow2{InterfaceLuid: r.InterfaceLuid}
		if windows.GetIfEntry2Ex(windows.MibIfEntryNormalWithoutStatistics, &adapter) != nil ||
			adapter.InterfaceIndex != r.InterfaceIndex || adapter.OperStatus != windows.IfOperStatusUp ||
			adapter.Type == windows.IF_TYPE_SOFTWARE_LOOPBACK {
			return nil
		}
		nic := net.Interface{Index: int(adapter.InterfaceIndex), MTU: int(adapter.Mtu),
			Name: windows.UTF16ToString(adapter.Alias[:]), Flags: net.FlagUp | net.FlagRunning}
		if nic.Name == "" {
			return nil
		}
		addr := &net.IPNet{IP: net.IP(v4[:]), Mask: net.CIDRMask(int(r.OnLinkPrefixLength), 32)}
		return boundInterface(ip, &nic, []net.Addr{addr})
	}
	return nil
}
