package generated

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/Aquitano/aqt-rig/internal/doc"
	"github.com/Aquitano/aqt-rig/internal/engine"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/state"
)

// A generated file is a store of the engine. A file written key by key has an address per leaf,
// named by doc.Key of its path; a text file has one address, "", its content. Values are
// *doc.Value as the format holds them, nil for nothing, and a text file's content is a string.

// target is where a store writes: the file in the home folder, and what was found there.
type target struct {
	env   Env
	path  string
	found links.Found
	// seen is the entry at the path as the run read it, and live the content it read there.
	seen    links.Entry
	live    string
	hasLive bool
	// now is the content the second compare read, which every write is made from.
	now    []byte
	hasNow bool
	// secret says the run writes a value that comes from a secret into the file.
	secret bool
	// aside is where a folder in the way goes, chosen before the records are saved so they name
	// it, and tried says the write began. moved is where the folder went, and written says the
	// write happened.
	aside   string
	tried   bool
	moved   string
	written bool
	removed bool
	// copies says the write first copies the file as it is beside it, and copy is where it went.
	copies bool
	copy   string
}

// movedTo is where the records say a folder in the way went: where it went, or, before the write
// began, where it will go.
func (t *target) movedTo() string {
	if t.tried {
		return t.moved
	}
	return cmp.Or(t.moved, t.aside)
}

// marks says whether the records mark the file, given whether they did before the run. A run
// that writes a value from a secret marks it in the save before the write, so a run cut off
// there leaves the mark, and a write that failed takes it back. A file the run removed is gone,
// and its mark with it.
func (t *target) marks(marked bool) bool {
	return marked && !t.removed || t.secret && (!t.tried || t.written)
}

// beforeMove runs between the look at where a folder in the way goes and its move; tests take
// the path there.
var beforeMove = func() {}

// put writes content to the target, replacing what someone agreed to replace there.
func (t *target) put(content []byte) error {
	if err := links.Reach(t.path, t.env.Home, t.env.Repo); err != nil {
		return fmt.Errorf("%s: %w", t.path, err)
	}
	found := links.Inspect(t.path, t.env.Repo, t.env.Recorded)
	if inTheWay(found) {
		if !approved(t.env, t.path, found) {
			return &inTheWayError{found}
		}
		// The rename into place replaces a link to a file, and a failed write leaves it. Only a
		// folder, or a link to one, has to go first.
		if info, err := os.Stat(t.path); err == nil && info.IsDir() {
			if err := t.clear(found); err != nil {
				return err
			}
			// Nothing is left there, so a file an app puts there meanwhile is its own.
			found = links.Found{Kind: links.Nothing}
		}
	}
	if t.copies {
		if found.Kind != links.RealFile {
			return engine.ErrChanged
		}
		copied, err := keepCopy(t.path)
		if err != nil {
			return fmt.Errorf("copy %s before the first write: %w", t.path, err)
		}
		t.copy = copied
	}
	if err := writeFile(t.path, content, func() error { return t.unchanged(found) }); err != nil {
		if t.copy != "" {
			err = errors.Join(err, os.Remove(t.copy))
			t.copy = ""
		}
		return err
	}
	t.written = true
	return nil
}

// beforeReplace runs right before the last look at the target; tests change the file there.
var beforeReplace = func() {}

// unchanged is the last look before the new content takes the target's place. Copying the file and
// flushing the new content take long enough for an app to save its own, which is engine.ErrChanged.
func (t *target) unchanged(found links.Found) error {
	beforeReplace()
	if links.Inspect(t.path, t.env.Repo, t.env.Recorded) != found {
		return engine.ErrChanged
	}
	now, hasNow, err := t.read()
	if err != nil {
		return err
	}
	if hasNow != t.hasNow || !bytes.Equal(now, t.now) {
		return engine.ErrChanged
	}
	return nil
}

