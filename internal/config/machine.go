package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"

	"go.yaml.in/yaml/v4"

	"github.com/Aquitano/aqt-rig/internal/state"
)

// Machine is this machine's machine.yaml: where its repo is, which profile it uses, the id that
// names it in machines.yaml and in reports, where it reports to, whether extensions run, whose
// signatures sync requires on incoming config, and whether the timer's sync upgrades aqt-rig.
type Machine struct {
	Repo    string
	Profile string
	ID      string
	// ReportURL is where every init, sync, apply and upgrade sends this machine's status: an
	// https URL, or an http URL on this machine. Empty sends none.
	ReportURL string
	// ExtensionsOff stops this machine from installing and running the repo's extensions.
	ExtensionsOff bool
	// Signers is the absolute path of an SSH allowed signers file. When set, sync takes in a
	// change outside own skills only when a key in it signed that config. Empty checks nothing.
	Signers string
	// SelfUpgrade lets the timer's sync install the newer aqt-rig release the repo pins.
	SelfUpgrade bool
}

// MachineFile is where a home folder keeps its machine.yaml.
func MachineFile(home string) string {
	return filepath.Join(home, ".config", "aqt-rig", "machine.yaml")
}

// ReportTokenFile holds the token a report sends, one line, never printed.
func ReportTokenFile(home string) string {
	return filepath.Join(home, ".config", "aqt-rig", "report.token")
}

// LoadMachine reads machine.yaml. A missing file is an empty Machine. Any problem is an empty
// Machine and the error, so no command runs on a machine whose id it could not read.
func LoadMachine(home string) (Machine, error) {
	path := MachineFile(home)
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return Machine{}, nil
	}
	var list Errors
	top, data, p := readOneDocument(path, &list)
	// aqt-rig never writes an empty one, so a write that was cut off left it, and the settings it
	// held, such as signers, are gone. A run that took it for no settings would check no signature.
	if data != nil && len(bytes.TrimSpace(data)) == 0 {
		p.add(nil, "is empty, so the settings of this machine are lost; write them again, signers and id included, or remove the file and run aqt-rig init")
	}
	p.writtenOnce(top)
	m, p := topMapping(top, p, []string{"repo", "profile", "id", "report", "extensions", "signers", "self_upgrade"})
	repo, _ := p.in("repo").text(m["repo"])
	profile, _ := p.in("profile").text(m["profile"])
	machine := Machine{Repo: ExpandHome(repo, home), Profile: profile}
	if node, written := m["id"]; written {
		id, ok := p.in("id").text(node)
		switch {
		case absent(node):
			p.in("id").add(node, "has no value; write this machine's id or remove the line")
		case ok:
			if err := CheckID(id); err != nil {
				p.in("id").add(node, "%v", err)
			}
		}
		machine.ID = id
	}
	if !absent(m["report"]) {
		report := p.in("report").mapping(m["report"], "url")
		if url, ok := p.in("report").in("url").text(report["url"]); ok {
			if err := CheckReportURL(url); err != nil {
				p.in("report").in("url").add(report["url"], "%v", err)
			}
			machine.ReportURL = url
		} else {
			p.in("report").add(m["report"], "url is missing")
		}
	}
	machine.ExtensionsOff = p.onOrOff(m, "extensions") == "off"
	machine.SelfUpgrade = p.onOrOff(m, "self_upgrade") == "on"
	machine.Signers = signersPath(p.in("signers"), m, home)
	if len(list) > 0 {
		return Machine{}, list
	}
	return machine, nil
}

// onOrOff reads a setting that is on or off, "" when it is not written.
func (p problems) onOrOff(m mapping, key string) string {
	node, written := m[key]
	if !written {
		return ""
	}
	value, ok := p.in(key).text(node)
	if (ok || absent(node)) && value != "on" && value != "off" {
		p.in(key).add(node, "%q is neither on nor off", value)
	}
	return value
}

// signersPath reads the path of the allowed signers file, "" when it is not written. It has to be
// absolute or start with ~/, since sync runs in whatever folder the timer starts it in.
func signersPath(p problems, m mapping, home string) string {
	node, written := m["signers"]
	if !written {
		return ""
	}
	value, ok := p.text(node)
	path := ExpandHome(value, home)
	if (ok || absent(node)) && !filepath.IsAbs(path) {
		p.add(node, "%q is not an absolute path or one that starts with ~/", value)
	}
	return path
}

