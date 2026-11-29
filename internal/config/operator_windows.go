package config

import (
	"errors"
	"io/fs"
	"unsafe"

	"golang.org/x/sys/windows"
)

func operatorSessionModeAllowed(_ fs.FileMode) bool {
	// Windows synthesizes Unix permission bits. DPAPI protects the session for the current user.
	return true
}

func protectOperatorSession(plaintext []byte) ([]byte, error) {
	input := windows.DataBlob{Size: uint32(len(plaintext)), Data: unsafe.SliceData(plaintext)}
	var output windows.DataBlob
	err := windows.CryptProtectData(&input, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &output)
	return copyProtectedSession(output, err)
}

func unprotectOperatorSession(stored []byte) ([]byte, error) {
	input := windows.DataBlob{Size: uint32(len(stored)), Data: unsafe.SliceData(stored)}
	var output windows.DataBlob
	err := windows.CryptUnprotectData(&input, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &output)
	return copyProtectedSession(output, err)
}

func copyProtectedSession(output windows.DataBlob, err error) ([]byte, error) {
	if err != nil {
		return nil, err
	}
	if output.Data == nil {
		return nil, errors.New("Windows credential protection returned no data")
	}
	defer windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(output.Data))))
	return append([]byte(nil), unsafe.Slice(output.Data, output.Size)...), nil
}
