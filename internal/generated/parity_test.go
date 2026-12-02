package generated_test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/generated"
	"github.com/Aquitano/aqt-rig/internal/template"
	"github.com/Aquitano/aqt-rig/internal/values"
)

// TestParityWithThePythonInstaller compares aqt-rig with the Python installer on a real checkout.
// It writes nothing, and reports only file names and whether they match: the files hold secrets.
func TestParityWithThePythonInstaller(t *testing.T) {
	repo := os.Getenv("AQT_RIG_PARITY_REPO")
	if repo == "" {
		t.Skip("set AQT_RIG_PARITY_REPO to a checkout the Python installer has run in")
	}
	profile := os.Getenv("AQT_RIG_PARITY_PROFILE")
	if profile == "" {
		profile = "win"
	}
	system, err := config.CurrentOS()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := config.Load(repo, profile, system)
	if err != nil {
		t.Fatalf("load the profile: %v", err)
	}
	machine, err := values.Load(repo)
	if err != nil {
		t.Fatal("read secrets.yaml failed")
	}
	variables := values.Variables(plan.OS, values.User(os.Getenv), nil, machine, plan.Vars)

	t.Run("generated files", func(t *testing.T) {
		for _, file := range generated.Files(plan) {
			text, err := template.ReadFile(file.Template)
			if err != nil {
				t.Errorf("%s: cannot read the template", file.Name)
				continue
			}
			rendered, missing, err := template.Render(text, variables, nil)
			if err != nil || len(missing) > 0 {
				t.Errorf("%s: does not render (%d values missing)", file.Name, len(missing))
				continue
			}
			python, err := os.ReadFile(filepath.Join(repo, generated.OutDir, file.Name))
			if err != nil {
				t.Errorf("%s: no file in out/", file.Name)
				continue
			}
			if bytes.Equal([]byte(rendered), python) {
				t.Logf("%s: equal", file.Name)
			} else {
				t.Errorf("%s: not equal", file.Name)
			}
		}
	})

	t.Run("link map", func(t *testing.T) {
		goMap := map[string]string{}
		for _, link := range plan.Links {
			goMap[link.Target] = link.Source
		}
		for _, file := range generated.Files(plan) {
			goMap[file.Target] = generated.OutDir + "/" + file.Name
		}
		pythonMap := pythonLinkMap(t, repo, profile, string(plan.OS))
		for target, source := range goMap {
			if pythonMap[target] != source {
				t.Errorf("%s: go %s, python %s", target, source, pythonMap[target])
			}
		}
		for target := range pythonMap {
			if _, ok := goMap[target]; !ok {
				t.Errorf("%s: only python links it", target)
			}
		}
		t.Logf("%d links compared", len(pythonMap))
	})
}

const pythonLinks = `
import json, sys
sys.path.insert(0, sys.argv[1])
from installer.config import load
from installer.generate import output_name
config = load(sys.argv[2], sys.argv[3])
links = dict(config.links)
for target in config.templates:
    links[target] = "out/" + output_name(target)
print(json.dumps(links))
`

func pythonLinkMap(t *testing.T, repo, profile, system string) map[string]string {
	t.Helper()
	python := "python3"
	if _, err := exec.LookPath(python); err != nil {
		python = "python"
	}
	cmd := exec.Command(python, "-B", "-c", pythonLinks, repo, profile, system)
	cmd.Env = append(os.Environ(), "PYTHONDONTWRITEBYTECODE=1")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("python: %v", err)
	}
	links := map[string]string{}
	if err := json.Unmarshal(out, &links); err != nil {
		t.Fatalf("python output: %v", err)
	}
	return links
}
