// Package wakeid keeps the Windows client identity bound to this account.
// It never receives a KeyWake PIN or Mac login credential.
package wakeid

import (
	"errors"
	"golang.org/x/sys/windows"
	"unsafe"
)

func protect(data []byte, encrypt bool) ([]byte, error) {
	if len(data) == 0 || len(data) > 65536 {
		return nil, errors.New("invalid identity size")
	}
	in := windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
	var out windows.DataBlob
	var err error
	if encrypt {
		err = windows.CryptProtectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	} else {
		err = windows.CryptUnprotectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(out.Data))))
	raw := unsafe.Slice(out.Data, out.Size)
	defer clear(raw)
	return append([]byte(nil), raw...), nil
}

func Seal(pem []byte) ([]byte, error)    { return protect(pem, true) }
func Open(cipher []byte) ([]byte, error) { return protect(cipher, false) }
