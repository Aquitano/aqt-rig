// Package worker implements Argus's outbound machine protocol.
package worker

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/google/uuid"
)

type settings struct {
	URL         string             `json:"url"`
	TokenFile   string             `json:"tokenFile"`
	Slots       int                `json:"slots"`
	Reserve     float64            `json:"reserveGiB"`
	OnBattery   bool               `json:"onBattery"`
	Volume      string             `json:"volume"`
	ConfigRepo  string             `json:"configRepo"`
	TurnstashID string             `json:"turnstashId"`
	Agents      map[string]agent   `json:"agents"`
	Projects    map[string]project `json:"projects"`
	jobs        string
}

type agent struct {
	Instructions string `json:"instructions"`
	Skills       string `json:"skills"`
}

type project struct {
	Repo  string            `json:"repo"`
	Fetch bool              `json:"fetch"`
	Jobs  map[string]recipe `json:"jobs"`
}

type recipe struct {
	Command []string `json:"command"`
	Timeout *int     `json:"timeout"`
}

func (r recipe) seconds() int {
	if r.Timeout == nil {
		return 1200
	}
	return *r.Timeout
}

var name = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]{0,63}$`)

func origin(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return "", errors.New("use a hub origin without a path, credentials or query")
	}
	local := u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()
	if u.Scheme != "https" && (u.Scheme != "http" || !local) {
		return "", errors.New("the hub needs HTTPS outside localhost")
	}
	return u.Scheme + "://" + u.Host, nil
}

// ValidatePolicy checks a replacement before Rig writes over the last good worker policy.
func ValidatePolicy(data []byte, file, home string) error {
	_, err := parse(data, file, home)
	return err
}

// A Go worker has no way to prove a managed launch. A damaged marker is still a marker.
func standalone(file string) error {
	_, err := os.Lstat(file + ".activation")
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("read the activation: %w", err)
	default:
		return errors.New("this worker is managed by aqt-rig; use the Rust worker with --managed")
	}
}

func parse(data []byte, file, home string) (settings, error) {
	cfg := settings{Slots: 1, Reserve: 10, Volume: home}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return cfg, fmt.Errorf("read worker config: %w", err)
	}
	if dec.Decode(new(json.RawMessage)) != io.EOF {
		return cfg, errors.New("expected a single worker config")
	}
	var err error
	if cfg.URL, err = origin(cfg.URL); err != nil {
		return cfg, err
	}
	if err := cfg.validate(); err != nil {
		return cfg, err
	}
	resolve := func(path string) string {
		if rest, ok := strings.CutPrefix(path, "~/"); ok {
			return filepath.Join(home, rest)
		}
		if filepath.IsAbs(path) {
			return filepath.Clean(path)
		}
		return filepath.Join(filepath.Dir(file), path)
	}
	cfg.TokenFile, cfg.Volume = resolve(cfg.TokenFile), resolve(cfg.Volume)
	cfg.jobs = jobFolders(cfg.Volume, file)
	if cfg.ConfigRepo != "" {
		cfg.ConfigRepo = resolve(cfg.ConfigRepo)
	}
	for id, a := range cfg.Agents {
		if !name.MatchString(id) || a.Instructions == "" || a.Skills == "" {
			return cfg, fmt.Errorf("agent %q needs a valid name, instructions and skills", id)
		}
		cfg.Agents[id] = agent{Instructions: resolve(a.Instructions), Skills: resolve(a.Skills)}
	}
	err = cfg.prepareProjects(resolve)
	return cfg, err
}

// jobFolders is the folder of a config's job folders: on the volume the disk reserve measures, and
// apart from the job folders of a worker with another config, which takes another lock.
func jobFolders(volume, config string) string {
	sum := sha256.Sum256([]byte(config))
	return filepath.Join(volume, ".argus-jobs", hex.EncodeToString(sum[:6]))
}

// checkJobFolders makes sure the worker can write a job folder before it offers a job. It creates
// no volume, so a missing drive is an error rather than a folder on another filesystem.
func (cfg settings) checkJobFolders() error {
	check := func() error {
		info, err := os.Stat(cfg.Volume)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return errors.New("not a folder")
		}
		if err := os.MkdirAll(cfg.jobs, 0o700); err != nil {
			return err
		}
		probe, err := os.MkdirTemp(cfg.jobs, "probe-")
		if err != nil {
			return err
		}
		return os.Remove(probe)
	}
	if err := check(); err != nil {
		return fmt.Errorf("volume %s cannot hold job folders: %w", cfg.Volume, err)
	}
	return nil
}

func (cfg settings) validate() error {
	if cfg.TokenFile == "" || cfg.Volume == "" || cfg.Slots < 1 || cfg.Slots > 64 || cfg.Reserve < 0 {
		return errors.New("set tokenFile, 1 to 64 slots, a volume and a nonnegative reserveGiB")
	}
	if cfg.TurnstashID != "" && uuid.Validate(cfg.TurnstashID) != nil {
		return errors.New("turnstashId must be a UUID")
	}
	return nil
}

func (cfg settings) prepareProjects(resolve func(string) string) error {
	count := 0
	for id, p := range cfg.Projects {
		if !name.MatchString(id) || p.Repo == "" || p.Jobs == nil {
			return fmt.Errorf("project %q needs a valid name, repo and jobs", id)
		}
		p.Repo = resolve(p.Repo)
		cfg.Projects[id] = p
		for task, job := range p.Jobs {
			if !name.MatchString(task) || len(job.Command) == 0 || job.seconds() < 1 || job.seconds() > 86400 {
				return fmt.Errorf("invalid job %s/%s: expected a command and a timeout of 1 to 86400 seconds", id, task)
			}
			for _, arg := range job.Command {
				if arg == "" {
					return fmt.Errorf("%s/%s: empty command argument", id, task)
				}
			}
			count++
		}
	}
	if count > 256 {
		return errors.New("a worker advertises at most 256 jobs")
	}
	return nil
}

func readToken(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read worker token: %w", err)
	}
	first, _, _ := strings.Cut(string(data), "\n")
	if strings.TrimSpace(first) == "" {
		return "", errors.New("empty worker token")
	}
	return strings.TrimSpace(first), nil
}
