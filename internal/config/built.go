package config

import (
	"cmp"
	"errors"
	"path/filepath"
	"sync"

	"github.com/Aquitano/aqt-rig/internal/links"
)

// EntryFile is the TypeScript a repo writes its profiles in.
const EntryFile = "rig.ts"

// Built is what running rig.ts gave: the plan as JSON and the files of the repo it loaded, by slash
// path with the bytes that ran, nil for one an import did not find, or Err when it did not build. An Err that holds an *Error is a problem on the line
// of a file, with the file as a slash path relative to the repo.
type Built struct {
	Plan  []byte
	Files map[string][]byte
	Err   error
	// Untyped says why the helper the build wrote types every value of .env.schema as public
	// text: Varlock wrote no types for it.
	Untyped error
}

// builds are what rig.ts gave in this process, by the real path of the repo, so a relative path
// and a link to the repo read the same. Every reader of the plan reads them, so a command runs
// rig.ts once, before it reads the plan.
var builds sync.Map

// UsePlan makes this process read b as what rig.ts of repo builds, until stop is called.
func UsePlan(repo string, b Built) (stop func()) {
	key := links.Canonical(repo)
	builds.Store(key, b)
	return func() { builds.Delete(key) }
}

// readPlan is what rig.ts of repo built in this process. A rig.ts that did not build, or did not
// run, is a problem, and gives nothing to read. A command does not run rig.ts while rig.yaml has
// a problem.
func readPlan(repo string, list *Errors, rigProblem bool) Built {
	entry := filepath.Join(repo, EntryFile)
	value, ok := builds.Load(links.Canonical(repo))
	switch {
	case !ok && rigProblem:
		*list = append(*list, &Error{Path: entry, Message: "not run, since rig.yaml has a problem"})
		return Built{}
	case !ok:
		*list = append(*list, &Error{Path: entry, Message: "has not run; run aqt-rig validate"})
		return Built{}
	}
	b, _ := value.(Built)
	var refused *Error
	switch {
	case errors.As(b.Err, &refused):
		message := cmp.Or(refused.Message, "does not build: "+b.Err.Error())
		*list = append(*list, &Error{Path: filepath.Join(repo, filepath.FromSlash(refused.Path)), Line: refused.Line, Message: message})
		return Built{}
	case b.Err != nil:
		*list = append(*list, &Error{Path: entry, Message: "does not build: " + b.Err.Error()})
		return Built{}
	}
	return b
}
