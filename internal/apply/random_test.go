package apply_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
	"github.com/Aquitano/aqt-rig/internal/state"
)

// TestRandomApply drives the real apply on real files with random profiles, and random edits by
// an app and by the owner between runs. Every value anyone but the profile writes is a unique
// token, and the checks after each run are: no token is lost but one apply names as put back at
// an enforced key, nothing the profile never named changed, nothing declared went missing, a
// second run changes nothing, no output shows a value, and removing every line keeps the current
// settings and restores whole files. A failure prints the shortest sequence of steps that still
// fails.
//
//	AQT_RANDOM_SEEDS=2000 go test ./internal/apply -run TestRandomApply
//	AQT_RANDOM_SEED=1234 go test ./internal/apply -run TestRandomApply -v
func TestRandomApply(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the random test makes symbolic links to files, which Windows allows only in Developer Mode")
	}
	first, count := uint64(1), uint64(40)
	if seed, err := strconv.ParseUint(os.Getenv("AQT_RANDOM_SEED"), 10, 64); err == nil {
		first, count = seed, 1
	} else if n, err := strconv.ParseUint(os.Getenv("AQT_RANDOM_SEEDS"), 10, 64); err == nil {
		count = n
	}
	for seed := first; seed < first+count; seed++ {
		t.Run(strconv.FormatUint(seed, 10), func(t *testing.T) {
			t.Parallel()
			ops := randomOps(rand.New(rand.NewPCG(seed, 0)))
			failure := replay(t, ops)
			if failure == "" {
				return
			}
			ops, failure = shrink(t, ops, failure)
			var steps strings.Builder
			for i, o := range ops {
				fmt.Fprintf(&steps, "\n  %d. %s", i+1, o)
			}
			t.Fatalf("seed %d fails after these steps, then removing every line:%s\n%s", seed, steps.String(), failure)
		})
	}
}

type opKind int

const (
	opDeclare   opKind = iota // the profile becomes decls
	opApply                   // apply, at a terminal that answers yes when yes is set
	opSetKey                  // an app sets key to value in a JSON or TOML file
	opWrite                   // a real file with value as its content
	opLinkOut                 // a link to a file outside the home folder that holds value
	opFolder                  // a real folder with a file that holds value
	opGarble                  // a file that does not parse
	opDelete                  // whatever is at target is removed
	opBystander               // a file the profile never names
	opLoseState               // the state folder, with every record, is removed
)

type op struct {
	kind   opKind
	target string
	key    string
	value  string
	yes    bool
	decls  []decl
}

// decl is one call of the profile, under m.when(m.user.is(...)) when when is set.
type decl struct {
	target string
	kind   string
	leaves map[string]string
	text   string
	source string
	when   *bool
}

func (o op) String() string {
	switch o.kind {
	case opDeclare:
		parts := make([]string, len(o.decls))
		for i, d := range o.decls {
			what := d.source
			if d.kind != "link" {
				what = strings.TrimSpace(d.text)
			}
			if d.leaves != nil {
				what = fmt.Sprint(d.leaves)
			}
			parts[i] = fmt.Sprintf("m.%s(%s, %s)", d.kind, d.target, what)
			if d.when != nil {
				parts[i] = fmt.Sprintf("m.when(%v, %s)", *d.when, parts[i])
			}
		}
		return "the profile is: " + cmpOr(strings.Join(parts, "; "), "nothing")
	case opApply:
		return fmt.Sprintf("apply (yes: %v)", o.yes)
	case opSetKey:
		return fmt.Sprintf("an app sets %s in %s to %s", o.key, o.target, o.value)
	case opWrite:
		return fmt.Sprintf("a real file %s holds %s", o.target, o.value)
	case opLinkOut:
		return fmt.Sprintf("%s is a link to a file outside that holds %s", o.target, o.value)
	case opFolder:
		return fmt.Sprintf("%s is a folder with a file that holds %s", o.target, o.value)
	case opGarble:
		return o.target + " does not parse"
	case opDelete:
		return o.target + " is removed"
	case opBystander:
		return fmt.Sprintf("~/other/%s holds %s", o.target, o.value)
	case opLoseState:
		return "the state folder is removed"
	}
	return "?"
}

