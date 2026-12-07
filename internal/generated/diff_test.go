package generated_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/doc"
	"github.com/Aquitano/aqt-rig/internal/engine"
	"github.com/Aquitano/aqt-rig/internal/generated"
	"github.com/Aquitano/aqt-rig/internal/state"
)

func TestCompareReportsEveryKindWithoutWriting(t *testing.T) {
	repo, home := t.TempDir(), t.TempDir()
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var files []generated.File
	for _, f := range []struct {
		name string
		doc  config.Value
		live string
	}{
		{"same", config.Text("same\n"), "same\n"},
		{"tmux.conf", config.Text("line one\nline two\n"), "line one\nedited by an app\n"},
		{"bunfig.toml", config.Text("same\n"), ""},
		{"waiting", fmtOf(ref(config.RefVar, "token"), config.Text("\n")), "whatever\n"},
		{"npmrc", fmtOf(config.Text("token="), ref(config.RefSecret, "npm_auth_token"), config.Text("\n")), "token=old-token\n"},
	} {
		if f.live != "" {
			write(filepath.Join(home, "."+f.name), f.live)
		}
		files = append(files, textFile("~/."+f.name, f.doc))
	}
	env := generated.Env{Repo: repo, Home: home, Store: state.Open(home), Known: config.Known{Values: map[string]string{"npm_auth_token": "new-token"}, Sensitive: []string{"npm_auth_token"}}}
	got := map[string]generated.Comparison{}
	for _, c := range generated.Compare(env, files, []string{"new-token"}) {
		got[strings.TrimPrefix(c.Target, "~/.")] = c
	}
	want := map[string]generated.Difference{
		"same": generated.Same, "tmux.conf": generated.Differs, "bunfig.toml": generated.NotGenerated,
		"waiting": generated.WaitsForValues, "npmrc": generated.Differs,
	}
	for name, difference := range want {
		if got[name].Difference != difference {
			t.Errorf("%s: %v, want %v", name, got[name].Difference, difference)
		}
	}
	diff := got["tmux.conf"].Diff
	if !strings.Contains(diff, "-edited by an app") || !strings.Contains(diff, "+line two") {
		t.Errorf("diff = %q", diff)
	}
	if npmrc := got["npmrc"]; !npmrc.Hidden || npmrc.Diff != "" {
		t.Errorf("a file with a secret showed its diff: %+v", npmrc)
	}
	if _, err := os.Stat(filepath.Join(home, ".bunfig.toml")); err == nil {
		t.Error("compare wrote a file")
	}
}

func TestASecretRemovedFromThePartsAndValuesStaysHidden(t *testing.T) {
	repo, home := t.TempDir(), t.TempDir()
	files := []generated.File{textFile("~/.settings", fmtOf(ref(config.RefSecret, "service_token"), config.Text("\n")))}
	env := generated.Env{Repo: repo, Home: home, Store: state.Open(home), Known: config.Known{Values: map[string]string{"service_token": "fixture-old-token"}, Sensitive: []string{"service_token"}}}
	generated.Apply(env, files)
	files = []generated.File{textFile("~/.settings", config.Text("token is no longer needed\n"))}
	env.Known = config.Known{}
	if c := generated.Compare(env, files, nil)[0]; !c.Hidden || strings.Contains(c.Diff, "fixture-old-token") {
		t.Errorf("comparison = %+v", c)
	}
}

