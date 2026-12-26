package state

import (
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var errNotKept = errors.New("it is not kept")

// createTemp creates the temporary file for a new version of path. Nobody can open it who may not open
// the file that is there now, from the moment it is created. keep has to run once the content is written.
func createTemp(path string) (temp *os.File, keep func() error, err error) {
	old, err := os.OpenFile(path, os.O_RDONLY|windows.O_FILE_FLAG_OPEN_REPARSE_POINT, 0)
	switch {
	case err == nil:
		defer func() { _ = old.Close() }()
	case !errors.Is(err, fs.ErrNotExist):
		return nil, nil, fmt.Errorf("read who may open the file: %w", err)
	}
	for {
		name := filepath.Join(filepath.Dir(path), tempPrefix+strconv.FormatUint(rand.Uint64(), 36)) //nolint:gosec // The name only has to be free.
		temp, keep, err = CreateLike(name, old)
		if !errors.Is(err, fs.ErrExist) {
			return temp, keep, err
		}
	}
}

// CreateLike creates the file at path so that those can open it who may open like. A folder can let in
// more people, and its new files get that. keep has to run once the content is written: it says
// again whether the file takes entries from its folder, and fails when the access list is not that of
// like then. Without like, or for a link or a folder, the file gets what its folder gives.
func CreateLike(path string, like *os.File) (file *os.File, keep func() error, err error) {
	list, err := accessList(like)
	if err != nil {
		return nil, nil, fmt.Errorf("read who may open the file: %w", err)
	}
	attributes := windows.SecurityAttributes{SecurityDescriptor: list}
	attributes.Length = uint32(unsafe.Sizeof(attributes))
	access := uint32(windows.GENERIC_READ | windows.GENERIC_WRITE)
	keep = func() error { return nil }
	if list != nil {
		control, _, err := list.Control()
		if err != nil {
			return nil, nil, err
		}
		if err := list.SetControl(windows.SE_DACL_PROTECTED, windows.SE_DACL_PROTECTED); err != nil {
			return nil, nil, err
		}
		access |= windows.WRITE_DAC
		keep = func() error {
			if err := keepList(file, list, control); err != nil {
				return fmt.Errorf("keep who may open the file: %w", err)
			}
			return nil
		}
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, nil, err
	}
	handle, err := windows.CreateFile(name, access, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, &attributes, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, nil, &os.PathError{Op: "create", Path: path, Err: err}
	}
	file = os.NewFile(uintptr(handle), path)
	return file, keep, nil
}

// accessList is the access list of a file, in a security descriptor that holds nothing else, or nil when
// there is none to keep: for a link, a folder or a file that everyone may do everything with.
func accessList(file *os.File) (*windows.SECURITY_DESCRIPTOR, error) {
	if file == nil {
		return nil, nil
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, err
	}
	list, err := windows.GetSecurityInfo(windows.Handle(file.Fd()), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return nil, err
	}
	entries, _, err := list.DACL()
	if errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) || err == nil && entries == nil {
		return nil, nil
	}
	return list, err
}

// keepList gives a file exactly a list, whose control bits were control when it was read.
func keepList(file *os.File, list *windows.SECURITY_DESCRIPTOR, control windows.SECURITY_DESCRIPTOR_CONTROL) error {
	bits := control & windows.SE_DACL_PROTECTED
	// Windows keeps the mark of an inherited list only for one that asks for it.
	if control&windows.SE_DACL_AUTO_INHERITED != 0 {
		bits |= windows.SE_DACL_AUTO_INHERIT_REQ
	}
	if err := list.SetControl(windows.SE_DACL_PROTECTED|windows.SE_DACL_AUTO_INHERIT_REQ, bits); err != nil {
		return err
	}
	if err := windows.SetKernelObjectSecurity(windows.Handle(file.Fd()), windows.DACL_SECURITY_INFORMATION, list); err != nil {
		return err
	}
	kept, err := accessList(file)
	if err != nil {
		return err
	}
	if kept == nil {
		return errNotKept
	}
	now, _, err := kept.Control()
	if err != nil {
		return err
	}
	_, want, _ := strings.Cut(list.String(), "(")
	_, has, isRead := strings.Cut(kept.String(), "(")
	if !isRead || has != want || now&windows.SE_DACL_PROTECTED != control&windows.SE_DACL_PROTECTED {
		return errNotKept
	}
	return nil
}
