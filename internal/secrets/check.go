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
	if loaded.Names == nil {
		return report, nil
	}
	err = t.checkValues(ctx, &report, loaded.Names, len(stored) > 0)
	return report, err
}

// checkValues checks the stored values against the schema, or, with none stored, that the
// schema requires none.
func (t Tools) checkValues(ctx context.Context, report *Report, names []string, stored bool) error {
	values := map[string]string{}
	if stored {
		var unread error
		values, unread = t.Decrypt(ctx)
		if errors.Is(unread, command.ErrNotFound) {
			return unread
		}
		if report.noteUnread(unread) {
			return nil
		}
	}
	checked, err := t.Validate(ctx, names, values)
	if err != nil {
		return err
	}
	report.Broken = checked.Broken
	// With nothing stored, a loader that reads the encrypted file has nothing to read.
	if checked.RootFailed && stored {
		report.Problems = []string{errSchema.Error()}
	}
	return nil
}

// noteUnread records why the values could not be read, and says whether they could not: only a
// failed decryption leaves them unchecked, anything else is a problem.
func (r *Report) noteUnread(unread error) bool {
	switch {
	case unread == nil:
		return false
	case errors.Is(unread, ErrCannotDecrypt):
		r.Unchecked = unread.Error()
	default:
		r.Problems = []string{unread.Error()}
	}
	return true
}

func undefined(repo string, schema []string) ([]Undefined, error) {
	profiles, err := config.LoadProfiles(repo)
	if err != nil {
		return nil, err
	}
	example, err := values.ExampleNames(repo)
	if err != nil {
		return nil, err
	}
	var found []Undefined
	for _, profile := range slices.Sorted(maps.Keys(profiles.Named)) {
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
