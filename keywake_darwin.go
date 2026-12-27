package main

import (
	"crypto/tls"
	"errors"
)

// The Mac user agent starts only after the local user logs in.
func wakeIdentity(string) (tls.Certificate, error) {
	return tls.Certificate{}, errors.New("use the paired Windows entry")
}
