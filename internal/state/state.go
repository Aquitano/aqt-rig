// Package state is what aqt-rig remembers per machine, in one folder under the home folder.
package state

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// State is the remembered result of earlier runs. Later phases add their own fields.
type State struct {
	// Links are the links apply made and found in place on its last run.
	Links []Link       `json:"links,omitempty"`
	Apply *ApplyResult `json:"apply,omitempty"`
}

// Link is a link in the home folder that aqt-rig made. Both paths are absolute.
type Link struct {
	Path   string `json:"path"`
	Source string `json:"source"`
}

// ApplyResult is how the last apply ended.
type ApplyResult struct {
	At         time.Time `json:"at"`
	Unattended bool      `json:"unattended"`
	// Failed names what failed: steps, files, links, skills.
	Failed []string `json:"failed,omitempty"`
	// HeldBack lists the uncommitted files that made an unattended apply hold back.
	HeldBack []string `json:"held_back,omitempty"`
}

// Store is the state folder of one home folder.
type Store struct {
	dir string
}

// Open returns the store under home. Nothing is created until something is saved.
func Open(home string) Store {
	return Store{filepath.Join(home, ".local", "state", "aqt-rig")}
}

func (s Store) Dir() string { return s.dir }

func (s Store) file() string { return filepath.Join(s.dir, "state.json") }

// Load reads the state. A machine where aqt-rig never ran has an empty one.
func (s Store) Load() (State, error) {
	var st State
	data, err := os.ReadFile(s.file())
	if errors.Is(err, fs.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	return st, json.Unmarshal(data, &st)
}

// Save replaces the state.
func (s Store) Save(st State) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return s.write(s.file(), append(data, '\n'))
}

// Base is the text a generated file rendered to last time, and whether there is one.
func (s Store) Base(name string) (string, bool, error) {
	data, err := os.ReadFile(s.basePath(name))
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return string(data), true, nil
}

// SetBase remembers what a generated file rendered to. It may hold secrets.
func (s Store) SetBase(name, text string) error {
	return s.write(s.basePath(name), []byte(text))
}

func (s Store) basePath(name string) string {
	return filepath.Join(s.dir, "bases", name)
}

// write replaces a file in the store atomically, creating the folders with mode 0700.
func (s Store) write(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	_, writeErr := temp.Write(data)
	closeErr := temp.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		_ = os.Remove(temp.Name())
		return err
	}
	if err := os.Rename(temp.Name(), path); err != nil {
		_ = os.Remove(temp.Name())
		return err
	}
	return nil
}
