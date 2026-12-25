// The files the binary holds besides its code, taken from where the repository keeps them: the agent
// skill, the modules of the library, the example repo and the types for editors. The assembler
// reads each one into a list of path, length and content, which shipped.blood walks.
#include <stdint.h>
#include <string.h>

#define SHIP(path) ".asciz \"" path "\"\n.quad 2f-1f\n1:.incbin \"" path "\"\n2:\n"
#ifdef __APPLE__
#define PREFIX "_"
#define RODATA "__TEXT,__const"
#elif defined _WIN32
#define PREFIX ""
#define RODATA ".rdata,\"dr\""
#else
#define PREFIX ""
#define RODATA ".rodata"
#endif
// Only a release has the hashes of the worker it was built with.
#if __has_include("internal/rigts/lib/argus/release.ts")
#define ARGUS_RELEASE SHIP("internal/rigts/lib/argus/release.ts")
#else
#define ARGUS_RELEASE ""
#endif

__asm__(".pushsection " RODATA "\n.globl " PREFIX "rig_shipped\n" PREFIX "rig_shipped:\n"
        SHIP("skills/aqt-rig/SKILL.md")
        SHIP("skills/aqt-rig/agents.md")
        SHIP("skills/aqt-rig/codes.md")
        SHIP("skills/aqt-rig/config.md")
        SHIP("skills/aqt-rig/files.md")
        SHIP("skills/aqt-rig/status.md")
        SHIP("skills/aqt-rig/sync.md")
        SHIP("skills/aqt-rig/values.md")
        SHIP("internal/rigts/lib/argus/index.ts") ARGUS_RELEASE
        SHIP("internal/rigts/lib/cliproxy/index.ts")
        SHIP("internal/rigts/lib/cliproxy/release.ts")
        SHIP("internal/rigts/lib/git/index.ts")
        SHIP("internal/rigts/lib/t3code/index.ts")
        SHIP("examples/config-repo/.env.schema")
        SHIP("examples/config-repo/.gitignore")
        SHIP("examples/config-repo/base/editorconfig")
        SHIP("examples/config-repo/base/gitconfig")
        SHIP("examples/config-repo/base/timeouts.toml")
        SHIP("examples/config-repo/common/agents/AGENTS.md")
        SHIP("examples/config-repo/common/agents/skills/.gitkeep")
        SHIP("examples/config-repo/common/agents/skills/pdf-tools/SKILL.md")
        SHIP("examples/config-repo/common/agents/skills/review/SKILL.md")
        SHIP("examples/config-repo/common/agents/upstream-skills.json")
        SHIP("examples/config-repo/lib/agents/adapter.ts")
        SHIP("examples/config-repo/lib/agents/adapters/claude.ts")
        SHIP("examples/config-repo/lib/agents/adapters/codex.ts")
        SHIP("examples/config-repo/lib/agents/adapters/opencode.ts")
        SHIP("examples/config-repo/lib/agents/index.ts")
        SHIP("examples/config-repo/lib/agents/schemas/claude.ts")
        SHIP("examples/config-repo/lib/agents/schemas/codex.ts")
        SHIP("examples/config-repo/lib/agents/settings.ts")
        SHIP("examples/config-repo/lib/modules.json")
        SHIP("examples/config-repo/modules/agents.ts")
        SHIP("examples/config-repo/modules/base.ts")
        SHIP("examples/config-repo/rig.ts")
        SHIP("examples/config-repo/rig.yaml")
        SHIP("examples/config-repo/tsconfig.json")
        SHIP("internal/rigts/helper.ts")
        SHIP("internal/rigts/status.ts")
        SHIP("internal/rigts/plan.ts")
        SHIP("internal/rigts/editor.ts")
        SHIP("internal/rigts/libmeta/agents.json")
        SHIP("internal/rigts/libmeta/argus.json")
        SHIP("internal/rigts/libmeta/cliproxy.json")
        SHIP("internal/rigts/libmeta/git.json")
        SHIP("internal/rigts/libmeta/t3code.json")
        ".byte 0\n.popsection\n");
extern const char rig_shipped[];

typedef struct {
  const char *path, *content; // no path after the last one
  uint64_t len;
} shipped;

static shipped shipped_at(uint64_t index) {
  shipped file = {0};
  for (const char *at = rig_shipped; *at; at = file.content + file.len) {
    file.path = at;
    at += strlen(at) + 1;
    memcpy(&file.len, at, sizeof file.len);
    file.content = at + sizeof file.len;
    if (index-- == 0) return file;
  }
  return (shipped){0};
}

static uint64_t copy_out(const char *data, uint64_t len, char *out, size_t cap) {
  if (len <= cap) memcpy(out, data, len);
  return len;
}

uint64_t rig_shipped_path(uint64_t index, char *out, size_t cap) {
  shipped file = shipped_at(index);
  return file.path ? copy_out(file.path, strlen(file.path), out, cap) : 0;
}

uint64_t rig_shipped_text(uint64_t index, char *out, size_t cap) {
  shipped file = shipped_at(index);
  return copy_out(file.content, file.len, out, cap);
}
