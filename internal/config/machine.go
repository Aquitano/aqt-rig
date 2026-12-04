package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"

	"go.yaml.in/yaml/v4"
)

// Machine is this machine's machine.yaml: where its repo is, which profile it uses, the id that
// names it in machines.yaml and in reports, and where it reports to.
type Machine struct {
	Repo    string
	Profile string
	ID      string
	// ReportURL is where every init, sync, apply and upgrade sends this machine's status: an
	// https URL, or an http URL on this machine. Empty sends none.
	ReportURL string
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
	m, p := readMapping(path, &list, "repo", "profile", "id", "report")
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
