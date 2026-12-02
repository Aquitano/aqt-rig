// Package values holds the per-machine values in secrets.yaml, decides which of them are
// secret, and asks for missing ones at a terminal.
package values

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/user"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/Aquitano/aqt-rig/internal/config"
)

const (
	File    = "secrets.yaml"
	Example = "secrets.yaml.example"
)

// Load reads secrets.yaml in the repo. A missing file holds no values.
func Load(repo string) (map[string]string, error) {
	path := filepath.Join(repo, File)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, &config.Error{Path: path, Err: err}
	}
	if len(doc.Content) == 0 {
		return map[string]string{}, nil
	}
	values, err := config.StringMap(doc.Content[0])
	if err != nil {
		return nil, &config.Error{Path: path, Err: err}
	}
	return values, nil
}

// IsSecret says whether a value's name marks it as secret.
func IsSecret(name string) bool {
	for _, word := range []string{"token", "password", "secret"} {
		if strings.Contains(name, word) {
			return true
		}
	}
	return false
}

// Hidden returns the secret values, which no output may show.
func Hidden(values map[string]string) []string {
	var hidden []string
	for name, value := range values {
		if IsSecret(name) && value != "" {
			hidden = append(hidden, value)
		}
	}
	return hidden
}

// HoldsSecret says whether any of the texts contains a secret value.
func HoldsSecret(hidden []string, texts ...string) bool {
	for _, value := range hidden {
		for _, text := range texts {
			if strings.Contains(text, value) {
				return true
			}
		}
	}
	return false
}

// Variables are the built-ins, then the values every machine shares, then this machine's
// values, then the profile's vars, which win: a profile decides how its machines work, so an
// old value in secrets.yaml cannot override it.
func Variables(os config.OS, user string, shared, machine, profile map[string]string) map[string]string {
	variables := map[string]string{"os": string(os), "user": user}
	maps.Copy(variables, shared)
	maps.Copy(variables, machine)
	maps.Copy(variables, profile)
	return variables
}

// User is the login name, looked up as Python's getpass.getuser does.
func User(getenv func(string) string) string {
	for _, name := range []string{"LOGNAME", "USER", "LNAME", "USERNAME"} {
		if value := getenv(name); value != "" {
			return value
		}
	}
	current, err := user.Current()
	if err != nil {
		return ""
	}
	_, name, found := strings.Cut(current.Username, `\`)
	if !found {
		return current.Username
	}
	return name
}

// Prompter reads answers at a terminal. ReadSecret does not echo what is typed.
type Prompter interface {
	ReadLine(ctx context.Context, prompt string) (string, error)
	ReadSecret(ctx context.Context, prompt string) (string, error)
	Confirm(ctx context.Context, question string) (bool, error)
}

// ErrCancelled is an answer the person cancelled; nothing was saved.
var ErrCancelled = errors.New("cancelled, so nothing was saved")

// Ask asks for each value, showing the comment above it in secrets.yaml.example, and appends
// the answers to secrets.yaml. A cancelled prompt saves nothing.
func Ask(ctx context.Context, repo string, names []string, prompter Prompter, out io.Writer) (map[string]string, error) {
	hints, err := hints(filepath.Join(repo, Example))
	if err != nil {
		return nil, err
	}
	answers := map[string]string{}
	for _, name := range names {
		if hint, ok := hints[name]; ok {
			fmt.Fprintln(out, hint)
		}
		read := prompter.ReadLine
		if IsSecret(name) {
			read = prompter.ReadSecret
		}
		answer, err := read(ctx, name+": ")
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrCancelled, err)
		}
		answers[name] = answer
	}
	return answers, save(filepath.Join(repo, File), answers)
}

func save(path string, answers map[string]string) error {
	existing, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	data, err := yaml.Marshal(answers)
	if err != nil {
		return err
	}
	if len(existing) > 0 && existing[len(existing)-1] != '\n' {
		data = append([]byte("\n"), data...)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

// hints maps each value in the example file to the comment line right above it.
func hints(example string) (map[string]string, error) {
	data, err := os.ReadFile(example)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	found := map[string]string{}
	comment := ""
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		key, _, hasColon := strings.Cut(line, ":")
		switch {
		case strings.HasPrefix(line, "#"):
			comment = strings.TrimLeft(line, "# ")
		case hasColon && comment != "":
			found[strings.TrimSpace(key)] = comment
			comment = ""
		default:
			comment = ""
		}
	}
	return found, nil
}

// ExampleNames lists the names secrets.yaml.example declares, which each machine sets itself.
func ExampleNames(repo string) ([]string, error) {
	path := filepath.Join(repo, Example)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, &config.Error{Path: path, Err: err}
	}
	if len(doc.Content) == 0 {
		return nil, nil
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, &config.Error{Path: path, Err: errors.New("must be a mapping")}
	}
	var names []string
	for i := 0; i < len(root.Content); i += 2 {
		names = append(names, root.Content[i].Value)
	}
	return names, nil
}
