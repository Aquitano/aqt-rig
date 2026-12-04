package config

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"

	"go.yaml.in/yaml/v4"
)

// Fleet is this machine's fleet.yaml: the id that names it in machines.yaml and in reports, and
// where it reports to. It is not part of machine.yaml because v0.2.0 refuses keys it does not
// know there, so any older aqt-rig on the machine would stop working.
type Fleet struct {
	ID     string
	Report *Report
	// ExtensionsOff stops this machine from installing and running the repo's extensions. A
	// fleet.yaml with any problem turns them off too, so a typo never turns them back on.
	ExtensionsOff bool
}

// Report is where every sync, apply and upgrade sends this machine's status: an https URL, or an
// http URL on this machine.
type Report struct {
	URL string
}

// FleetFile is where a home folder keeps its fleet.yaml.
func FleetFile(home string) string {
	return filepath.Join(home, ".config", "aqt-rig", "fleet.yaml")
}

// ReportTokenFile holds the token a report sends, one line, never printed.
func ReportTokenFile(home string) string {
	return filepath.Join(home, ".config", "aqt-rig", "report.token")
}

// LoadFleet reads fleet.yaml. A missing file is an empty Fleet. A setting with a problem is left
// out of the Fleet, any problem turns extensions off, and the error lists every problem.
func LoadFleet(home string) (Fleet, error) {
	path := FleetFile(home)
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return Fleet{}, nil
	}
	var list Errors
	// Read as written, without anchors or merge keys, so no setting hides behind an alias.
	top, p := readPlain(path, &list)
	p.repeatedKeys(top)
	m, p := topMapping(top, p, []string{"id", "report", "extensions"})
	var fleet Fleet
	if id, ok := p.in("id").text(m["id"]); ok {
		if err := CheckID(id); err != nil {
			p.in("id").add(m["id"], "%v", err)
		} else {
			fleet.ID = id
		}
	}
	if !absent(m["report"]) {
		report := p.in("report").mapping(m["report"], "url")
		if url, ok := p.in("report").in("url").text(report["url"]); ok {
			if err := CheckReportURL(url); err != nil {
				p.in("report").in("url").add(report["url"], "%v", err)
			} else {
				fleet.Report = &Report{URL: url}
			}
		} else {
			p.in("report").add(m["report"], "url is missing")
		}
	}
	if node, written := m["extensions"]; written {
		value, ok := p.in("extensions").text(node)
		fleet.ExtensionsOff = value == "off"
		if (ok || absent(node)) && value != "on" && value != "off" {
			p.in("extensions").add(node, "%q is neither on nor off", value)
		}
	}
	if len(list) > 0 {
		fleet.ExtensionsOff = true
		return fleet, list
	}
	return fleet, nil
}

// repeatedKeys adds a key written twice in the mapping node, which reading as a mapping would
// otherwise settle silently by taking the last.
func (p problems) repeatedKeys(node *yaml.Node) {
	if node == nil || node.Kind != yaml.MappingNode {
		return
	}
	seen := map[string]bool{}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if key := node.Content[i]; seen[key.Value] {
			p.add(key, "%s is written twice", key.Value)
		} else {
			seen[key.Value] = true
		}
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

// SaveFleet writes fleet.yaml.
func SaveFleet(home string, fleet Fleet) error {
	fields := map[string]any{}
	if fleet.ID != "" {
		fields["id"] = fleet.ID
	}
	if fleet.Report != nil {
		fields["report"] = map[string]string{"url": fleet.Report.URL}
	}
	if fleet.ExtensionsOff {
		fields["extensions"] = "off"
	}
	data, err := yaml.Marshal(fields)
	if err != nil {
		return err
	}
	return writePrivate(FleetFile(home), data)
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
