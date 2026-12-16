package config

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/doc"
)

// CallKind is what a call on the machine asks for.
type CallKind string

const (
	LinkCall  CallKind = "link"
	FileCall  CallKind = "file"
	StepCall  CallKind = "step"
	CleanCall CallKind = "clean"
)

// FileFormat is how a file's parts combine and how aqt-rig writes it.
type FileFormat string

const (
	JSONFile      FileFormat = "json"
	TOMLFile      FileFormat = "toml"
	INIFile       FileFormat = "ini"
	GitconfigFile FileFormat = "gitconfig"
	TextFile      FileFormat = "text"
)

// Object is the format whose rules for names and values the object a part sets follows, and
// false for a text file, whose part is its content.
func (f FileFormat) Object() (doc.Format, bool) {
	switch f {
	case JSONFile, TOMLFile, INIFile, GitconfigFile:
		return doc.Format(f), true
	case TextFile:
	}
	return "", false
}

// KeyWise is the format internal/doc reads and edits a file of this format in, key by key, and
// false for a file aqt-rig writes whole: a text file, and an INI or git config file, which it
// writes from its object.
func (f FileFormat) KeyWise() (doc.Format, bool) {
	switch f {
	case JSONFile, TOMLFile:
		return doc.Format(f), true
	case INIFile, GitconfigFile, TextFile:
	}
	return "", false
}

// Site is where rig.ts made a call: file:line:column, with the file as a slash path in the repo.
type Site string

// File is the slash path of the file that made the call.
func (s Site) File() string {
	file, _, _ := s.split()
	return file
}

// Line is the line that made the call, or 0.
func (s Site) Line() int {
	_, line, _ := s.split()
	return line
}

// Short is the site without its column, as a problem names it.
func (s Site) Short() string {
	file, line, ok := s.split()
	if !ok {
		return string(s)
	}
	return file + ":" + strconv.Itoa(line)
}

func (s Site) split() (string, int, bool) {
	rest, _, ok := cutLast(string(s))
	if !ok {
		return string(s), 0, false
	}
	file, lineText, ok := cutLast(rest)
	line, err := strconv.Atoi(lineText)
	if !ok || err != nil {
		return string(s), 0, false
	}
	return file, line, true
}

func cutLast(s string) (string, string, bool) {
	i := strings.LastIndexByte(s, ':')
	if i < 0 {
		return s, "", false
	}
	return s[:i], s[i+1:], true
}

// Condition holds on a machine where the value Ref names equals Is.
type Condition struct {
	Ref Ref
	Is  Value
}

func (c Condition) String() string {
	return c.Ref.String() + ".is(" + c.Is.String() + ")"
}

// ActionKind is a check or a command of a step.
type ActionKind string

const (
	IsLink    ActionKind = "isLink"
	Exists    ActionKind = "exists"
	OnPath    ActionKind = "onPath"
	Unchanged ActionKind = "unchanged"
	Shell     ActionKind = "shell"
	Pwsh      ActionKind = "pwsh"
	Script    ActionKind = "script"
	Installer ActionKind = "installer"
	Download  ActionKind = "download"
)

var actionKinds = []ActionKind{IsLink, Exists, OnPath, Unchanged, Shell, Pwsh, Script, Installer}

// Action is a step's check or its command. Arg is the path, command name or URL, or the text of a
// shell or pwsh command as the owner wrote it.
type Action struct {
	Kind ActionKind
	Arg  string
	File *DownloadSpec `json:",omitempty"`
}

type DownloadSpec struct {
	URL        string `json:"url"`
	SHA256     string `json:"sha256"`
	Target     string `json:"target"`
	Executable bool   `json:"executable"`
}

func parseDownload(value json.RawMessage) (Action, error) {
	var file DownloadSpec
	if err := json.Unmarshal(value, &file); err != nil {
		return Action{}, fmt.Errorf("download(): %w", err)
	}
	u, err := url.Parse(file.URL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return Action{}, errors.New("download() needs an HTTPS URL without credentials or a fragment")
	}
	if _, err := hex.DecodeString(file.SHA256); err != nil || len(file.SHA256) != 64 {
		return Action{}, errors.New("download() needs a SHA-256 of 64 hex digits")
	}
	file.SHA256 = strings.ToLower(file.SHA256)
	name, home := strings.CutPrefix(file.Target, "~/")
	if !home || !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, ":\\\x00") {
		return Action{}, errors.New("download() needs a file under ~/ without . or .. in its path")
	}
	arg := fmt.Sprintf("%s to %s (sha256 %s, executable %t)", file.URL, file.Target, file.SHA256, file.Executable)
	return Action{Kind: Download, Arg: arg, File: &file}, nil
}

