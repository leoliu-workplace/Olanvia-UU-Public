//go:build !windows && !darwin

package main

import "github.com/pion/webrtc/v4"

func allowPanelCursor(Request, Panel) bool             { return false }
func (*Session) followPanelCursor(*webrtc.DataChannel) {}
