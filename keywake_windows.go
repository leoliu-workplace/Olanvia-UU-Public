package main

import (
	"crypto/tls"
	"olanvia.local/remote/internal/wakeid"
	"os"
	"path/filepath"
)

func wakeIdentity(dir string) (tls.Certificate, error) {
	cert, err := os.ReadFile(filepath.Join(dir, "client.pem"))
	if err != nil {
		return tls.Certificate{}, err
	}
	protected, err := os.ReadFile(filepath.Join(dir, "client.dpapi"))
	if err != nil {
		return tls.Certificate{}, err
	}
	key, err := wakeid.Open(protected)
	if err != nil {
		return tls.Certificate{}, err
	}
	defer clear(key)
	return tls.X509KeyPair(cert, key)
}
