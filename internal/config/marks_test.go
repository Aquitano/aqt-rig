package config_test

import (
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
)

// markRepo builds a repo whose one profile makes calls, with git/gitconfig and the files given.
func markRepo(t *testing.T, calls string, files ...string) string {
	t.Helper()
	root := t.TempDir()
	write(t, root, "rig.yaml", "")
	write(t, root, "git/gitconfig", "[user]\n\tname = me\n")
	for i := 0; i+1 < len(files); i += 2 {
		write(t, root, files[i], files[i+1])
	}
	write(t, root, "rig.ts", "import { profile, rig } from \"aqt-rig\";\nexport default rig({ profiles: { lin: profile(\"linux\", (m) => {\n"+calls+"\n}) }, default: { linux: \"lin\" } });\n")
	build(t, root)
	return root
}

// A repo path under two sync: true marks, or under a mark and a folder an m.skills call takes skills
// from, would be committed under the guards of one of them, so the build refuses it on the line of
// the later call, naming the earlier one, and sync marks neither.
func TestARepoPathUnderTwoMarksIsAProblemOnBothLines(t *testing.T) {
	const folder = `  m.link("~/.config/git", "git", { sync: true });`
	const file = `  m.link("~/.gitconfig", "git/gitconfig", { sync: true });`
	for _, tc := range []struct {
		name, calls, want string
		files             []string
	}{
		{"a marked folder around the skills", `  m.skills("~/.claude/skills", "common/agents/skills");` + "\n" + `  m.link("~/agentsdir", "common/agents", { sync: true });`, "rig.ts:4: link ~/agentsdir: marks common/agents with sync: true, and an m.skills call takes skills from common/agents/skills, which sync commits by their own rules", []string{"common/agents/skills/a/SKILL.md", "a\n"}},
		{"a marked file inside a marked folder", file + "\n" + folder, "rig.ts:4: link ~/.config/git: marks git with sync: true, and link ~/.gitconfig at rig.ts:3 marks git/gitconfig; a repo path may be under one such mark only", nil},
		{"a marked folder around a marked file", folder + "\n" + file, "rig.ts:4: link ~/.gitconfig: marks git/gitconfig with sync: true, and link ~/.config/git at rig.ts:3 marks git; a repo path may be under one such mark only", nil},
		{"two links to one source", folder + "\n" + `  m.link("~/.git2", "git", { sync: true });`, "", nil},
		{"a folder only one of them marks", file + "\n" + `  m.link("~/.config/git", "git");`, "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := markRepo(t, tc.calls, tc.files...)
			_, problems := config.Check(root)
			scope, err := config.NewScope(root)
			if err != nil {
				t.Fatal(err)
			}
			marks := scope.Marks
			if tc.want == "" {
				if len(problems) > 0 || len(marks) == 0 {
					t.Errorf("no problem and a mark: %v, %v", problems, marks)
				}
				return
			}
			if !strings.Contains(problems.Error(), tc.want) || len(problems) != 1 {
				t.Errorf("problems:\n%v\nwant only %s", problems, tc.want)
			}
			if len(marks) > 0 {
				t.Errorf("sync marks neither: %v", marks)
			}
		})
	}
}
