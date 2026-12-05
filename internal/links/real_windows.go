package links

import (
	"strings"

	"golang.org/x/sys/windows"
)

// realPath asks Windows for the final path of an open handle, which needs no access to the
// folders above it, where filepath.EvalSymlinks reads each of them and fails on one it may not.
func realPath(abs string) (string, error) {
	name, err := windows.UTF16PtrFromString(abs)
	if err != nil {
		return "", err
	}
	handle, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", err
	}
	defer func() { _ = windows.CloseHandle(handle) }()
	size := uint32(windows.MAX_PATH)
	buf := make([]uint16, size)
	for {
		n, err := windows.GetFinalPathNameByHandle(handle, &buf[0], size, 0)
		if err != nil {
			return "", err
		}
		if n < size {
			buf = buf[:n]
			break
		}
		size = n
		buf = make([]uint16, size)
	}
	final := windows.UTF16ToString(buf)
	if rest, ok := strings.CutPrefix(final, `\\?\UNC\`); ok {
		return `\\` + rest, nil
	}
	return strings.TrimPrefix(final, `\\?\`), nil
}
