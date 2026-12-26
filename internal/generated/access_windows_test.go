package generated

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/Aquitano/aqt-rig/internal/state"
)

// setAccess sets just this list, without the entries that the folder would add.
func setAccess(t *testing.T, path, list string) {
	t.Helper()
	descriptor, err := windows.SecurityDescriptorFromString(list)
	if err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.WRITE_DAC, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	err = windows.SetKernelObjectSecurity(handle, windows.DACL_SECURITY_INFORMATION, descriptor)
	if err := errors.Join(err, windows.CloseHandle(handle)); err != nil {
		t.Fatal(err)
	}
}

func accessOf(t *testing.T, path string) string {
	t.Helper()
	descriptor, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	return descriptor.String()
}

// The folder lets everyone read what is new in it, and the file does not.
func TestANewVersionAndACopyLetInNobodyElse(t *testing.T) {
	t.Parallel()
	const everyone = ";WD)"
	for _, list := range []string{
		"D:P(A;;FA;;;AU)",
		// It takes entries from a folder, and has none of this one, as after a move.
		"D:ARAI(A;;FR;;;BU)(A;ID;FA;;;AU)",
	} {
		folder := t.TempDir()
		setAccess(t, folder, "D:P(A;OICI;FA;;;AU)(A;OICI;FR;;;WD)")
		path := filepath.Join(folder, "settings.json")
		if err := os.WriteFile(path, []byte("mine"), 0o600); err != nil {
			t.Fatal(err)
		}
		inherited := accessOf(t, path)
		if !strings.Contains(inherited, everyone) {
			t.Fatalf("the folder gives %s", inherited)
		}
		setAccess(t, path, list)
		want := accessOf(t, path)
		if strings.Contains(want, everyone) || !strings.Contains(want, "(A;") {
			t.Fatalf("the file has %s", want)
		}

		copied, err := keepCopy(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := accessOf(t, copied); got != want {
			t.Errorf("the copy has %s, want %s", got, want)
		}
		staged := func() error {
			names, err := filepath.Glob(filepath.Join(folder, ".aqt-rig-tmp-*"))
			if err != nil || len(names) != 1 {
				t.Fatalf("staged %q: %v", names, err)
			}
			if got := accessOf(t, names[0]); got != want {
				t.Errorf("before it has the name, the new version has %s, want %s", got, want)
			}
			return nil
		}
		if err := state.ReplaceFile(path, []byte("new"), staged); err != nil {
			t.Fatal(err)
		}
		if got := accessOf(t, path); got != want {
			t.Errorf("the new version has %s, want %s", got, want)
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != "new" {
			t.Errorf("the file holds %q: %v", data, err)
		}

		created := filepath.Join(folder, "new.json")
		if err := state.WriteFile(created, []byte("new")); err != nil {
			t.Fatal(err)
		}
		if got := accessOf(t, created); got != inherited {
			t.Errorf("a new file has %s, want %s", got, inherited)
		}
	}
}