// Call is one call rig.ts made on the machine of a profile.
type Call struct {
	ID   string
	Kind CallKind
	At   Site
	// Via are the calls that led to this one from the profile, innermost first.
	Via []Site
	// When are the conditions of the m.when calls around this one, all of which must hold.
	When []Condition

	// Target is the path in the home folder of a link or a file.
	Target string
	// Source is a link's file or folder of the repo, as a slash path from the root.
	Source string
	Format FileFormat
	// Doc is what a part of a file sets.
	Doc Value
	// Sync marks the source of a link for sync to commit by itself.
	Sync bool

	// Name, Env, Check, Run and Undo belong to a step. Env names the public values of the machine
	// its check and commands get in their environment. Undo is a shell or pwsh command, or nil.
	// Interactive is a step whose Run needs a person at the terminal.
	Name        string
	Env         map[string]Value
	Check       Action
	Run         Action
	Undo        *Action
	StrictUndo  bool `json:",omitempty"`
	Interactive bool `json:",omitempty"`

	Folders []string
}

// What names the call as its problems and output do: link ~/.x, file ~/.x, step git.
func (c Call) What() string {
	switch c.Kind {
	case LinkCall, FileCall:
		return string(c.Kind) + " " + c.Target
	case StepCall:
		return "step " + c.Name
	case CleanCall:
		folders := make([]string, len(c.Folders))
		for i, folder := range c.Folders {
			folders[i] = planPath(folder)
		}
		return "clean " + strings.Join(folders, ", ")
	}
	return c.ID
}

func planPath(path string) string {
	if strings.ContainsAny(path, ",\"\r\n\t") {
		return strconv.Quote(path)
	}
	return path
}

// Refs lists the values of the machine the call names, in its conditions as well.
func (c Call) Refs() []Ref {
	return append(c.Doc.Refs(), c.OutsideContent()...)
}

// OutsideContent lists the values of the machine the call names outside a file's content, where
// only a public value may go: in its conditions, their fallbacks included, and in a step's env.
func (c Call) OutsideContent() []Ref {
	var refs []Ref
	for _, condition := range c.When {
		refs = append(refs, Value{Kind: Reference, Ref: &condition.Ref}.Refs()...)
	}
	for _, name := range slices.Sorted(maps.Keys(c.Env)) {
		refs = append(refs, c.Env[name].Refs()...)
	}
	return refs
}

type rawCall struct {
	ID          string                     `json:"id"`
	Kind        CallKind                   `json:"kind"`
	At          Site                       `json:"at"`
	Via         []Site                     `json:"via"`
	When        []json.RawMessage          `json:"when"`
	Target      string                     `json:"target"`
	Source      string                     `json:"source"`
	Format      FileFormat                 `json:"format"`
	Doc         json.RawMessage            `json:"doc"`
	Sync        bool                       `json:"sync"`
	Name        string                     `json:"name"`
	Env         map[string]json.RawMessage `json:"env"`
	Check       json.RawMessage            `json:"check"`
	Run         json.RawMessage            `json:"run"`
	Undo        json.RawMessage            `json:"undo"`
	StrictUndo  bool                       `json:"strictUndo"`
	Interactive bool                       `json:"interactive"`
	Folders     []string                   `json:"folders"`
}

