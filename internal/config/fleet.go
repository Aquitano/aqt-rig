package config

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
)

// Fleet is this machine's fleet.yaml: the id that names it in machines.yaml and in reports, and
// where it reports to. It is not part of machine.yaml because v0.2.0 refuses keys it does not
// know there, so any older aqt-rig on the machine would stop working.
type Fleet struct {
	ID     string
	Report *Report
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
// out of the Fleet, and the error lists every problem.
func LoadFleet(home string) (Fleet, error) {
	path := FleetFile(home)
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return Fleet{}, nil
	}
	var list Errors
	m, p := readMapping(path, &list, "id", "report")
	var fleet Fleet
	if id, ok := p.in("id").text(m["id"]); ok {
		if validID(id) {
			fleet.ID = id
		} else {
			p.in("id").add(m["id"], "%s is not a machine id: 1 to 64 letters, digits, dots, dashes or underscores", id)
		}
	}
	if !absent(m["report"]) {
		report := p.in("report").mapping(m["report"], "url")
		if url, ok := p.in("report").in("url").text(report["url"]); ok {
			if err := checkReportURL(url); err != nil {
				p.in("report").in("url").add(report["url"], "%v", err)
			} else {
				fleet.Report = &Report{URL: url}
			}
		} else {
			p.in("report").add(m["report"], "url is missing")
		}
	}
	if len(list) > 0 {
		return fleet, list
	}
	return fleet, nil
}

// checkReportURL allows https anywhere and http only to this machine, since the report carries a
// token and the machine's state.
func checkReportURL(raw string) error {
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