func cmpOr(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

type fzTarget struct {
	path    string
	kinds   []string
	sources []string
}

var fzTargets = []fzTarget{
	{path: "~/.app/settings.json", kinds: []string{"json"}},
	{path: "~/.app/config.toml", kinds: []string{"toml"}},
	{path: "~/.npmrc", kinds: []string{"ini"}},
	{path: "~/notes.txt", kinds: []string{"text"}},
	{path: "~/.tool.conf", kinds: []string{"link"}, sources: []string{"a", "b"}},
	{path: "~/.cfg/nvim", kinds: []string{"link"}, sources: []string{"dirA", "dirB"}},
	{path: "~/sw.conf", kinds: []string{"link", "text"}, sources: []string{"a"}},
}

var (
	profileKeys = map[string][]string{"json": {"a", "b", "t.c", "t.d"}, "toml": {"a", "b", "t.c", "t.d"}, "ini": {"a", "b", "s.c"}}
	appKeys     = []string{"app", "t.app", "u.v", "a", "t.c", "t"}
	tokenRe     = regexp.MustCompile(`zq[AP][0-9]+`)
)

func randomOps(rng *rand.Rand) []op {
	n := 0
	token := func(who string) string { n++; return fmt.Sprintf("zq%s%d", who, n) }
	pick := func(list []string) string { return list[rng.IntN(len(list))] }
	edit := func(t fzTarget) op {
		switch {
		case slices.Contains(t.kinds, "json") || slices.Contains(t.kinds, "toml"):
			switch rng.IntN(10) {
			case 0:
				return op{kind: opDelete, target: t.path}
			case 1:
				return op{kind: opGarble, target: t.path}
			}
			return op{kind: opSetKey, target: t.path, key: pick(appKeys), value: token("A")}
		case slices.Contains(t.kinds, "link"):
			kind := []opKind{opWrite, opLinkOut, opFolder, opDelete}[rng.IntN(4)]
			return op{kind: kind, target: t.path, value: token("A")}
		}
		if rng.IntN(5) == 0 {
			return op{kind: opDelete, target: t.path}
		}
		return op{kind: opWrite, target: t.path, value: token("A")}
	}
	var ops []op
	for _, t := range fzTargets {
		if rng.IntN(100) < 40 {
			ops = append(ops, edit(t))
		}
	}
	polite := rng.IntN(2) == 0
	for range 2 + rng.IntN(5) {
		var decls []decl
		for _, t := range fzTargets {
			if rng.IntN(100) >= 60 {
				continue
			}
			d := decl{target: t.path, kind: pick(t.kinds)}
			switch d.kind {
			case "link":
				d.source = pick(t.sources)
			case "text":
				d.text = token("P") + "\n"
			default:
				d.leaves = map[string]string{}
				for _, key := range profileKeys[d.kind] {
					if rng.IntN(2) == 0 {
						d.leaves[key] = token("P")
					}
				}
				if len(d.leaves) == 0 {
					d.leaves["a"] = token("P")
				}
			}
			if c := rng.IntN(10); c < 3 {
				holds := c < 2
				d.when = &holds
			}
			decls = append(decls, d)
		}
		ops = append(ops, op{kind: opDeclare, decls: decls}, op{kind: opApply, yes: rng.IntN(2) == 0})
		for range rng.IntN(4) {
			if !polite && rng.IntN(20) == 0 {
				ops = append(ops, op{kind: opLoseState})
				continue
			}
			if polite || rng.IntN(4) == 0 {
				ops = append(ops, op{kind: opBystander, target: fmt.Sprintf("f%d", rng.IntN(3)), value: token("A")})
				continue
			}
			ops = append(ops, edit(fzTargets[rng.IntN(len(fzTargets))]))
		}
	}
	return ops
}

// shrink drops one step at a time while the sequence still fails, until no step can go.
func shrink(t *testing.T, ops []op, failure string) ([]op, string) {
	t.Helper()
	for changed := true; changed; {
		changed = false
		for i := range slices.Backward(ops) {
			fewer := slices.Delete(slices.Clone(ops), i, i+1)
			if f := replay(t, fewer); f != "" {
				ops, failure, changed = fewer, f, true
			}
		}
	}
	return ops, failure
}

// fz is one replay: a home folder, a repo, a folder outside both, and what the checks know.
type fz struct {
	t                   *testing.T
	home, repo, outside string
	alive               map[string]bool
	declared            []decl
	everTargets         map[string]bool
	everKeys            map[string]map[string]bool
	start               map[string]string
	impolite            bool
	garbled             map[string]bool
	lines               []string
}

func replay(t *testing.T, ops []op) (failure string) {
	t.Helper()
	root, err := os.MkdirTemp(t.TempDir(), "random") //nolint:usetesting // shrinking replays hundreds of times, so each removes its folder at once
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(root) }()
	z := &fz{
		t: t, home: filepath.Join(root, "home"), repo: links.Canonical(root) + "/repo", outside: filepath.Join(root, "outside"),
		alive: map[string]bool{}, garbled: map[string]bool{}, everTargets: map[string]bool{}, everKeys: map[string]map[string]bool{},
	}
	for _, dir := range []string{z.home, z.repo, z.outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for i, target := range fzTargets {
		for _, source := range target.sources {
			z.must(writeFile(filepath.Join(z.repo, fmt.Sprintf("t%d", i), source, "x"), "repo "+source+"\n"))
			if !strings.HasPrefix(source, "dir") {
				z.must(os.RemoveAll(filepath.Join(z.repo, fmt.Sprintf("t%d", i), source)))
				z.must(writeFile(filepath.Join(z.repo, fmt.Sprintf("t%d", i), source), "repo "+source+"\n"))
			}
		}
	}
	z.must(writeFile(filepath.Join(z.repo, "rig.yaml"), ""))
	z.declare(nil)
	for _, o := range ops {
		if failure = z.do(o); failure != "" {
			return failure
		}
	}
	for target, garbled := range z.garbled {
		if garbled {
			z.must(os.Remove(z.path(target)))
			z.impolite = true
		}
	}
	z.garbled = nil
	if z.start != nil {
		current := z.snapshot(false)
		for target := range z.everTargets {
			if keyed(target) {
				delete(z.start, target)
				if live, ok := current[target]; ok {
					z.start[target] = live
				}
			}
		}
	}
	z.declare(nil)
	if failure = z.apply(false); failure != "" {
		return "removing every line: " + failure
	}
	if all, err := state.Open(z.home).AllRecords(); err != nil || len(all) > 0 {
		return fmt.Sprintf("records left after removing every line: %d, %v\n%s", len(all), err, strings.Join(z.lines, "\n"))
	}
	if st, err := state.Open(z.home).Load(); err != nil || len(st.Links) > 0 {
		return fmt.Sprintf("link records left after removing every line: %v, %v", st.Links, err)
	}
	if z.start != nil && !z.impolite {
		now := z.snapshot(false)
		for path := range now {
			// The spec: the copy of a file aqt-rig first wrote into stays until the owner removes it.
			if _, was := z.start[path]; !was && z.setAside(path) {
				delete(now, path)
			}
		}
		for path, was := range z.start {
			// The spec: a yes removes a link in the way "without touching what it points to", or
			// makes it a real file with that content, and nothing gives the link itself back.
			if pointee, ok := strings.CutPrefix(was, "link to "); ok && strings.HasPrefix(pointee, z.outside) {
				if is, ok := now[path]; !ok || is == z.contents(pointee) {
					delete(z.start, path)
					delete(now, path)
				}
			}
		}
		if diff := diffMaps(z.start, now, "other/"); diff != "" {
			return "removing every line did not give back what was there at the first run:\n" + diff
		}
	}
	return ""
}

func (z *fz) must(err error) {
	if err != nil {
		z.t.Fatal(err)
	}
}

func writeFile(path, text string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(text), 0o644)
}