// SaveMachine writes machine.yaml and reports whether it changed. An unchanged file is not
// rewritten.
func SaveMachine(home string, machine Machine) (bool, error) {
	fields := map[string]any{"repo": machine.Repo, "profile": machine.Profile}
	if machine.ID != "" {
		fields["id"] = machine.ID
	}
	if machine.ReportURL != "" {
		fields["report"] = map[string]string{"url": machine.ReportURL}
	}
	if machine.ExtensionsOff {
		fields["extensions"] = "off"
	}
	if machine.Signers != "" {
		fields["signers"] = machine.Signers
	}
	if machine.SelfUpgrade {
		fields["self_upgrade"] = "on"
	}
	data, err := yaml.Marshal(fields)
	if err != nil {
		return false, err
	}
	path := MachineFile(home)
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
		return false, nil
	}
	return true, writePrivate(path, data)
}

// writtenOnce adds every anchor, alias and key written twice in node, so each setting is read as
// it is written and no setting hides behind another; reading as a mapping would settle them
// silently.
func (p problems) writtenOnce(node *yaml.Node) {
	if node == nil {
		return
	}
	if node.Anchor != "" || node.Kind == yaml.AliasNode {
		p.add(node, "an anchor or alias, which %s does not take", filepath.Base(p.path))
	}
	seen := map[string]bool{}
	for i, child := range node.Content {
		if node.Kind == yaml.MappingNode && i%2 == 0 {
			switch {
			case child.ShortTag() == "!!merge":
				p.add(child, "a merge key, which %s does not take", filepath.Base(p.path))
			case seen[child.Value]:
				p.add(child, "%s is written twice", child.Value)
			}
			seen[child.Value] = true
		}
		p.writtenOnce(child)
	}
}

// oneDocument adds a second YAML document in data, since reading takes settings only from the
// first. A first document that does not parse is parsePlain's problem.
func (p problems) oneDocument(data []byte) {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if decoder.Decode(&doc) != nil {
		return
	}
	if err := decoder.Decode(&doc); !errors.Is(err, io.EOF) {
		p.at(doc.Line, "a second YAML document, which %s does not take; write every setting in one", filepath.Base(p.path))
	}
}

// CheckID allows 1 to 64 letters, digits, dots, dashes and underscores.
func CheckID(id string) error {
	if !machineID.MatchString(id) {
		return fmt.Errorf("%s is not a machine id: 1 to 64 letters, digits, dots, dashes or underscores", id)
	}
	return nil
}

// CheckReportURL allows https anywhere and http only to this machine, since the report carries a
// token and the machine's state.
func CheckReportURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%s is not a URL such as https://hub.example/api/worker/report", raw)
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		host := u.Hostname()
		if ip := net.ParseIP(host); host == "localhost" || (ip != nil && ip.IsLoopback()) {
			return nil
		}
		return fmt.Errorf("%s is http to another machine; use https, or http only to localhost", raw)
	}
	return fmt.Errorf("%s is neither https nor http", raw)
}

// SaveReportToken writes the token a report sends.
func SaveReportToken(home string, token []byte) error {
	return writePrivate(ReportTokenFile(home), token)
}

// writePrivate writes a file only its owner may read, also when it was readable before. A link stays,
// and the file it leads to is written.
func writePrivate(path string, data []byte) error {
	err := os.MkdirAll(filepath.Dir(path), 0o750)
	var file string
	if err == nil {
		file, err = settingsTarget(path)
	}
	if err == nil {
		err = state.WriteFile(file, data)
	}
	if err != nil {
		return fmt.Errorf("save %s: %w", path, err)
	}
	return nil
}

// settingsTarget follows the links at path to the file they lead to, which need not be there yet. Its
// folder has to be: no one asked for one behind a link.
func settingsTarget(path string) (string, error) {
	at := path
	for range maxLinks {
		info, err := os.Lstat(at)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return at, nil
		case err != nil:
			return "", err
		case info.Mode()&fs.ModeSymlink == 0:
			if at != path && !info.Mode().IsRegular() {
				return "", errors.New("it is a link to something that is no file")
			}
			return at, nil
		}
		to, err := os.Readlink(at)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(to) {
			// Joined as it is written: outside of Windows a .. after a link leads elsewhere than the
			// cleaned path says.
			to = filepath.Dir(at) + string(filepath.Separator) + to
		}
		folder, name := filepath.Split(to)
		if name == "" || name == "." || name == ".." {
			return "", errors.New("it is a link to something that is no file")
		}
		if runtime.GOOS == "windows" {
			// Windows drops the name before a .. without a look at it, and EvalSymlinks follows it first.
			folder = filepath.Clean(folder)
		}
		folder, err = filepath.EvalSymlinks(folder)
		if errors.Is(err, fs.ErrNotExist) {
			return "", errors.New("it is a link into a folder that does not exist; create that folder or remove the link")
		}
		if err != nil {
			return "", err
		}
		at = filepath.Join(folder, name)
	}
	return "", errors.New("it is a link that leads back to itself")
}
