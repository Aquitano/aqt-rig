package generated_test

import (
	"encoding/json/jsontext"
	"errors"
	"os"
	"path/filepath"
	"slices"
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
		{"waiting", fmtOf(envRef("token"), config.Text("\n")), "whatever\n"},
		{"npmrc", fmtOf(config.Text("token="), envRef("npm_auth_token"), config.Text("\n")), "token=old-token\n"},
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

// apply skips a file no part of which holds here, so it is no difference either.
func TestAFileNoPartOfWhichHoldsIsNoDifference(t *testing.T) {
	home := t.TempDir()
	file := textFile("~/.signing", config.Text("[gpg]\n  format = ssh\n"))
	file.Parts[0].When = []config.Condition{{Ref: config.Ref{Kind: config.RefEnv, Name: "GIT_SIGNING_FORMAT"}, Is: config.Text("ssh")}}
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

func TestDiffAndApplyAgreeOnAFileWhoseConditionReadsASensitiveValue(t *testing.T) {
	home := t.TempDir()
	part, err := config.ParseValue([]byte(`{"b": "2"}`))
	if err != nil {
		t.Fatal(err)
	}
	when := config.Condition{Ref: config.Ref{Kind: config.RefEnv, Name: "TOKEN"}, Is: config.Text("x")}
	file := generated.Files(config.Plan{Calls: []config.Call{{ID: "file:~/.x.json", Kind: config.FileCall, Target: "~/.x.json", Format: config.JSONFile, Doc: part, When: []config.Condition{when}}}})[0]
	env := generated.Env{Repo: t.TempDir(), Home: home, Store: state.Open(home), Known: config.Known{Values: map[string]string{"TOKEN": "x"}}}
	if o := generated.Apply(env, []generated.File{file})[0]; o.State != generated.Created {
		t.Fatalf("first apply: %v %v", o.State, o.Err)
	}
	env.Known.Sensitive = []string{"TOKEN"}
	const refused = "env.TOKEN is sensitive, so it may go only into a file's content"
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
	env, live := tokenEnv(t)
	generated.Apply(env, settings(t, `{"token": {"$rig": {"env": "service_token"}}, "other": "a"}`))
	writeLive(t, live, `{"token": "Bearer fixture-old-token", "other": "a"}`)
	env.Known = config.Known{}
	generated.Apply(env, settings(t, `{"other": "a"}`))
	if o := generated.Apply(env, settings(t, `{"other": "b"}`))[0]; o.State != generated.Updated || o.Err != nil {
		t.Fatalf("outcome = %+v", o)
	}
	writeLive(t, live, `{"token": "Bearer fixture-old-token", "other": "edited by an app"}`)
	showsNoValue(t, generated.Compare(env, settings(t, `{"other": "b"}`), nil)[0])
	public := settings(t, `{"token": "public", "other": "b"}`)
	c := generated.Compare(env, public, nil)[0]
	if c.Difference != generated.Differs {
		t.Errorf("comparison = %+v", c)
	}
	showsNoValue(t, c)
	if err := os.Remove(live); err != nil {
		t.Fatal(err)
	}
	generated.Apply(env, public)
	writeLive(t, live, `{"token": "public", "other": "c"}`)
	c = generated.Compare(env, public, nil)[0]
	if len(c.Leaves) != 1 || c.Leaves[0].Hidden {
		t.Errorf("once the old secret is gone, the mark stays: %+v", c)
	}
}

// An app moved the secret from its leaf into the parent key, so the leaf's release finds nothing
// there: the file keeps its mark, as the secret may be anywhere in it.
func TestASecretAnAppMovedOutOfItsLeafStaysHidden(t *testing.T) {
	env, live := tokenEnv(t)
	generated.Apply(env, settings(t, `{"auth": {"token": {"$rig": {"env": "service_token"}}}, "other": "a"}`))
	writeLive(t, live, `{"auth": "Bearer fixture-old-token", "other": "a"}`)
	env.Known = config.Known{}
	generated.Apply(env, settings(t, `{"other": "a"}`))
	showsNoValue(t, generated.Compare(env, settings(t, `{"auth": "public", "other": "a"}`), nil)[0])
}

// The marks of a text file's records hold for the file of another format that takes its target.
func TestASecretWrittenAsTextStaysHiddenOnceTheTargetIsJSON(t *testing.T) {
	env, live := tokenEnv(t)
	generated.Apply(env, []generated.File{textFile("~/.settings.json", fmtOf(config.Text(`{"token": "Bearer `), envRef("service_token"), config.Text("\"}\n")))})
	writeLive(t, live, `{"token": "Bearer fixture-old-token", "app": 1}`)
	env.Known = config.Known{}
	files := settings(t, `{"token": "public"}`)
	showsNoValue(t, generated.Compare(env, files, nil)[0])
	released, err := generated.Released(env, files)
	if err != nil {
		t.Fatal(err)
	}
	generated.Apply(env, append(released, files...))
	showsNoValue(t, generated.Compare(env, files, nil)[0])
}

// An app moved the secret to another key and put something else in its leaf. Writing that leaf
// again, from a public value, does not trace the secret, so the file keeps its mark. So it does
// when the run that writes the leaf is cut off after it saved the new base, and the next run
// finds the leaf as wanted.
func TestASecretAnAppMovedStaysHiddenWhenItsLeafIsWrittenAgain(t *testing.T) {
	for name, test := range map[string]struct {
		appLeaf string
		cut     bool
	}{
		"overwritten":                 {`"app"`, false},
		"found as declared":           {`"public"`, false},
		"cut off after base is saved": {`"app"`, true},
	} {
		t.Run(name, func(t *testing.T) {
			env, live := tokenEnv(t)
			generated.Apply(env, settings(t, `{"auth": {"$rig": {"env": "service_token"}}}`))
			writeLive(t, live, `{"auth": `+test.appLeaf+`, "moved": "fixture-old-token"}`)
			env.Known, env.Overwrite = config.Known{}, map[string]bool{"~/.settings.json": true}
			public := settings(t, `{"auth": "public"}`)
			if test.cut {
				cutApply(t, env, public, engine.Based)
				env.Overwrite = nil
			}
			generated.Apply(env, public)
			env.Overwrite = nil
			showsNoValue(t, generated.Compare(env, settings(t, `{"auth": "public", "moved": "other"}`), nil)[0])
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
			env, _ := tokenEnv(t)
			part, err := config.ParseValue([]byte(`{"token": {"$rig": {"env": "service_token"}}}`))
			if err != nil {
				t.Fatal(err)
			}
			files := []generated.File{fileOf("~/.settings", format, []config.Value{part})}
			generated.Apply(env, files)
			writeLive(t, filepath.Join(env.Home, ".settings"), broken)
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
	env, _ := tokenEnv(t)
	live := filepath.Join(env.Home, ".settings")
	generated.Apply(env, []generated.File{textFile("~/.settings", fmtOf(envRef("service_token"), config.Text("\n")))})
	env.Known = config.Known{}
	writeLive(t, live, "edited by an app: fixture-old-token\n")
	applyReleased(t, env)
	if err := os.Remove(live); err != nil {
		t.Fatal(err)
	}
	applyReleased(t, env)
	writeLive(t, live, "another app's file\n")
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

// applyReleased applies the files that have records but that no line declares any more.
func applyReleased(t *testing.T, env generated.Env) []generated.Outcome {
	t.Helper()
	released, err := generated.Released(env, nil)
	if err != nil {
		t.Fatal(err)
	}
	return generated.Apply(env, released)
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

// An app copied the secret into another key and left the leaf as it was. A public value written
// over the leaf does not take the copy away, so diff still shows no value.
func TestASecretAnAppCopiedToAnotherKeyStaysHiddenOnceItsLeafIsPublic(t *testing.T) {
	env, live := tokenEnv(t)
	generated.Apply(env, settings(t, `{"auth": {"$rig": {"env": "service_token"}}}`))
	writeLive(t, live, `{"auth": "fixture-old-token", "copy": "fixture-old-token"}`)
	env.Known = config.Known{}
	generated.Apply(env, settings(t, `{"auth": "public"}`))
	showsNoValue(t, generated.Compare(env, settings(t, `{"auth": "public", "copy": "other"}`), nil)[0])
}

// A file written whole that once got a secret shows no diff for as long as it exists: once the
// secret is gone from its parts and from the values, and also after public content was written
// over it.
func TestATextFileThatOnceGotASecretShowsNoDiffAfterPublicContentIsWrittenOverIt(t *testing.T) {
	env, live := tokenEnv(t)
	generated.Apply(env, []generated.File{textFile("~/.settings.json", fmtOf(envRef("service_token"), config.Text("\n")))})
	env.Known = config.Known{}
	public := []generated.File{textFile("~/.settings.json", config.Text("public\n"))}
	if c := generated.Compare(env, public, nil)[0]; !c.Hidden || strings.Contains(c.Diff, "fixture-old-token") {
		t.Errorf("before the public content is written: comparison = %+v", c)
	}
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
	generated.Apply(env, []generated.File{textFile("~/.settings.json", fmtOf(config.Text("token="), envRef("service_token"), config.Text("\n")))})
	moved := filepath.Join(env.Repo, "settings")
	if err := os.Rename(live, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, live); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	applyReleased(t, env)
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
				generated.Apply(env, settings(t, `{"token": {"$rig": {"env": "service_token"}}, "model": "opus"}`))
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
	generated.Apply(env, settings(t, `{"token": {"$rig": {"env": "service_token"}}}`))
	env.Known = config.Known{}
	showsNoValue(t, generated.Compare(env, settings(t, `{"other": "b"}`), nil)[0])
}

// The mark is saved before the write, so a run cut off right after the write leaves no secret in
// a file whose values diff shows.
func TestASecretWrittenByARunThatWasCutOffStaysHidden(t *testing.T) {
	env, live := tokenEnv(t)
	writeLive(t, live, `{"other": "a"}`)
	cutApply(t, env, settings(t, `{"token": {"$rig": {"env": "service_token"}}}`), engine.Written)
	env.Known = config.Known{}
	showsNoValue(t, generated.Compare(env, settings(t, `{"other": "b"}`), nil)[0])
}

// The keys inside an object that is a sensitive value may be secret too, so no output names them:
// not while the plan declares the object, not once its value is no object any more, and not once
// its line is gone.
func TestNoOutputNamesTheKeysOfASensitiveObject(t *testing.T) {
	env, live := tokenEnv(t)
	object := func(sensitive ...string) config.Known {
		const value = `{"client_9f3": "x", "client_7a1": "y"}`
		return config.Known{Raw: map[string]jsontext.Value{"service_token": jsontext.Value(value)}, Values: map[string]string{"service_token": value}, Sensitive: sensitive}
	}
	files := settings(t, `{"auth": {"$rig": {"env": "service_token"}}, "ui": {"theme": "dark"}}`)
	names := func(when string) {
		t.Helper()
		released, err := generated.Released(env, files)
		if err != nil {
			t.Fatal(err)
		}
		all := slices.Concat(released, files)
		var paths []string
		for _, c := range generated.Compare(env, all, nil) {
			for _, l := range c.Leaves {
				paths = append(paths, l.Path.String())
			}
		}
		for _, o := range generated.Plan(env, all) {
			for _, a := range o.Addresses {
				paths = append(paths, a.Path.String())
			}
		}
		for _, q := range generated.ValuesInTheWay(env, all) {
			paths = append(paths, q.Path.String())
		}
		if len(paths) == 0 || slices.ContainsFunc(paths, func(p string) bool { return strings.Contains(p, "client") }) || !slices.Contains(paths, "auth") {
			t.Errorf("%s: %v", when, paths)
		}
	}
	env.Known = object("service_token")
	writeLive(t, live, `{"auth": {"client_9f3": "mine", "client_7a1": "mine"}, "ui": {"theme": "dark"}}`)
	names("in the way")
	if err := os.Remove(live); err != nil {
		t.Fatal(err)
	}
	env.Known = object()
	generated.Apply(env, files)
	env.Known = object("service_token")
	writeLive(t, live, `{"auth": {"client_9f3": "app", "client_7a1": "app"}, "ui": {"theme": "dark"}}`)
	names("changed by an app")
	env.Known = config.Known{Values: map[string]string{"service_token": "text"}, Sensitive: []string{"service_token"}}
	names("a string now")
	files = nil
	names("its line is gone")
}