func (z *fz) path(target string) string { return config.ExpandHome(target, z.home) }

func (z *fz) declare(decls []decl) {
	z.declared = decls
	cfg := rigtest.Config{Profiles: map[string]rigtest.Profile{"main": {OS: currentOS(z.t)}}}
	for _, d := range decls {
		i := slices.IndexFunc(fzTargets, func(t fzTarget) bool { return t.path == d.target })
		module := rigtest.Module{Dir: fmt.Sprintf("t%d", i)}
		var when *rigtest.Cond
		if d.when != nil {
			when = &rigtest.Cond{On: rigtest.Fact("user"), Is: map[bool]string{true: "tester", false: "nobody"}[*d.when]}
		}
		switch d.kind {
		case "link":
			module.Link, module.LinkWhen = rigtest.Paths{{d.target, d.source}}, when
		case "text":
			module.Files = []rigtest.File{{Target: d.target, Text: []any{d.text}, When: when}}
		default:
			doc := map[string]any{}
			for key, value := range d.leaves {
				setPath(doc, key, value)
			}
			module.Files = []rigtest.File{{Target: d.target, Format: d.kind, JSON: doc, When: when}}
		}
		cfg.Modules = append(cfg.Modules, module)
		profile := cfg.Profiles["main"]
		profile.Use = append(profile.Use, module.Dir)
		cfg.Profiles["main"] = profile
		z.everTargets[d.target] = true
		for key := range d.leaves {
			if z.everKeys[d.target] == nil {
				z.everKeys[d.target] = map[string]bool{}
			}
			z.everKeys[d.target][key] = true
		}
	}
	rigtest.Write(z.t, z.repo, cfg)
}

