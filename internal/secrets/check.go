package secrets

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/generated"
	"github.com/Aquitano/aqt-rig/internal/values"
)

// Report is what check found. Unchecked says why the values were not checked against their
// types, which needs a key that can decrypt them.
type Report struct {
	Undeclared []string
	Undefined  []Undefined
	Broken     map[string]string
	// Problems are what kept Varlock from reading values this machine can decrypt.
	Problems  []string
	Unchecked string
}

// Undefined are the names a profile's templates use that nothing defines.
type Undefined struct {
	Profile string
	Names   []string
}

// Failed says whether the report holds a problem.
func (r Report) Failed() bool {
	return len(r.Undeclared)+len(r.Undefined)+len(r.Broken)+len(r.Problems) > 0
}

// Check compares the names the repo uses with the names it declares, and the values with their
// types when this machine can decrypt them. Only a failed decryption by SOPS leaves the values
// unchecked; any other problem Varlock has with them fails the check.
func (t Tools) Check(ctx context.Context) (Report, error) {
	var loaded Loaded
	if _, err := os.Stat(filepath.Join(t.Repo, Schema)); err == nil {
		if loaded, err = t.Load(ctx); err != nil {
			return Report{}, err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return Report{}, err
	}
	stored, err := Names(t.Repo)
	if err != nil {
		return Report{}, err
	}
	var report Report
	for _, name := range stored {
		if !slices.Contains(loaded.Names, name) {
			report.Undeclared = append(report.Undeclared, name)
		}
	}
	if report.Undefined, err = undefined(t.Repo, loaded.Names); err != nil {
		return Report{}, err
	}
	if len(stored) == 0 || loaded.Names == nil {
		return report, nil
	}
	values, unread := t.Decrypt(ctx)
	switch {
	case errors.Is(unread, command.ErrNotFound):
		return Report{}, unread
	case errors.Is(unread, ErrCannotDecrypt):
		report.Unchecked = unread.Error()
	case unread != nil:
		report.Problems = []string{unread.Error()}
	default:
		checked, err := t.Validate(ctx, values)
		if err != nil {
			return Report{}, err
		}
		report.Broken, report.Problems = checked.Broken, checked.Root
	}
	return report, nil
}

func undefined(repo string, schema []string) ([]Undefined, error) {
	profiles, err := config.Profiles(repo)
	if err != nil {
		return nil, err
	}
	example, err := values.ExampleNames(repo)
	if err != nil {
		return nil, err
	}
	var found []Undefined
	for _, profile := range slices.Sorted(maps.Keys(profiles)) {
		plan, err := config.Load(repo, profile, "")
		if err != nil {
			return nil, err
		}
		defined := map[string]string{"os": string(plan.OS), "user": ""}
		for _, name := range slices.Concat(schema, example, slices.Collect(maps.Keys(plan.Vars))) {
			defined[name] = ""
		}
		if missing := generated.MissingValues(generated.Files(plan), defined); len(missing) > 0 {
			found = append(found, Undefined{Profile: profile, Names: missing})
		}
	}
	return found, nil
}
