package doc

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func leavesOf(t *testing.T, desired string) []Leaf {
	t.Helper()
	v, err := FromJSON([]byte(desired))
	if err != nil {
		t.Fatal(err)
	}
	return Leaves(v)
}

// Git reads back every variable WriteGitconfig writes, with the value it was given: a list as
// one variable set once per item, a subsection with its case, and values that need git's quoting.
func TestGitReadsTheGitconfigWriteGitconfigWrites(t *testing.T) {
	t.Parallel()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not on PATH")
	}
	out, err := WriteGitconfig(leavesOf(t, `{
		"user": {"name": "Me \"Quoted\" Name", "email": "me@example.test"},
		"core": {"autocrlf": false, "editor": "code --wait ; # not a comment", "pager": " spaced ", "empty": "", "path": "C:\\tools\\a\tb\nc"},
		"credential": {"helper": ["", "gh auth"], "none": []},
		"gpg": {"format": "ssh", "ssh": {"allowedSignersFile": "~/.ssh/allowed"}},
		"url": {"git@Example.com:": {"insteadOf": "https://example.com/"}},
		"http": {"timeout": 30}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(file, out, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(git, "config", "--file", file, "--list", "-z")
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	listed, err := cmd.Output()
	if err != nil {
		t.Fatalf("git config --list: %v\n%s", err, out)
	}
	want := []string{
		"user.name\nMe \"Quoted\" Name",
		"user.email\nme@example.test",
		"core.autocrlf\nfalse",
		"core.editor\ncode --wait ; # not a comment",
		"core.pager\n spaced ",
		"core.empty\n",
		"core.path\nC:\\tools\\a\tb\nc",
		"credential.helper\n",
		"credential.helper\ngh auth",
		"gpg.format\nssh",
		"gpg.ssh.allowedsignersfile\n~/.ssh/allowed",
		"url.git@Example.com:.insteadof\nhttps://example.com/",
		"http.timeout\n30",
	}
	if got := strings.Split(strings.TrimSuffix(string(listed), "\x00"), "\x00"); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("git read\n%q\nwant\n%q\nfrom\n%s", got, want, out)
	}
}

// WriteINI writes the keys at the top first and quotes only what npm would not read back as it
// is, such as a leading U+FEFF, which JavaScript trims and Go does not. A section name may hold
// an equals sign, since npm reads a section's name whole.
func TestWriteINIWritesTheShapeOfNpmrc(t *testing.T) {
	t.Parallel()
	out, err := WriteINI(leavesOf(t, `{
		"a=b": {"k": "v"},
		"//registry.npmjs.org/:_authToken": "tok;en",
		"fund": false,
		"[odd": "x",
		"s": {"n": 1, "padded": " p "},
		"update-notifier": "false",
		"bom": "\ufeffv"
	}`))
	if err != nil {
		t.Fatal(err)
	}
	want := "//registry.npmjs.org/:_authToken=\"tok;en\"\nfund=false\n\"[odd\"=x\nupdate-notifier=false\nbom=\"\ufeffv\"\n\n[a=b]\nk=v\n\n[s]\nn=1\npadded=\" p \"\n"
	if string(out) != want {
		t.Errorf("WriteINI =\n%s\nwant\n%s", out, want)
	}
}

// git reads a value only up to a NUL byte, so WriteGitconfig refuses one and names the key, never
// the value, which may come from a secret.
func TestWriteGitconfigRefusesAValueWithANUL(t *testing.T) {
	t.Parallel()
	out, err := WriteGitconfig(leavesOf(t, `{"user": {"signingkey": ["ok", "top\u0000value"]}}`))
	if err == nil || !strings.Contains(err.Error(), "signingkey") || strings.Contains(err.Error(), "top") {
		t.Errorf("WriteGitconfig = %q, %v; want an error that names the key and not the value", out, err)
	}
}

// npm's ini drops a key or a section named __proto__, so WriteINI refuses both.
func TestWriteINIRefusesProto(t *testing.T) {
	t.Parallel()
	for _, desired := range []string{`{"__proto__": "v"}`, `{"__proto__": {"k": "v"}}`} {
		if out, err := WriteINI(leavesOf(t, desired)); err == nil {
			t.Errorf("WriteINI(%s) = %q; want an error", desired, out)
		}
	}
}

// FuzzWriteGitconfig writes any object Check takes as a git config file, and git reads back every
// variable with the value it was given, a list once per item.
func FuzzWriteGitconfig(f *testing.F) {
	git, err := exec.LookPath("git")
	if err != nil {
		f.Skip("git is not on PATH")
	}
	f.Add(`{"user": {"name": "Me \"Q\" Name"}, "core": {"editor": "code ; # x", "pager": " p ", "empty": "", "path": "C:\\a\tb\nc"}}`)
	f.Add(`{"credential": {"helper": ["", "gh auth"]}, "url": {"git@Example.com:": {"insteadOf": "https://e/"}}, "http": {"timeout": 30, "on": true}}`)
	f.Add(`{"url": {"https://example.test.": {"insteadOf": "https://e/"}}}`)
	dir := f.TempDir()
	f.Fuzz(func(t *testing.T, desired string) {
		want, err := FromJSON([]byte(desired))
		if err != nil || want.Kind != Object || Check(Gitconfig, want) != nil {
			return
		}
		out, err := WriteGitconfig(Leaves(want))
		if err != nil {
			return
		}
		expected := map[string][]string{}
		for _, l := range Leaves(want) {
			names := []string{strings.ToLower(l.Path[0])}
			if len(l.Path) > 2 {
				names = append(names, strings.Join(l.Path[1:len(l.Path)-1], "."))
			}
			key := strings.Join(append(names, strings.ToLower(l.Path[len(l.Path)-1])), ".")
			v := InFormat(Gitconfig, l.Value)
			switch {
			case v == nil:
			case v.Kind == Array:
				for _, item := range v.Items {
					expected[key] = append(expected[key], InFormat(Gitconfig, item).Text)
				}
			default:
				expected[key] = append(expected[key], v.Text)
			}
		}
		file := filepath.Join(dir, "config")
		if err := os.WriteFile(file, out, 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(git, "config", "--file", file, "--list", "-z")
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
		listed, err := cmd.Output()
		if err != nil {
			t.Fatalf("git config --list: %v\n%q", err, out)
		}
		got := map[string][]string{}
		for entry := range strings.SplitSeq(strings.TrimSuffix(string(listed), "\x00"), "\x00") {
			if entry == "" {
				continue
			}
			key, value, _ := strings.Cut(entry, "\n")
			got[key] = append(got[key], value)
		}
		if fmt.Sprintf("%q", got) != fmt.Sprintf("%q", expected) {
			t.Fatalf("git read\n%q\nwant\n%q\nfrom\n%q", got, expected, out)
		}
	})
}