func TestAFileThatKeepsAnOldSecretKeepsItHidden(t *testing.T) {
	repo, home := t.TempDir(), t.TempDir()
	live := filepath.Join(home, ".settings.json")
	withToken, _ := config.ParseValue([]byte(`{"token": {"$rig": {"secret": "service_token"}}, "theme": "light"}`))
	dark, _ := config.ParseValue([]byte(`{"theme": "dark"}`))
	env := generated.Env{Repo: repo, Home: home, Store: state.Open(home), Known: config.Known{Values: map[string]string{"service_token": "fixture-old-token"}, Sensitive: []string{"service_token"}}}
	generated.Apply(env, []generated.File{jsonFile("~/.settings.json", withToken)})
	if err := os.WriteFile(live, []byte(`{"token": "Bearer fixture-old-token", "theme": "light"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	files := []generated.File{jsonFile("~/.settings.json", dark)}
	env.Known = config.Known{}
	if o := generated.Apply(env, files)[0]; o.State != generated.Updated || o.Err != nil {
		t.Fatalf("outcome = %+v", o)
	}
	if err := os.WriteFile(live, []byte(`{"token": "Bearer fixture-old-token", "theme": "blue"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	c := generated.Compare(env, files, nil)[0]
	if c.Difference != generated.Differs || len(c.Leaves) == 0 {
		t.Fatalf("comparison = %+v", c)
	}
	for _, leaf := range c.Leaves {
		if !leaf.Hidden {
			t.Errorf("%s may be shown beside records that held a secret", leaf.Path)
		}
	}
}

// apply skips a file no part of which holds here, so it is no difference either.
func TestAFileNoPartOfWhichHoldsIsNoDifference(t *testing.T) {
	home := t.TempDir()
	file := textFile("~/.signing", config.Text("[gpg]\n  format = ssh\n"))
	file.Parts[0].When = []config.Condition{{Ref: config.Ref{Kind: config.RefVar, Name: "GIT_SIGNING_FORMAT"}, Is: config.Text("ssh")}}
	env := generated.Env{Repo: t.TempDir(), Home: home, Store: state.Open(home), Known: config.Known{Unset: []string{"GIT_SIGNING_FORMAT"}}}
	if got := generated.Compare(env, []generated.File{file}, nil); got[0].Difference != generated.Same {
		t.Errorf("difference %v, want none", got[0].Difference)
	}
}

// A secret that holds a newline, a quote and a backslash is escaped in JSON text, so it is looked
// for in the decoded strings of each value, inside a list too.
func TestALeafThatHoldsASecretInAListIsHidden(t *testing.T) {
	secret := "line one\nse\"cret\\x"
	for _, f := range []struct {
		format     config.FileFormat
		live, want string
	}{
		{config.JSONFile, `{"tokens": ["a", "line one\nse\"cret\\x"]}`, `{"tokens": ["public"]}`},
		{config.TOMLFile, `tokens = ["a", "line one\nse\"cret\\x"]` + "\n", `{"tokens": ["public"]}`},
	} {
		home := t.TempDir()
		if err := os.WriteFile(filepath.Join(home, ".tool"), []byte(f.live), 0o600); err != nil {
			t.Fatal(err)
		}
		want, err := config.ParseValue([]byte(f.want))
		if err != nil {
			t.Fatal(err)
		}
		env := generated.Env{Repo: t.TempDir(), Home: home, Store: state.Open(home)}
		c := generated.Compare(env, []generated.File{fileOf("~/.tool", f.format, []config.Value{want})}, []string{secret})[0]
		if c.Err != nil || len(c.Leaves) == 0 {
			t.Fatalf("%s: comparison = %+v", f.format, c)
		}
		for _, leaf := range c.Leaves {
			if !leaf.Hidden {
				t.Errorf("%s: %s holds a secret and may be shown", f.format, leaf.Path)
			}
		}
	}
}

func TestALeafWhoseWholeTextAsDiffPrintsItIsASecretIsHidden(t *testing.T) {
	list, err := doc.FromJSON([]byte(`["a", "b"]`))
	if err != nil {
		t.Fatal(err)
	}
	printed, err := list.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ".tool"), []byte(`{"tokens": ["a", "b"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	want, err := config.ParseValue([]byte(`{"tokens": ["public"]}`))
	if err != nil {
		t.Fatal(err)
	}
	env := generated.Env{Repo: t.TempDir(), Home: home, Store: state.Open(home)}
	c := generated.Compare(env, []generated.File{fileOf("~/.tool", config.JSONFile, []config.Value{want})}, []string{string(printed)})[0]
	if c.Err != nil || len(c.Leaves) != 1 || !c.Leaves[0].Hidden {
		t.Errorf("comparison = %+v", c)
	}
}

// diff and apply decide a file written key by key the same way, so diff never says that apply
// would write a file it cannot write, with a live file and without one.
func TestDiffAndApplyAgreeOnAFileApplyCannotWrite(t *testing.T) {
	part, err := config.ParseValue([]byte(`{"a=b": "x"}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, live := range []string{"", "registry=x\n"} {
		home := t.TempDir()
		if live != "" {
			if err := os.WriteFile(filepath.Join(home, ".npmrc"), []byte(live), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		env := generated.Env{Repo: t.TempDir(), Home: home, Store: state.Open(home)}
		files := []generated.File{fileOf("~/.npmrc", config.INIFile, []config.Value{part})}
		if o := generated.Plan(env, files)[0]; o.State != generated.BrokenRendering {
			t.Errorf("live %q: apply %v, want what its parts want cannot be written", live, o.State)
		}
		if c := generated.Compare(env, files, nil)[0]; c.Difference != generated.CannotRender || c.Err == nil {
			t.Errorf("live %q: diff %v, want cannot render", live, c.Difference)
		}
	}
}

func TestDiffAndApplyAgreeOnAFileWhoseConditionReadsASensitiveValueAsVars(t *testing.T) {
	home := t.TempDir()
	part, err := config.ParseValue([]byte(`{"b": "2"}`))
	if err != nil {
		t.Fatal(err)
	}
	when := config.Condition{Ref: config.Ref{Kind: config.RefVar, Name: "TOKEN"}, Is: config.Text("x")}
	file := generated.Files(config.Plan{Calls: []config.Call{{ID: "file:~/.x.json", Kind: config.FileCall, Target: "~/.x.json", Format: config.JSONFile, Doc: part, When: []config.Condition{when}}}})[0]
	env := generated.Env{Repo: t.TempDir(), Home: home, Store: state.Open(home), Known: config.Known{Values: map[string]string{"TOKEN": "x"}}}
	if o := generated.Apply(env, []generated.File{file})[0]; o.State != generated.Created {
		t.Fatalf("first apply: %v %v", o.State, o.Err)
	}
	env.Known.Sensitive = []string{"TOKEN"}
	const refused = "TOKEN is sensitive; use secret.TOKEN"
	if o := generated.Plan(env, []generated.File{file})[0]; o.State != generated.BrokenRendering || o.Err == nil || o.Err.Error() != refused || len(o.Given()) > 0 {
		t.Errorf("apply: %v %v, gives back %v; want %q and nothing given back", o.State, o.Err, o.Given(), refused)
	}
	if c := generated.Compare(env, []generated.File{file}, nil)[0]; c.Difference != generated.CannotRender || c.Err == nil || c.Err.Error() != refused {
		t.Errorf("diff: %v %v, want cannot render: %s", c.Difference, c.Err, refused)
	}
}

// A leaf that held a secret and was kept as the app's keeps the file's mark through later runs
// that change other keys, so diff never shows what it holds.
func TestAnOldSecretKeptAsTheAppsStaysHiddenAfterOtherKeysChange(t *testing.T) {
	repo, home := t.TempDir(), t.TempDir()
	live := filepath.Join(home, ".settings.json")
	part := func(text string) config.Value {
		v, err := config.ParseValue([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	env := generated.Env{Repo: repo, Home: home, Store: state.Open(home), Known: config.Known{Values: map[string]string{"service_token": "fixture-old-token"}, Sensitive: []string{"service_token"}}}
	generated.Apply(env, []generated.File{jsonFile("~/.settings.json", part(`{"token": {"$rig": {"secret": "service_token"}}, "other": "a"}`))})
	if err := os.WriteFile(live, []byte(`{"token": "Bearer fixture-old-token", "other": "a"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	env.Known = config.Known{}
	generated.Apply(env, []generated.File{jsonFile("~/.settings.json", part(`{"other": "a"}`))})
	generated.Apply(env, []generated.File{jsonFile("~/.settings.json", part(`{"other": "b"}`))})
	c := generated.Compare(env, []generated.File{jsonFile("~/.settings.json", part(`{"token": "public", "other": "b"}`))}, nil)[0]
	for _, leaf := range c.Leaves {
		if !leaf.Hidden {
			t.Errorf("%s may be shown, though the file may still hold the old secret", leaf.Path)
		}
	}
	if len(c.Leaves) == 0 {
		t.Fatalf("comparison = %+v", c)
	}
	if err := os.Remove(live); err != nil {
		t.Fatal(err)
	}
	public := jsonFile("~/.settings.json", part(`{"token": "public", "other": "b"}`))
	generated.Apply(env, []generated.File{public})
	if err := os.WriteFile(live, []byte(`{"token": "public", "other": "c"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	c = generated.Compare(env, []generated.File{public}, nil)[0]
	if len(c.Leaves) != 1 || c.Leaves[0].Hidden {
		t.Errorf("once the old secret is gone, the mark stays: %+v", c)
	}
}

// An app moved the secret from its leaf into the parent key, so the leaf's release finds nothing
// there: the file keeps its mark, as the secret may be anywhere in it.
func TestASecretAnAppMovedOutOfItsLeafStaysHidden(t *testing.T) {
	repo, home := t.TempDir(), t.TempDir()
	part := func(text string) config.Value {
		v, err := config.ParseValue([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	env := generated.Env{Repo: repo, Home: home, Store: state.Open(home), Known: config.Known{Values: map[string]string{"service_token": "fixture-old-token"}, Sensitive: []string{"service_token"}}}
	generated.Apply(env, []generated.File{jsonFile("~/.settings.json", part(`{"auth": {"token": {"$rig": {"secret": "service_token"}}}, "other": "a"}`))})
	if err := os.WriteFile(filepath.Join(home, ".settings.json"), []byte(`{"auth": "Bearer fixture-old-token", "other": "a"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	env.Known = config.Known{}
	generated.Apply(env, []generated.File{jsonFile("~/.settings.json", part(`{"other": "a"}`))})
	c := generated.Compare(env, []generated.File{jsonFile("~/.settings.json", part(`{"auth": "public", "other": "a"}`))}, nil)[0]
	if len(c.Leaves) == 0 {
		t.Fatalf("comparison = %+v", c)
	}
	for _, leaf := range c.Leaves {
		if !leaf.Hidden {
			t.Errorf("%s may be shown, though the file may still hold the old secret", leaf.Path)
		}
	}
}

// The marks of a text file's records hold for the file of another format that takes its target.
func TestASecretWrittenAsTextStaysHiddenOnceTheTargetIsJSON(t *testing.T) {
	repo, home := t.TempDir(), t.TempDir()
	env := generated.Env{Repo: repo, Home: home, Store: state.Open(home), Known: config.Known{Values: map[string]string{"service_token": "fixture-old-token"}, Sensitive: []string{"service_token"}}}
	generated.Apply(env, []generated.File{textFile("~/.settings.json", fmtOf(config.Text(`{"token": "Bearer `), ref(config.RefSecret, "service_token"), config.Text("\"}\n")))})
	if err := os.WriteFile(filepath.Join(home, ".settings.json"), []byte(`{"token": "Bearer fixture-old-token", "app": 1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	env.Known = config.Known{}
	public, err := config.ParseValue([]byte(`{"token": "public"}`))
	if err != nil {
		t.Fatal(err)
	}
	files := []generated.File{jsonFile("~/.settings.json", public)}
	for _, applied := range []bool{false, true} {
		if applied {
			released, err := generated.Released(env, files)
			if err != nil {
				t.Fatal(err)
			}
			generated.Apply(env, append(released, files...))
		}
		c := generated.Compare(env, files, nil)[0]
		if len(c.Leaves) == 0 {
			t.Fatalf("applied %v: comparison = %+v", applied, c)
		}
		for _, leaf := range c.Leaves {
			if !leaf.Hidden {
				t.Errorf("applied %v: %s may be shown, though the file may still hold the old secret", applied, leaf.Path)
			}
		}
	}
}

// An app moved the secret to another key and put something else in its leaf. Writing that leaf
// again, from a public value, does not trace the secret, so the file keeps its mark.
func TestASecretAnAppMovedStaysHiddenWhenItsLeafIsWrittenAgain(t *testing.T) {
	part := func(text string) config.Value {
		v, err := config.ParseValue([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for name, appLeaf := range map[string]string{"overwritten": `"app"`, "found as declared": `"public"`} {
		t.Run(name, func(t *testing.T) {
			repo, home := t.TempDir(), t.TempDir()
			env := generated.Env{Repo: repo, Home: home, Store: state.Open(home), Known: config.Known{Values: map[string]string{"service_token": "fixture-old-token"}, Sensitive: []string{"service_token"}}}
			generated.Apply(env, []generated.File{jsonFile("~/.settings.json", part(`{"auth": {"$rig": {"secret": "service_token"}}}`))})
			if err := os.WriteFile(filepath.Join(home, ".settings.json"), []byte(`{"auth": `+appLeaf+`, "moved": "fixture-old-token"}`), 0o644); err != nil {
				t.Fatal(err)
			}
			env.Known, env.Overwrite = config.Known{}, map[string]bool{"~/.settings.json": true}
			generated.Apply(env, []generated.File{jsonFile("~/.settings.json", part(`{"auth": "public"}`))})
			env.Overwrite = nil
			c := generated.Compare(env, []generated.File{jsonFile("~/.settings.json", part(`{"auth": "public", "moved": "other"}`))}, nil)[0]
			if len(c.Leaves) == 0 {
				t.Fatalf("comparison = %+v", c)
			}
			for _, leaf := range c.Leaves {
				if !leaf.Hidden {
					t.Errorf("%s may be shown, though the file may still hold the old secret", leaf.Path)
				}
			}
		})
	}
}

// A marked file that no longer parses may quote the old secret in its parser's message, so no
// output gives that message.
func TestAMarkedFileThatDoesNotParseHidesItsParsersMessage(t *testing.T) {
	for format, broken := range map[config.FileFormat]string{
		config.TOMLFile: "token = \"x\"\nfixture-old-token = 1\nfixture-old-token = 2\n",
		config.JSONFile: "{\"token\": \"x\", \"fixture-old-token\": 1, \"fixture-old-token\": 2}\n",
	} {
		t.Run(string(format), func(t *testing.T) {
			repo, home := t.TempDir(), t.TempDir()
			part, err := config.ParseValue([]byte(`{"token": {"$rig": {"secret": "service_token"}}}`))
			if err != nil {
				t.Fatal(err)
			}
			env := generated.Env{Repo: repo, Home: home, Store: state.Open(home), Known: config.Known{Values: map[string]string{"service_token": "fixture-old-token"}, Sensitive: []string{"service_token"}}}
			files := []generated.File{fileOf("~/.settings", format, []config.Value{part})}
			generated.Apply(env, files)
			if err := os.WriteFile(filepath.Join(home, ".settings"), []byte(broken), 0o644); err != nil {
				t.Fatal(err)
			}
			public, err := config.ParseValue([]byte(`{"token": "public"}`))
			if err != nil {
				t.Fatal(err)
			}
			env.Known, files = config.Known{}, []generated.File{fileOf("~/.settings", format, []config.Value{public})}
			if c := generated.Compare(env, files, nil)[0]; c.Err == nil || strings.Contains(c.Err.Error(), "fixture-old-token") {
				t.Errorf("diff: %v", c.Err)
			}
			for _, o := range append(generated.Plan(env, files), generated.Apply(env, files)...) {
				if o.Err == nil || strings.Contains(o.Err.Error(), "fixture-old-token") {
					t.Errorf("apply: %v", o.Err)
				}
			}
		})
	}
}

// A file no line declares keeps only its mark once the app changed it. When apply finds the file
// gone, the mark goes, so a file an app makes there later shows its diff.
func TestTheMarkOfAReleasedFileGoesWhenApplyFindsItGone(t *testing.T) {
	repo, home := t.TempDir(), t.TempDir()
	live := filepath.Join(home, ".settings")
	env := generated.Env{Repo: repo, Home: home, Store: state.Open(home), Known: config.Known{Values: map[string]string{"service_token": "fixture-old-token"}, Sensitive: []string{"service_token"}}}
	generated.Apply(env, []generated.File{textFile("~/.settings", fmtOf(ref(config.RefSecret, "service_token"), config.Text("\n")))})
	env.Known = config.Known{}
	applyReleased := func() {
		t.Helper()
		released, err := generated.Released(env, nil)
		if err != nil {
			t.Fatal(err)
		}
		generated.Apply(env, released)
	}
	if err := os.WriteFile(live, []byte("edited by an app: fixture-old-token\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	applyReleased()
	if err := os.Remove(live); err != nil {
		t.Fatal(err)
	}
	applyReleased()
	if err := os.WriteFile(live, []byte("another app's file\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if c := generated.Compare(env, []generated.File{textFile("~/.settings", config.Text("wanted\n"))}, nil)[0]; c.Hidden || c.Diff == "" {
		t.Errorf("comparison = %+v", c)
	}
}

// tokenEnv is a machine whose secret service_token is fixture-old-token, and where its
// ~/.settings.json is.
func tokenEnv(t *testing.T) (generated.Env, string) {
	t.Helper()
	home := t.TempDir()
	known := config.Known{Values: map[string]string{"service_token": "fixture-old-token"}, Sensitive: []string{"service_token"}}
	return generated.Env{Repo: t.TempDir(), Home: home, Store: state.Open(home), Known: known}, filepath.Join(home, ".settings.json")
}

// settings is ~/.settings.json as a JSON file of one part.
func settings(t *testing.T, part string) []generated.File {
	t.Helper()
	v, err := config.ParseValue([]byte(part))
	if err != nil {
		t.Fatal(err)
	}
	return []generated.File{jsonFile("~/.settings.json", v)}
}

func writeLive(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// cutApply applies the files in a run that is cut off at point.
func cutApply(t *testing.T, env generated.Env, files []generated.File, point engine.Point) {
	t.Helper()
	generated.CutAt(t, point)
	defer func() {
		if r, _ := recover().(error); !errors.Is(r, generated.ErrCut) {
			t.Fatalf("the run was not cut off: %v", r)
		}
	}()
	generated.Apply(env, files)
}

// showsNoValue fails unless diff lists leaves of the file and shows the value of none.
func showsNoValue(t *testing.T, c generated.Comparison) {
	t.Helper()
	if len(c.Leaves) == 0 {
		t.Fatalf("comparison = %+v", c)
	}
	for _, leaf := range c.Leaves {
		if !leaf.Hidden {
			t.Errorf("%s may be shown, though the file may still hold the old secret", leaf.Path)
		}
	}
}

// An app moved the secret to another key, and the run that writes a public value over its leaf
// is cut off after it saved the new base. The next run finds the leaf as wanted, and diff still
// shows no value.
func TestASecretAnAppMovedStaysHiddenWhenTheRunThatWritesItsLeafAgainIsCutOff(t *testing.T) {
	env, live := tokenEnv(t)
	generated.Apply(env, settings(t, `{"auth": {"$rig": {"secret": "service_token"}}}`))
	writeLive(t, live, `{"auth": "app", "moved": "fixture-old-token"}`)
	env.Known, env.Overwrite = config.Known{}, map[string]bool{"~/.settings.json": true}
	cutApply(t, env, settings(t, `{"auth": "public"}`), engine.Based)
	env.Overwrite = nil
	generated.Apply(env, settings(t, `{"auth": "public"}`))
	showsNoValue(t, generated.Compare(env, settings(t, `{"auth": "public", "moved": "other"}`), nil)[0])
}

// An app copied the secret into another key and left the leaf as it was. A public value written
// over the leaf does not take the copy away, so diff still shows no value.
func TestASecretAnAppCopiedToAnotherKeyStaysHiddenOnceItsLeafIsPublic(t *testing.T) {
	env, live := tokenEnv(t)
	generated.Apply(env, settings(t, `{"auth": {"$rig": {"secret": "service_token"}}}`))
	writeLive(t, live, `{"auth": "fixture-old-token", "copy": "fixture-old-token"}`)
	env.Known = config.Known{}
	generated.Apply(env, settings(t, `{"auth": "public"}`))
	showsNoValue(t, generated.Compare(env, settings(t, `{"auth": "public", "copy": "other"}`), nil)[0])
}

// A file written whole that once got a secret shows no diff for as long as it exists, also after
// public content was written over it.
func TestATextFileThatOnceGotASecretShowsNoDiffAfterPublicContentIsWrittenOverIt(t *testing.T) {
	env, live := tokenEnv(t)
	generated.Apply(env, []generated.File{textFile("~/.settings.json", fmtOf(ref(config.RefSecret, "service_token"), config.Text("\n")))})
	env.Known = config.Known{}
	public := []generated.File{textFile("~/.settings.json", config.Text("public\n"))}
	generated.Apply(env, public)
	writeLive(t, live, "edited by an app\n")
	if c := generated.Compare(env, public, nil)[0]; c.Difference != generated.Differs || !c.Hidden || c.Diff != "" {
		t.Errorf("comparison = %+v", c)
	}
}

// A file that got a secret and that its owner then moved into the repo and linked back is not gone when its
// line goes: it is only reached through a link, so its mark stays.
func TestASecretInAFileNowReachedThroughALinkStaysHiddenAfterItsLineIsGone(t *testing.T) {
	env, live := tokenEnv(t)
	generated.Apply(env, []generated.File{textFile("~/.settings.json", fmtOf(config.Text("token="), ref(config.RefSecret, "service_token"), config.Text("\n")))})
	moved := filepath.Join(env.Repo, "settings")
	if err := os.Rename(live, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, live); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	released, err := generated.Released(env, nil)
	if err != nil {
		t.Fatal(err)
	}
	generated.Apply(env, released)
	env.Known = config.Known{}
	public := []generated.File{textFile("~/.settings.json", config.Text("public\n"))}
	if c := generated.Compare(env, public, nil)[0]; !c.Hidden || c.Diff != "" {
		t.Errorf("comparison = %+v", c)
	}
}

// A secret that never reached the file sets no mark, so diff shows the file's values once the
// secret's line is gone.
func TestAFileASecretNeverReachedShowsItsValuesOnceTheLineIsGone(t *testing.T) {
	for name, test := range map[string]struct {
		live string
		fail bool
	}{
		"its leaf was kept as the owner's": {`{"token": "mine"}`, false},
		"its write failed":                 {`{"theme": "light"}`, true},
	} {
		t.Run(name, func(t *testing.T) {
			env, live := tokenEnv(t)
			writeLive(t, live, test.live)
			t.Run("apply", func(t *testing.T) {
				if test.fail {
					generated.FailWrites(t, errors.New("disk full"))
				}
				generated.Apply(env, settings(t, `{"token": {"$rig": {"secret": "service_token"}}, "model": "opus"}`))
			})
			env.Known = config.Known{}
			c := generated.Compare(env, settings(t, `{"model": "sonnet"}`), nil)[0]
			if len(c.Leaves) != 1 || c.Leaves[0].Hidden {
				t.Errorf("comparison = %+v", c)
			}
		})
	}
}

// A leaf aqt-rig would give back holds no value in the comparison, but in a file that once got a
// secret it is hidden all the same, as every leaf of such a file is.
func TestALeafGivenBackInAMarkedFileIsHidden(t *testing.T) {
	env, live := tokenEnv(t)
	writeLive(t, live, `{"other": "a"}`)
	generated.Apply(env, settings(t, `{"token": {"$rig": {"secret": "service_token"}}}`))
	env.Known = config.Known{}
	showsNoValue(t, generated.Compare(env, settings(t, `{"other": "b"}`), nil)[0])
}

// The mark is saved before the write, so a run cut off right after the write leaves no secret in
// a file whose values diff shows.
func TestASecretWrittenByARunThatWasCutOffStaysHidden(t *testing.T) {
	env, live := tokenEnv(t)
	writeLive(t, live, `{"other": "a"}`)
	cutApply(t, env, settings(t, `{"token": {"$rig": {"secret": "service_token"}}}`), engine.Written)
	env.Known = config.Known{}
	showsNoValue(t, generated.Compare(env, settings(t, `{"other": "b"}`), nil)[0])
}