func currentOS(t *testing.T) config.OS {
	t.Helper()
	system, err := config.CurrentOS()
	if err != nil {
		t.Fatal(err)
	}
	return system
}

func setPath(doc map[string]any, key, value string) {
	parts := strings.Split(key, ".")
	for _, part := range parts[:len(parts)-1] {
		next, ok := doc[part].(map[string]any)
		if !ok {
			next = map[string]any{}
			doc[part] = next
		}
		doc = next
	}
	doc[parts[len(parts)-1]] = value
}

func hasPath(doc map[string]any, key string) bool {
	parts := strings.Split(key, ".")
	for _, part := range parts[:len(parts)-1] {
		next, ok := doc[part].(map[string]any)
		if !ok {
			return false
		}
		doc = next
	}
	_, ok := doc[parts[len(parts)-1]]
	return ok
}

func valueAt(doc map[string]any, key string) any {
	parts := strings.Split(key, ".")
	for _, part := range parts[:len(parts)-1] {
		next, ok := doc[part].(map[string]any)
		if !ok {
			return nil
		}
		doc = next
	}
	return doc[parts[len(parts)-1]]
}

func deletePath(doc map[string]any, key string) {
	parts := strings.Split(key, ".")
	if len(parts) == 1 {
		delete(doc, key)
		return
	}
	if next, ok := doc[parts[0]].(map[string]any); ok {
		deletePath(next, strings.Join(parts[1:], "."))
		if len(next) == 0 {
			delete(doc, parts[0])
		}
	}
}

// parse reads a JSON or TOML file into a map; ok is false for any other file or one that does
// not parse.
func parse(path string, data []byte) (map[string]any, bool) {
	doc := map[string]any{}
	switch filepath.Ext(path) {
	case ".json":
		return doc, json.Unmarshal(data, &doc) == nil
	case ".toml":
		return doc, toml.Unmarshal(data, &doc) == nil
	}
	return nil, false
}

func (z *fz) do(o op) string {
	if o.kind == opDeclare {
		z.declare(o.decls)
		return ""
	}
	if o.kind == opApply {
		if z.start == nil {
			z.start = z.snapshot(false)
		}
		if f := z.apply(o.yes); f != "" {
			return f
		}
		before := z.snapshot(false)
		// A link to a file elsewhere that a yes replaced keeps its content until the next yes, so
		// the second run answers no.
		if f := z.apply(false); f != "" {
			return "the second run: " + f
		}
		if diff := diffMaps(before, z.snapshot(false), ""); diff != "" {
			return "a second run with nothing changed changed:\n" + diff
		}
		return ""
	}
	if z.start != nil && o.kind != opBystander {
		z.impolite = true
	}
	if o.kind == opLoseState {
		z.must(os.RemoveAll(state.Open(z.home).Dir()))
		everything := z.contents(z.home) + z.contents(z.outside)
		for token := range z.alive {
			if !holdsToken(everything, token) {
				delete(z.alive, token)
			}
		}
		return ""
	}
	path := z.path(o.target)
	if o.kind == opBystander {
		path = filepath.Join(z.home, "other", o.target)
	}
	old := z.contents(path)
	z.forgetRecorded(o)
	var err error
	switch o.kind {
	case opSetKey:
		doc, ok := parse(path, []byte(old))
		if !ok || !isRegular(path) {
			doc = map[string]any{}
		}
		setPath(doc, o.key, o.value)
		var data []byte
		if filepath.Ext(path) == ".json" {
			data, err = json.MarshalIndent(doc, "", "  ")
		} else {
			data, err = toml.Marshal(doc)
		}
		z.must(err)
		err = z.replace(path, func() error { return writeFile(path, string(data)) })
	case opWrite, opBystander:
		err = z.replace(path, func() error { return writeFile(path, o.value+"\n") })
	case opGarble:
		err = z.replace(path, func() error { return writeFile(path, "{ not [ parsed\n") })
	case opLinkOut:
		elsewhere := filepath.Join(z.outside, "old-"+strings.TrimPrefix(o.value, "zqA"))
		z.must(writeFile(elsewhere, o.value+"\n"))
		err = z.replace(path, func() error { return os.Symlink(elsewhere, path) })
	case opFolder:
		err = z.replace(path, func() error { return writeFile(filepath.Join(path, "inside"), o.value+"\n") })
	case opDelete:
		err = z.replace(path, func() error { return nil })
	case opDeclare, opApply, opLoseState:
	}
	z.must(err)
	z.garbled[o.target] = o.kind == opGarble
	now := z.contents(path)
	for _, token := range tokenRe.FindAllString(old, -1) {
		if !holdsToken(now, token) {
			delete(z.alive, token)
		}
	}
	if o.kind != opGarble && o.kind != opDelete {
		z.alive[o.value] = true
	}
	return ""
}

