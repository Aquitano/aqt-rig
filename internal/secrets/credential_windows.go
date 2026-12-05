package secrets

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

func blob(data []byte) *windows.DataBlob {
	return &windows.DataBlob{Size: uint32(len(data)), Data: unsafe.SliceData(data)} //nolint:gosec // DPAPI reads exactly the length passed in the blob.
}

func protectToken(token string) ([]byte, error) {
	var protected windows.DataBlob
	if err := windows.CryptProtectData(blob([]byte(token)), nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &protected); err != nil {
		return nil, fmt.Errorf("protect the 1Password credential with Windows DPAPI: %w", err)
	}
	return takeBlob(protected), nil
}

func unprotectToken(data []byte) (string, error) {
	var plain windows.DataBlob
	if err := windows.CryptUnprotectData(blob(data), nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &plain); err != nil {
		return "", fmt.Errorf("unprotect the 1Password credential with Windows DPAPI: %w", err)
	}
	return string(takeBlob(plain)), nil
}

func takeBlob(data windows.DataBlob) []byte {
	defer func() { _, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(data.Data))) }() //nolint:gosec // DPAPI allocates this pointer with LocalAlloc.
	return append([]byte(nil), unsafe.Slice(data.Data, data.Size)...)                      //nolint:gosec // DPAPI returns this pointer and its length together.
}
