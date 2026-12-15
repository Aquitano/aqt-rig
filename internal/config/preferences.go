package config

import (
	"crypto/sha256"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/Aquitano/aqt-rig/internal/doc"
)

const PreferencesDir = "preferences"

func decodeSync(fields []Member) (Value, error) {
	mode, _ := fields[0].Value.Text()
	v, choices := fields[1].Value, fields[2].Value
	if mode != "sync" || choices.Kind != List || v.Kind != Literal {
		return Value{}, errors.New("sync needs a literal and a list of choices")
	}
	v.Mode = Sync
	for _, choice := range choices.Items {
		s, ok := choice.Text()
		if !ok || choice.Mode != "" {
			return Value{}, errors.New("sync choices must be literal strings")
		}
		v.Choices = append(v.Choices, s)
	}
	if !v.Allows(v.Shape()) {
		return Value{}, errors.New("sync needs a boolean or a default in its list of choices")
	}
	return v, nil
}

func (v Value) Allows(live *doc.Value) bool {
	if live == nil || v.Mode != Sync {
		return false
	}
	if len(v.Choices) == 0 {
		return live.Kind == doc.Bool
	}
	return live.Kind == doc.String && slices.Contains(v.Choices, live.Text)
}

// Preference is the only content automatic capture can write into the repository.
type Preference struct {
	Target string         `json:"target"`
	Key    doc.Path       `json:"key"`
	Value  jsontext.Value `json:"value"`
}

func (p Preference) File() string {
	return fmt.Sprintf("%s/%x.json", PreferencesDir, sha256.Sum256([]byte(p.Target+"\x00"+doc.Key(p.Key))))
}

func (p *Plan) loadPreferences(files tree) *Error {
	for _, c := range p.Of(FileCall) {
		if _, ok := c.Format.KeyWise(); !ok {
			continue
		}
		if err := p.loadSettings(files, c.Target, nil, c.Doc); err != nil {
			return err
		}
	}
	return nil
}

func (p *Plan) loadSettings(files tree, target string, key doc.Path, object Value) *Error {
	for i := range object.Members {
		m := &object.Members[i]
		path := append(slices.Clone(key), m.Key)
		if m.Value.Mode == Sync {
			pref := Preference{Target: target, Key: path}
			p.Inputs = append(p.Inputs, pref.File())
			if err := m.Value.loadPreference(files, pref); err != nil {
				return &Error{Path: pref.File(), Message: err.Error()}
			}
		} else if err := p.loadSettings(files, target, path, m.Value); err != nil {
			return err
		}
	}
	return nil
}

func (v *Value) loadPreference(files tree, expected Preference) error {
	repo, name := files.repo, expected.File()
	if err := files.checkPreferenceEntry(name); err != nil {
		return err
	}
	dir, err := os.Lstat(filepath.Join(repo, PreferencesDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil || !dir.IsDir() {
		return errors.New("preferences must be a real folder")
	}
	path := filepath.Join(repo, filepath.FromSlash(name))
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 65536 {
		return errors.New("expected a regular preference file up to 64 KiB")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var pref Preference
	if json.Unmarshal(data, &pref, json.RejectUnknownMembers(true)) != nil || pref.Target != expected.Target || !slices.Equal(pref.Key, expected.Key) {
		return errors.New("invalid preference or wrong destination")
	}
	value, err := doc.FromJSON(pref.Value)
	if err != nil || !v.Allows(value) {
		return errors.New("preference outside the declared choices")
	}
	v.Raw = pref.Value
	v.Preference = name
	return nil
}

func (files tree) checkPreferenceEntry(name string) error {
	// The hook copies only regular files. Check the original Git entries before
	// interpreting a missing file in that snapshot as an unset preference.
	if dir, ok := files.listed[PreferencesDir]; ok && dir.kind != folderEntry {
		return errors.New("preferences must be a real folder")
	}
	if file, ok := files.listed[name]; ok && file.kind != fileEntry {
		return errors.New("expected a regular preference file up to 64 KiB")
	}
	return nil
}
