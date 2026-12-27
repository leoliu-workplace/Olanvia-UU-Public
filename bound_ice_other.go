//go:build !windows

package main

import "net"

// Other platforms use Pion's native interface discovery.
func platformICE(net.IP) *boundICENet { return nil }