// keepCopy copies the real file at path as it is, with its mode, to the free .pre-aqt-rig path
// beside it, never over anything there, and returns that path. A file that is no longer the one
// it looked at is engine.ErrChanged.
func keepCopy(path string) (string, error) {
	seen, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	// Opening a FIFO or a dangling link would block or fail before the check below could say it changed.
	if !seen.Mode().IsRegular() {
		return "", engine.ErrChanged
	}
	original, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = original.Close() }()
	info, err := original.Stat()
	if err != nil {
		return "", err
	}
	if !os.SameFile(seen, info) {
		return "", engine.ErrChanged
	}
	data, err := io.ReadAll(original)
	if err != nil {
		return "", err
	}
	copied := links.FreeBackup(path + ".pre-aqt-rig")
	file, keep, err := state.CreateLike(copied, original)
	if err != nil {
		return "", err
	}
	_, err = file.Write(data)
	if err == nil {
		err = file.Chmod(info.Mode().Perm())
	}
	if err == nil {
		err = keep()
	}
	if err == nil {
		err = file.Sync()
	}
	if err := errors.Join(err, file.Close()); err != nil {
		return "", errors.Join(err, os.Remove(copied))
	}
	return copied, nil
}

// clear takes a folder, or a link to one, out of the way. A folder moves to exactly the path the
// records name, and stays when that path is taken: another free path is one no record names.
func (t *target) clear(found links.Found) error {
	if found.Kind != links.RealFolder {
		return os.Remove(t.path)
	}
	if links.Exists(t.aside) {
		return fmt.Errorf("%s: %s is taken, so the folder in the way stays", t.path, t.aside)
	}
	beforeMove()
	if err := os.Rename(t.path, t.aside); err != nil {
		return err
	}
	t.moved = t.aside
	return nil
}

