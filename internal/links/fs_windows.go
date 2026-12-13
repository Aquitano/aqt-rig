package links

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

// linkable refuses a folder on a network drive, which a junction cannot point to: Windows makes
// one, but nothing can open it.
func linkable(source string) error {
	if !onNetwork(source) {
		return nil
	}
	if info, err := os.Stat(source); err == nil && info.IsDir() {
		return ErrNetworkFolder
	}
	return nil
}

// onNetwork says whether path, or the folder its links lead to, is on a network share.
func onNetwork(path string) bool {
	return networkVolume(path) || networkVolume(Canonical(path))
}

// networkVolume says whether path is spelled as a network share or is on a mapped network drive.
func networkVolume(path string) bool {
	volume := filepath.VolumeName(path)
	for _, prefix := range []string{`\\?\`, `\\.\`} {
		if rest, ok := strings.CutPrefix(volume, prefix); ok {
			if len(rest) >= 4 && strings.EqualFold(rest[:4], `UNC\`) {
				return true
			}
			volume = rest
		}
	}
	if strings.HasPrefix(volume, `\\`) {
		return true
	}
	root, err := windows.UTF16PtrFromString(volume + `\`)
	return err == nil && windows.GetDriveType(root) == windows.DRIVE_REMOTE
}

// makeFolderLink makes a junction, which Windows lets every account make, unlike a symbolic link.
func makeFolderLink(path, source string) error {
	if onNetwork(source) {
		return ErrNetworkFolder
	}
	if err := os.Mkdir(path, 0o750); err != nil {
		return err
	}
	if err := setMountPoint(path, source); err != nil {
		return errors.Join(fmt.Errorf("make junction %s: %w", path, err), os.Remove(path))
	}
	return nil
}

// setMountPoint turns the empty folder at path into a junction to target, an absolute path.
func setMountPoint(path, target string) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(handle) }()
	substitute := utf16.Encode([]rune(`\??\` + target))
	printed := utf16.Encode([]rune(target))
	pathBytes := (len(substitute) + 1 + len(printed) + 1) * 2
	if 16+pathBytes > windows.MAXIMUM_REPARSE_DATA_BUFFER_SIZE {
		return fmt.Errorf("%s: %w", target, errTooLong)
	}
	buffer := binary.LittleEndian.AppendUint32(nil, windows.IO_REPARSE_TAG_MOUNT_POINT)
	for _, field := range []int{8 + pathBytes, 0, 0, len(substitute) * 2, (len(substitute) + 1) * 2, len(printed) * 2} {
		buffer = binary.LittleEndian.AppendUint16(buffer, uint16(field)) //nolint:gosec // The length check above keeps every field under 16 KiB.
	}
	for _, name := range [][]uint16{substitute, printed} {
		for _, unit := range append(name, 0) {
			buffer = binary.LittleEndian.AppendUint16(buffer, unit)
		}
	}
	var returned uint32
	return windows.DeviceIoControl(handle, windows.FSCTL_SET_REPARSE_POINT, &buffer[0], uint32(len(buffer)), nil, 0, &returned, nil) //nolint:gosec // As above.
}

var errTooLong = errors.New("the path is too long for a junction")

// Resolve follows every symbolic link and junction in a path that exists. It asks Windows for the
// final path of an open handle: filepath.EvalSymlinks leaves junctions as they are, and fails on a
// folder above the path that it may not read.
func Resolve(path string) (string, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	handle, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", &os.PathError{Op: "open", Path: path, Err: err}
	}
	defer func() { _ = windows.CloseHandle(handle) }()
	buffer := make([]uint16, windows.MAX_PATH)
	for {
		n, err := windows.GetFinalPathNameByHandle(handle, &buffer[0], uint32(len(buffer)), 0) //nolint:gosec // The buffer is MAX_PATH or the length Windows asked for.
		if err != nil {
			return "", &os.PathError{Op: "resolve", Path: path, Err: err}
		}
		if int(n) < len(buffer) {
			final := windows.UTF16ToString(buffer[:n])
			if rest, ok := strings.CutPrefix(final, `\\?\UNC\`); ok {
				return `\\` + rest, nil
			}
			return strings.TrimPrefix(final, `\\?\`), nil
		}
		buffer = make([]uint16, n)
	}
}

func noPrivilege(err error) bool {
	return errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD)
}