// replace clears what is at path, a link or a folder too, as an app that saves by renaming does,
// and puts the new thing there. A folder above path that is a link is left alone.
func (z *fz) replace(path string, put func() error) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.RemoveAll(path); err != nil {
		return err
	}
	return put()
}

// onePath says whether an app that sets one key changes the other: the same key, or one inside
// the other, which the set replaces or makes an object.
func onePath(a, b string) bool {
	return a == b || strings.HasPrefix(a, b+".") || strings.HasPrefix(b, a+".")
}

// holdsToken matches whole tokens, since zqA1 is a prefix of zqA10.
func holdsToken(text, token string) bool {
	return slices.Contains(tokenRe.FindAllString(text, -1), token)
}

func isRegular(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}

// forgetRecorded drops the tokens a record keeps as before for what o changes: a value an app
// changes after aqt-rig wrote over it is, by the spec, kept and its before dropped.
func (z *fz) forgetRecorded(o op) {
	records, ok, _ := state.Open(z.home).Records(o.target)
	if !ok {
		return
	}
	for _, r := range records.Records {
		if o.kind == opSetKey && !onePath(strings.Join(r.Address, "."), o.key) {
			continue
		}
		for _, token := range tokenRe.FindAllString(string(r.Before), -1) {
			delete(z.alive, token)
		}
	}
}

// contents is every byte at path: a file, a folder's files, and what a link leads to.
func (z *fz) contents(path string) string {
	var all strings.Builder
	_ = filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			data, _ := os.ReadFile(p)
			all.Write(data)
		}
		return nil
	})
	if target, err := os.Readlink(path); err == nil {
		data, _ := os.ReadFile(target)
		all.Write(data)
	}
	return all.String()
}

func (z *fz) apply(yes bool) string {
	z.lines = nil
	env := apply.Env{
		Home: z.home, Repo: z.repo, OS: currentOS(z.t), Profile: "main",
		Getenv: func(name string) string {
			return map[string]string{"USER": "tester", "PATH": os.Getenv("PATH")}[name]
		},
		Environ: os.Environ(), Stdout: io.Discard, Stderr: io.Discard,
		Print: func(_ apply.Level, label, text string) { z.lines = append(z.lines, label+" "+text) },
		Now:   func() time.Time { return time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC) },
	}
	if yes {
		env.Prompter = &transcript{}
	}
	before := z.snapshot(true)
	present := z.presentDeclared()
	docs := map[string]map[string]any{}
	records := map[string]state.StoreRecords{}
	for target := range z.everTargets {
		data, _ := os.ReadFile(z.path(target))
		if doc, ok := parse(z.path(target), data); ok {
			docs[target] = doc
		}
		if found, ok, _ := state.Open(z.home).Records(target); ok {
			records[target] = found
		}
	}
	report, err := apply.Run(context.Background(), env, apply.Options{})
	output := strings.Join(z.lines, "\n")
	switch {
	case err != nil:
		return fmt.Sprintf("apply failed: %v\n%s", err, output)
	case slices.ContainsFunc(report.Failed, func(target string) bool { return !z.garbled[target] }):
		return fmt.Sprintf("apply reported failures %v\n%s", report.Failed, output)
	case tokenRe.MatchString(output):
		return "the output shows a value:\n" + output
	case len(unitemized(report)) > 0:
		return fmt.Sprintf("apply reported %v with no item\n%s", unitemized(report), output)
	}
	if diff := diffMaps(before, z.snapshot(true), ""); diff != "" {
		return "apply changed what the profile never named:\n" + diff + "\n" + output
	}
	for _, what := range present {
		if !slices.Contains(z.presentDeclared(), what) {
			return fmt.Sprintf("apply removed %s, which the profile declares\n%s", what, output)
		}
	}
	// An app's value at an enforced key is what apply puts back, and only where it says so. A
	// released key keeps its value, so what aqt-rig wrote over there is not given back.
	for _, item := range report.Items {
		for _, key := range item.Keys {
			if token, ok := valueAt(docs[item.Target], key.Path).(string); ok && key.Reason == apply.ReasonReset {
				delete(z.alive, token)
			}
			if key.Outcome != apply.KeyReleased {
				continue
			}
			for _, r := range records[item.Target].Records {
				if strings.Join(r.Address, ".") == key.Path {
					for _, token := range tokenRe.FindAllString(string(r.Before), -1) {
						delete(z.alive, token)
					}
				}
			}
		}
	}
	var lost []string
	everything := z.contents(z.home) + z.contents(z.outside)
	for token := range z.alive {
		if !holdsToken(everything, token) {
			lost = append(lost, token)
		}
	}
	if len(lost) > 0 {
		slices.Sort(lost)
		return fmt.Sprintf("apply lost %v\n%s", lost, output)
	}
	return ""
}