func (raw rawCall) call() (Call, error) {
	c := Call{
		ID: idSpelling(raw.ID), Kind: raw.Kind, At: raw.At, Via: raw.Via, Target: oneSpelling(raw.Target), Source: raw.Source,
		Format: raw.Format, Name: raw.Name, Folders: raw.Folders, Sync: raw.Sync,
	}
	for _, when := range raw.When {
		condition, err := parseCondition(when)
		if err != nil {
			return c, fmt.Errorf("%s: when: %w", c.ID, err)
		}
		c.When = append(c.When, condition)
	}
	var err error
	switch c.Kind {
	case FileCall:
		if _, object := c.Format.Object(); !object && c.Format != TextFile {
			return c, fmt.Errorf("%s: format %q is none of json, toml, ini, gitconfig, text", c.ID, c.Format)
		}
		c.Doc, err = ParseValue(raw.Doc)
	case StepCall:
		err = c.parseStep(raw)
	case LinkCall, CleanCall:
	default:
		return c, fmt.Errorf("%s: kind %q is none of link, file, step, clean", c.ID, c.Kind)
	}
	if err != nil {
		return c, fmt.Errorf("%s: %w", c.ID, err)
	}
	return c, nil
}

// oneSpelling is the one way to write a target, so two spellings of one path are one target: no
// empty name, no "." and no "/" at the end. A ".." stays, since after a link to a folder it leads
// elsewhere than the path without it shows, and the plan loader refuses it after a name.
func oneSpelling(target string) string {
	for _, root := range []string{"~/", "/"} {
		if rest, ok := strings.CutPrefix(target, root); ok {
			names := slices.DeleteFunc(strings.Split(rest, "/"), func(name string) bool { return name == "" || name == "." })
			return root + strings.Join(names, "/")
		}
	}
	return target
}

// idSpelling is the id of a link or file call with its target in its one spelling.
func idSpelling(id string) string {
	for _, kind := range []CallKind{LinkCall, FileCall} {
		if target, ok := strings.CutPrefix(id, string(kind)+":"); ok {
			return string(kind) + ":" + oneSpelling(target)
		}
	}
	return id
}

func parseCondition(raw json.RawMessage) (Condition, error) {
	var is struct {
		Is []json.RawMessage `json:"is"`
	}
	if err := json.Unmarshal(raw, &is); err != nil || len(is.Is) != 2 {
		return Condition{}, fmt.Errorf("%s is no condition", raw)
	}
	ref, err := ParseValue(is.Is[0])
	if err != nil || ref.Kind != Reference {
		return Condition{}, fmt.Errorf("%s is no condition", raw)
	}
	literal, err := ParseValue(is.Is[1])
	if err != nil {
		return Condition{}, err
	}
	return Condition{Ref: *ref.Ref, Is: literal}, nil
}

func (c *Call) parseStep(raw rawCall) error {
	var err error
	if c.Check, err = parseAction(raw.Check); err != nil {
		return err
	}
	if c.Run, err = parseAction(raw.Run); err != nil {
		return err
	}
	c.Interactive = raw.Interactive
	if raw.Undo != nil {
		c.StrictUndo = raw.StrictUndo
		if c.Undo, err = parseUndo(raw.Undo); err != nil {
			return err
		}
	}
	for name, rawValue := range raw.Env {
		if c.Env == nil {
			c.Env = map[string]Value{}
		}
		if c.Env[name], err = ParseValue(rawValue); err != nil {
			return err
		}
	}
	return nil
}

// parseUndo reads a step's undo: a shell or pwsh command, whose text the state keeps, since the
// config may no longer hold it when it runs.
func parseUndo(raw json.RawMessage) (*Action, error) {
	undo, err := parseAction(raw)
	if err == nil && undo.Kind != Shell && undo.Kind != Pwsh {
		err = fmt.Errorf("undo takes shell`...` or pwsh`...`, not %s()", undo.Kind)
	}
	return &undo, err
}

func parseAction(raw json.RawMessage) (Action, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || len(fields) != 1 {
		return Action{}, fmt.Errorf("%s is no check or command", raw)
	}
	for key, value := range fields {
		kind := ActionKind(key)
		if kind == Download {
			return parseDownload(value)
		}
		if !slices.Contains(actionKinds, kind) {
			return Action{}, fmt.Errorf("%s is no check or command", key)
		}
		var arg string
		if err := json.Unmarshal(value, &arg); err != nil {
			return Action{}, fmt.Errorf("%s takes a text: %w", key, err)
		}
		return Action{Kind: kind, Arg: arg}, nil
	}
	return Action{}, fmt.Errorf("%s is no check or command", raw)
}
