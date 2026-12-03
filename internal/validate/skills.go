package validate

import (
	"bytes"
	"encoding/json"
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

// skillProfiles checks skill-profiles.json: each agent may hold only exclude, a list of strings,
// and requires may name only skills under the shared skills folder, each with a string.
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
				r.decode(new(string), "requires: "+skill+": expected a string")
			})
			return
		}
		r.object(key+": ", func(field string) {
			if field != "exclude" {
				r.add(r.line(), key+": unknown key "+field+config.Suggest(field, []string{"exclude"}))
				r.skip()
				return
			}
			r.exclude(key + ": exclude: ")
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
	r.token()
	for !r.stopped && r.dec.PeekKind() == '"' {
		token, err := r.dec.ReadToken()
		if err != nil {
			r.fail(err)
			return
		}
		member(token.String())
	}
	r.token()
}

// exclude reads an exclude list and reports each item that is not a string on its line.
func (r *profileReader) exclude(prefix string) {
	if r.stopped {
		return
	}
	if r.dec.PeekKind() != '[' {
		r.decode(new([]string), prefix+"expected a list of strings")
		return
	}
	r.token()
	for !r.stopped && r.dec.PeekKind() != ']' {
		r.decode(new(string), prefix+"expected a string")
	}
	r.token()
}

// decode reads the next value into target as skills.Load does, so it accepts what the loader
// accepts, and puts a value that does not fit on the line where it starts.
func (r *profileReader) decode(target any, message string) {
	if r.stopped {
		return
	}
	value, err := r.dec.ReadValue()
	if err != nil {
		r.fail(err)
		return
	}
	if json.Unmarshal(value, target) != nil {
		r.add(r.lineAt(r.dec.InputOffset()-int64(len(value))), message)
	}
}

func (r *profileReader) token() {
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
