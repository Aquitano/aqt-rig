package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/Aquitano/aqt-rig/internal/doc"
)

// PreferencesDir is the folder of the repo that holds the shared value of each key sync() wraps,
// one file each, as sync commits it.
const PreferencesDir = "preferences"

// maxPreference bounds the size of a preference file: one boolean or one of a few choices.
const maxPreference = 4 << 10

// Preference is what the file of a key sync() wraps holds: the file and key it is for, and the
// value every machine shares.
type Preference struct {
	Target string         `json:"target"`
	Key    []string       `json:"key"`
	Value  jsontext.Value `json:"value"`
}

// PreferenceFile is the slash path in the repo of the file that holds the shared value of key in
// the file target.
func PreferenceFile(target string, key []string) string {
	sum := sha256.Sum256([]byte(target + "\x00" + doc.Key(key)))
	return PreferencesDir + "/" + hex.EncodeToString(sum[:12]) + ".json"
}

// Encode is the content of the preference's file. It fails when the file would be too long to
// read back, a carriage return before each newline counted, as git may write one there.
func (p Preference) Encode() ([]byte, error) {
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return nil, err
	}
	data = append(data, '\n')
	if size := len(data) + bytes.Count(data, []byte("\n")); size > maxPreference {
		return nil, fmt.Errorf("would be %d bytes long, where a preference file holds at most %d", size, maxPreference)
	}
	return data, nil
}

// withPreferences is calls with each key that sync() wraps set to the value its file in the repo
// holds, where there is one, and the files of those keys, there or not. It copies what it
// changes, so the calls it was given stay as they were.
func withPreferences(files tree, calls []Call) ([]Call, []preferenceFile, Errors) {
	out := slices.Clone(calls)
	var read []preferenceFile
	var list Errors
	captures := map[string][]byte{}
	for i, c := range out {
		if _, keyWise := c.Format.KeyWise(); c.Kind != FileCall || !keyWise {
			continue
		}
		var problem *Error
		out[i].Doc = c.Doc.withPreferences(nil, func(key []string, v Value) Value {
			shared, file, err := files.preference(c.Target, key, v)
			switch {
			case err != nil && problem == nil:
				problem = &Error{Path: filepath.Join(files.repo, filepath.FromSlash(file.name)), Message: fmt.Sprintf("is the shared value of %s in %s at %s, and %v", doc.Path(key), c.What(), c.At.Short(), err)}
			case err == nil:
				if err := capturePreference(captures, file); err != nil {
					if problem == nil {
						problem = &Error{
							Path:    filepath.Join(files.repo, filepath.FromSlash(file.name)),
							Message: err.Error(),
						}
					}
				}
				read = append(read, file)
			}
			return shared
		})
		if problem != nil {
			list = append(list, problem)
		}
	}
	return out, read, list
}

func capturePreference(captures map[string][]byte, file preferenceFile) error {
	if previous, seen := captures[file.name]; seen && !bytes.Equal(previous, file.data) {
		return errors.New("was read with two different contents while rig.ts was being read")
	}
	captures[file.name] = slices.Clone(file.data)
	return nil
}

// withPreferences is v with each leaf that sync() wraps set by shared, copied where it changes.
func (v Value) withPreferences(key []string, shared func(key []string, v Value) Value) Value {
	switch {
	case v.Mode == Sync:
		return shared(key, v)
	case v.Kind != Object:
		return v
	}
	members := slices.Clone(v.Members)
	for i, m := range members {
		members[i].Value = m.Value.withPreferences(append(slices.Clone(key), m.Key), shared)
	}
	v.Members = members
	return v
}

// preferenceFile is the file of a shared value and what it held, nil when it was not there.
type preferenceFile struct {
	name string
	data []byte
}

// preference is v set to the value the file of key holds, where there is one, and that file.
// The file has to be a regular file that names this target and key, and holds a value v allows.
func (t tree) preference(target string, key []string, v Value) (Value, preferenceFile, error) {
	file := preferenceFile{name: PreferenceFile(target, key)}
	path := filepath.Join(t.repo, filepath.FromSlash(file.name))
	there, regular := t.regular(path)
	switch {
	case !there:
		return v, file, nil
	case !regular:
		return v, file, errors.New("is no file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return v, file, err
	}
	file.data = data
	var p Preference
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var rest jsontext.Value
	if len(data) > maxPreference || decoder.Decode(&p) != nil || !errors.Is(decoder.Decode(&rest), io.EOF) || p.Target != target || !slices.Equal(p.Key, key) {
		return v, file, errors.New("does not name that file and key")
	}
	value, err := doc.FromJSON(p.Value)
	if err != nil || !v.Allows(value) {
		return v, file, fmt.Errorf("holds %s, which sync() there does not allow", p.Value)
	}
	v.Raw = slices.Clone(p.Value)
	return v, file, nil
}

// regular says whether p is there, and whether it is a regular file, not a link or a folder.
func (t tree) regular(p string) (there, regular bool) {
	if t.listed == nil {
		info, err := os.Lstat(p)
		return !errors.Is(err, fs.ErrNotExist), err == nil && info.Mode().IsRegular()
	}
	rel, ok := t.relative(p)
	e, listed := t.listed[rel]
	return ok && listed, ok && listed && e.kind == fileEntry
}