// unitemized are the targets an apply reports as waiting, kept or in the way that no item of
// --json names, so a script reading only the items would miss them.
func unitemized(report apply.Report) []string {
	var missing []string
	for _, target := range slices.Concat(report.Waiting, report.Kept, report.InTheWay) {
		if !slices.ContainsFunc(report.Items, func(item apply.Item) bool { return item.Target == target || item.Path == target }) {
			missing = append(missing, target)
		}
	}
	return missing
}

// presentDeclared lists the targets and leaves the profile declares, where m.when holds, that
// are there now.
func (z *fz) presentDeclared() []string {
	var present []string
	for _, d := range z.declared {
		if d.when != nil && !*d.when {
			continue
		}
		path := z.path(d.target)
		if _, err := os.Lstat(path); err != nil {
			continue
		}
		present = append(present, d.target)
		data, _ := os.ReadFile(path)
		doc, ok := parse(path, data)
		for key := range d.leaves {
			if ok && hasPath(doc, key) {
				present = append(present, d.target+" "+key)
			}
		}
	}
	return present
}

// snapshot is every file and link of the home folder outside the state folder. With unnamed, it
// leaves out what the profile ever named: its targets and what was moved aside or copied from
// them, and the keys it ever set in a JSON or TOML file.
func (z *fz) snapshot(unnamed bool) map[string]string {
	shot := map[string]string{}
	stateDir := state.Open(z.home).Dir()
	_ = filepath.WalkDir(z.home, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == stateDir {
			return fs.SkipDir
		}
		if d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(z.home, p)
		target := "~/" + filepath.ToSlash(rel)
		if unnamed && z.setAside(target) {
			return nil
		}
		if unnamed {
			for named := range z.everTargets {
				if (target == named || strings.HasPrefix(target, named+"/")) && !keyed(named) {
					return nil
				}
			}
		}
		if link, err := os.Readlink(p); err == nil {
			shot[target] = "link to " + link
			return nil
		}
		data, _ := os.ReadFile(p)
		shot[target] = string(data)
		if doc, ok := parse(p, data); ok {
			if unnamed {
				for key := range z.everKeys[target] {
					deletePath(doc, key)
				}
				if len(doc) == 0 {
					delete(shot, target)
					return nil
				}
			}
			text, _ := json.Marshal(doc)
			shot[target] = string(text)
		}
		return nil
	})
	return shot
}

// setAside says whether a path is where something at a target the profile ever named was moved
// aside or copied to.
func (z *fz) setAside(path string) bool {
	for named := range z.everTargets {
		if strings.HasPrefix(path, named+".pre-aqt-rig") {
			return true
		}
	}
	return false
}

// keyed says whether a target is written key by key.
func keyed(target string) bool {
	return slices.Contains([]string{".json", ".toml"}, filepath.Ext(target))
}

func diffMaps(before, after map[string]string, skip string) string {
	ignored := func(path string) bool { return skip != "" && strings.HasPrefix(path, "~/"+skip) }
	var lines []string
	for path, was := range before {
		if is, ok := after[path]; !ignored(path) && (!ok || is != was) {
			lines = append(lines, fmt.Sprintf("  %s: %q is now %q", path, was, is))
		}
	}
	for path, is := range after {
		if _, ok := before[path]; !ignored(path) && !ok {
			lines = append(lines, fmt.Sprintf("  %s: new, %q", path, is))
		}
	}
	slices.Sort(lines)
	return strings.Join(lines, "\n")
}
