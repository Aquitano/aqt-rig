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

	"go.yaml.in/yaml/v4"
)

// Machine is this machine's machine.yaml: where its repo is, which profile it uses, the id that
// names it in machines.yaml and in reports, where it reports to, and whether extensions run.
type Machine struct {
	Repo    string
	Profile string
	ID      string
	// ReportURL is where every init, sync, apply and upgrade sends this machine's status: an
	// https URL, or an http URL on this machine. Empty sends none.
	ReportURL string
	// ExtensionsOff stops this machine from installing and running the repo's extensions.
	ExtensionsOff bool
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
	top, p := readPlain(path, &list)
	p.writtenOnce(top)
	p.oneDocument(path)
	m, p := topMapping(top, p, []string{"repo", "profile", "id", "report", "extensions"})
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
	if node, written := m["extensions"]; written {
		value, ok := p.in("extensions").text(node)
		if (ok || absent(node)) && value != "on" && value != "off" {
			p.in("extensions").add(node, "%q is neither on nor off", value)
		}
		machine.ExtensionsOff = value == "off"
	}
	if len(list) > 0 {
		return Machine{}, list
	}
	return machine, nil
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
		p.add(node, "an anchor or alias, which machine.yaml does not take")
	}
	seen := map[string]bool{}
	for i, child := range node.Content {
		if node.Kind == yaml.MappingNode && i%2 == 0 {
			switch {
			case child.ShortTag() == "!!merge":
				p.add(child, "a merge key, which machine.yaml does not take")
			case seen[child.Value]:
				p.add(child, "%s is written twice", child.Value)
			}
			seen[child.Value] = true
		}
		p.writtenOnce(child)
	}
}

// oneDocument adds a second YAML document in the file at path, since reading takes settings only
// from the first. A first document that does not parse is readPlain's problem.
func (p problems) oneDocument(path string) {
	data, err := readSource(path)
	if err != nil {
		return
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if decoder.Decode(&doc) != nil {
		return
	}
	if err := decoder.Decode(&doc); !errors.Is(err, io.EOF) {
		p.at(doc.Line, "a second YAML document, which machine.yaml does not take; write every setting in one")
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
		return fmt.Errorf("%s is not a URL such as https://hub.example/api/report", raw)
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

// writePrivate writes a file only its owner may read, also when it was readable before.
func writePrivate(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}
