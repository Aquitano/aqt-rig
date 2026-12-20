package rigts_test

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/rigts"
)

func TestTypeScriptWatchTracksRepoChanges(t *testing.T) {
	t.Parallel()
	if os.Getenv("AQT_RIG_TEST_TSC") != "1" {
		t.Skip("set AQT_RIG_TEST_TSC=1 to run tsc --watch")
	}
	repo := t.TempDir()
	project, err := os.ReadFile(filepath.Join("..", "..", "examples", "typed-data", "tsconfig.json"))
	if err != nil {
		t.Fatal(err)
	}
	write(t, repo, "tsconfig.json", string(project))
	write(t, repo, "rig.yaml", "{}\n")
	write(t, repo, "skills/review/SKILL.md", "# review\n")
	for _, args := range [][]string{{"init", "-q"}, {"add", "skills/review/SKILL.md"}} {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write(t, repo, "base/app/layout/old", "old")
	write(t, repo, "plans.toml", "[free]\nprice = 0\n")
	write(t, repo, "preferences.yaml", "plan: free\n")
	write(t, repo, "data/machines.yaml", "unrelated: value\n")
	const source = `import { profile, rig, type RepoPath, type SkillNames } from "aqt-rig";
import other from "./data/machines.yaml";
import plans from "./plans.toml";
import preferences from "./preferences.yaml";
const value: "value" = other.unrelated;
const selected: keyof typeof plans = preferences.plan;
const file: RepoPath = "base/app/layout/new";
const skills: SkillNames<"skills">[] = ["review", "lint"];
const linux = profile("linux", () => {});
export default rig({ profiles: { lin: linux, "001": linux, 42: linux } });
`
	write(t, repo, "rig.ts", source)
	if _, err := (rigts.Runtime{}).RefreshHelper(t.Context(), repo); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	cmd := exec.CommandContext(ctx, "tsc", "--noEmit", "--watch", "--runExternalCode", "--pretty", "false", "--preserveWatchOutput")
	cmd.Dir = repo
	reader, writer := io.Pipe()
	cmd.Stdout, cmd.Stderr = writer, writer
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = writer.CloseWithError(command.Exec(ctx, cmd))
	}()
	defer func() {
		cancel()
		_ = reader.Close()
		<-done
	}()
	scanner := bufio.NewScanner(reader)
	expect := func(n int) string {
		t.Helper()
		var output strings.Builder
		for scanner.Scan() {
			line := scanner.Text()
			output.WriteString(line + "\n")
			if strings.Contains(line, fmt.Sprintf("Found %d error", n)) {
				return output.String()
			}
		}
		t.Fatalf("waiting for %d errors: %v\n%s", n, scanner.Err(), output.String())
		return ""
	}

	expect(2)
	write(t, repo, "base/app/layout/new", "new")
	write(t, repo, "skills/group/lint/SKILL.md", "# lint\n")
	expect(0)
	skill := filepath.Join(repo, "skills", "group", "lint", "SKILL.md")
	if err := os.Rename(skill, skill+".bak"); err != nil {
		t.Fatal(err)
	}
	expect(1)
	if err := os.Rename(skill+".bak", skill); err != nil {
		t.Fatal(err)
	}
	expect(0)
	review := filepath.Join(repo, "skills", "review", "SKILL.md")
	if err := os.Remove(review); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(review, 0o750); err != nil {
		t.Fatal(err)
	}
	expect(1)
	if err := os.Remove(review); err != nil {
		t.Fatal(err)
	}
	write(t, repo, "skills/review/SKILL.md", "# review\n")
	expect(0)
	write(t, repo, "preferences.yaml", "plan: team\n")
	expect(1)
	write(t, repo, "plans.toml", "[free]\nprice = 0\n[team]\nprice = 24\n")
	expect(0)
	write(t, repo, "machines.yaml", "# Büro\r\nlaptop: liin\r\nserver: 001\r\ndesktop: 42\r\n")
	if out := expect(1); !strings.Contains(out, "machines.yaml(2,1): error TS2820") || !strings.Contains(out, `Did you mean '"lin"'?`) {
		t.Fatalf("expected a suggestion in machines.yaml:\n%s", out)
	}
	write(t, repo, "machines.yaml", "laptop: lin\n")
	expect(0)
	write(t, repo, "rig.ts", strings.Replace(source, "lin: linux", "work: linux", 1))
	if out := expect(1); !strings.Contains(out, "machines.yaml(1,1): error TS2322") {
		t.Fatalf("expected a stale assignment after the rename:\n%s", out)
	}
	write(t, repo, "machines.yaml", "# no assignments\n")
	expect(0)
	write(t, repo, "machines.yaml", "laptop: lin\n")
	expect(1)
	if err := os.Remove(filepath.Join(repo, "machines.yaml")); err != nil {
		t.Fatal(err)
	}
	expect(0)
}
