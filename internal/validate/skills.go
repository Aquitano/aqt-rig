package validate

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/skills"
)

// profileReader walks skill-profiles.json and keeps the line of each key it reads. It stops at
// the first syntax error.
type profileReader struct {
	path    string
	data    []byte
	dec     *jsontext.Decoder
	list    config.Errors
	stopped bool
}

// skillProfiles checks skill-profiles.json: each agent may hold only exclude, and requires
// may name only skills under the shared skills folder.
func skillProfiles(repo string) config.Errors {
	path := filepath.Join(repo, filepath.FromSlash(skills.ProfilesFile))
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	r := &profileReader{path: path, data: data, dec: jsontext.NewDecoder(bytes.NewReader(data))}
	if err != nil {
		r.add(0, err.Error())
		return r.list
	}
	known, _ := skills.Names(filepath.Join(repo, filepath.FromSlash(skills.Source)))
	r.object("", func(key string) {
		if key == "requires" {
			r.object("requires: ", func(skill string) {
				if !slices.Contains(known, skill) {
					r.add(r.line(), "requires: "+skill+" is not a skill in "+skills.Source+config.Suggest(skill, known))
				}
				r.skip()
			})
			return
		}
		r.object(key+": ", func(field string) {
			if field != "exclude" {
				r.add(r.line(), key+": unknown key "+field+config.Suggest(field, []string{"exclude"}))
			}
			r.skip()
		})
	})
	return r.list
}

// object reads an object and calls member with each key, right after the key, to read its
// value. Anything else in its place is one problem.
func (r *profileReader) object(prefix string, member func(key string)) {
	if r.stopped {
		return
	}
	if r.dec.PeekKind() != '{' {
		line := r.line()
		if r.skip(); !r.stopped {
			r.add(line, prefix+"expected an object")
		}
		return
	}
	if _, err := r.dec.ReadToken(); err != nil {
		r.fail(err)
		return
	}
	for !r.stopped && r.dec.PeekKind() == '"' {
		token, err := r.dec.ReadToken()
		if err != nil {
			r.fail(err)
			return
		}
		member(token.String())
	}
	if r.stopped {
		return
	}
	if _, err := r.dec.ReadToken(); err != nil {
		r.fail(err)
	}
}

func (r *profileReader) skip() {
	if r.stopped {
		return
	}
	if err := r.dec.SkipValue(); err != nil {
		r.fail(err)
	}
}

func (r *profileReader) fail(err error) {
	r.stopped = true
	var syntax *jsontext.SyntacticError
	if errors.As(err, &syntax) {
		r.add(r.lineAt(syntax.ByteOffset), syntax.Err.Error())
		return
	}
	r.add(r.line(), err.Error())
}

func (r *profileReader) line() int {
	return r.lineAt(r.dec.InputOffset())
}

func (r *profileReader) lineAt(offset int64) int {
	return 1 + bytes.Count(r.data[:min(offset, int64(len(r.data)))], []byte{'\n'})
}

func (r *profileReader) add(line int, message string) {
	r.list = append(r.list, &config.Error{Path: r.path, Line: line, Message: message})
}