// remove removes the target, for a store that gives back a file aqt-rig created.
func (t *target) remove() error {
	if err := links.Reach(t.path, t.env.Home, t.env.Repo); err != nil {
		return fmt.Errorf("%s: %w", t.path, err)
	}
	if err := os.Remove(filepath.Clean(t.path)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	t.removed = true
	return nil
}

// reached runs at each point of a store's run where a run may be cut off; tests end the run there.
var reached = func(engine.Point) {}

// points is a store whose run calls reached after the records with before are saved, after the
// store is written, and after base is saved.
type points struct {
	engine.Store[*doc.Value]
	written bool
}

func (p *points) Write() error {
	if err := p.Store.Write(); err != nil {
		return err
	}
	p.written = true
	reached(engine.Written)
	return nil
}

func (p *points) saving(save engine.Saver[*doc.Value]) engine.Saver[*doc.Value] {
	return func(records engine.Records[*doc.Value]) error {
		if err := save(records); err != nil {
			return err
		}
		if p.written {
			reached(engine.Based)
		} else {
			reached(engine.Claimed)
		}
		return nil
	}
}

// beforeWrite runs right before the second compare; tests change the file there, as an app might.
var beforeWrite = func() {}

// reread is the target's content now, for the second compare before a write. A link becomes a
// real file only while it is the entry the run read and points to the content the run read, so
// any other link there, or other content behind it, is ErrChanged.
func (t *target) reread() ([]byte, bool, error) {
	t.tried = true
	beforeWrite()
	data, hasNow, err := t.read()
	if err != nil {
		return nil, false, err
	}
	t.now, t.hasNow = data, hasNow
	link := t.found.Kind == links.Replaceable || t.found.Kind == links.OtherLink
	if link && (!t.seen.Unchanged() || t.hasLive && (!hasNow || string(data) != t.live)) {
		return nil, false, engine.ErrChanged
	}
	return data, hasNow, nil
}

func (t *target) read() ([]byte, bool, error) {
	if info, err := os.Stat(t.path); err == nil && info.IsDir() {
		return nil, false, nil
	}
	data, err := os.ReadFile(t.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	return data, err == nil, err
}

// keyStore is a file written key by key.
type keyStore struct {
	*target
	format doc.Format
	// created says the file did not exist before aqt-rig first wrote it.
	created bool
	// tree is the leaves of the file as it was read, and after the tree with the staged changes
	// made.
	tree    *doc.Value
	after   *doc.Value
	paths   map[string]doc.Path
	changes []doc.Change
}

func newKeyStore(t *target, src source) (*keyStore, error) {
	tree, err := doc.Parse(src.format, []byte(src.live))
	if err != nil && src.secret {
		return nil, fmt.Errorf("the file does not parse as %s; the parser's message is not shown, since it may quote a secret the file holds", src.format)
	}
	if err != nil {
		return nil, err
	}
	return &keyStore{target: t, format: src.format, created: src.created, tree: tree, after: doc.Clone(tree), paths: src.paths}, nil
}

func (s *keyStore) Equal(a, b *doc.Value) bool { return doc.Equal(a, b) }
func (s *keyStore) Nothing() *doc.Value        { return nil }

func (s *keyStore) Look(key string) (*doc.Value, bool) {
	return doc.Look(s.after, s.paths[key])
}

func (s *keyStore) Stage(key string, value *doc.Value) {
	change := doc.Change{Path: s.paths[key], Value: value}
	change.Apply(s.after)
	s.changes = append(s.changes, change)
}

// content is the file with the staged changes made, every other byte kept, or nil when the file
// goes: aqt-rig created it, and the changes leave no key and no comment in it.
func (s *keyStore) content(live []byte, hasLive bool) ([]byte, error) {
	if !hasLive && s.format == doc.JSON {
		live = []byte("{}\n")
	}
	out, err := doc.Edit(s.format, live, s.changes)
	if err != nil || !s.created || !hasLive || len(s.changes) == 0 {
		return out, err
	}
	if left := bytes.Join(bytes.Fields(bytes.TrimPrefix(out, []byte("\uFEFF"))), nil); len(left) == 0 || s.format == doc.JSON && string(left) == "{}" {
		return nil, nil
	}
	return out, nil
}

// Write compares again: every path it writes must hold what the file held there when it was
// decided. An app's change to another key does not stop it.
func (s *keyStore) Write() error {
	now, hasNow, err := s.reread()
	if err != nil {
		return err
	}
	tree, err := doc.Parse(s.format, now)
	if err != nil {
		return fmt.Errorf("%w: %w", engine.ErrChanged, err)
	}
	for _, c := range s.changes {
		was, wasBlocked := doc.Look(s.tree, c.Path)
		is, isBlocked := doc.Look(tree, c.Path)
		if hasNow != s.hasLive || wasBlocked != isBlocked || !doc.Equal(was, is) {
			return engine.ErrChanged
		}
	}
	content, err := s.content(now, hasNow)
	switch {
	case err != nil:
		return err
	case content == nil:
		return s.remove()
	}
	return s.put(content)
}

// textStore is a file written whole: one address, its content.
type textStore struct {
	*target
	next   *doc.Value
	staged bool
}

func text(content string) *doc.Value { return &doc.Value{Kind: doc.String, Text: content} }

func (s *textStore) Equal(a, b *doc.Value) bool {
	if a == nil || b == nil {
		return a == b
	}
	return normalizeNewlines(a.Text) == normalizeNewlines(b.Text)
}
func (s *textStore) Nothing() *doc.Value { return nil }

func (s *textStore) Look(string) (*doc.Value, bool) {
	if s.staged {
		return s.next, false
	}
	if !s.hasLive {
		return nil, false
	}
	return text(s.live), false
}

func (s *textStore) Stage(_ string, value *doc.Value) { s.next, s.staged = value, true }

// Write compares again, then writes the content, or removes the file when what it gives back is
// nothing.
func (s *textStore) Write() error {
	now, hasNow, err := s.reread()
	if err != nil {
		return err
	}
	if hasNow != s.hasLive || normalizeNewlines(string(now)) != normalizeNewlines(s.live) {
		return engine.ErrChanged
	}
	if s.next != nil {
		return s.put([]byte(s.next.Text))
	}
	return s.remove()
}
