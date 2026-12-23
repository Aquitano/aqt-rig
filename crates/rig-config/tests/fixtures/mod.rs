//! Config repos that the Go tests check one by one, and what goes wrong in them.

pub mod random;

use std::fs;
use std::path::Path;

use rig_config::preference_file;
use serde_json::{Value, json};

const THEME: &str = "preferences/THEME";

pub type Patch = fn(&mut Value);

/// A repo whose `rig.ts` runs, unless a patch gives a plan that its types refuse.
pub struct Fixture {
    pub name: &'static str,
    pub files: Vec<(&'static str, String)>,
    pub links: Vec<(&'static str, &'static str)>,
    pub patch: Option<Patch>,
}

fn repo(name: &'static str, rig_ts: String) -> Fixture {
    let files = vec![("rig.yaml", String::new()), ("rig.ts", rig_ts)];
    Fixture { name, files, links: Vec::new(), patch: None }
}

impl Fixture {
    fn with(mut self, files: &[(&'static str, &str)]) -> Self {
        for (path, text) in files {
            self.files.retain(|(other, _)| other != path);
            self.files.push((path, (*text).into()));
        }
        self
    }

    fn linking(mut self, links: &[(&'static str, &'static str)]) -> Self {
        self.links.extend(links);
        self
    }

    fn patched(mut self, patch: Patch) -> Self {
        self.patch = Some(patch);
        self
    }

    pub fn write(&self, root: &Path) {
        // The file that holds the shared value of the key the fixtures of preferences share.
        let theme = preference_file("~/.app.json", &["ui", "theme"].into());
        let named = |path: &str| root.join(path.replace(THEME, &theme));
        fs::create_dir_all(root).unwrap();
        for (path, text) in &self.files {
            let file = named(path);
            fs::create_dir_all(file.parent().unwrap()).unwrap();
            fs::write(file, text).unwrap();
        }
        #[cfg(unix)]
        for (path, target) in &self.links {
            std::os::unix::fs::symlink(target, named(path)).unwrap();
        }
    }
}

/// `rig.ts` with a body for each profile. `before` stands above it, and `more` ends what `rig()` takes.
fn rig(before: &str, profiles: &[(&str, &str, &str)], more: &str) -> String {
    let profiles: String = profiles
        .iter()
        .map(|(name, os, body)| {
            format!("  {name}: profile(\"{os}\", (m: any) => {{\n{body}\n  }}),\n")
        })
        .collect();
    format!(
        "import {{ env, enforce, exists, fmt, isLink, local, onPath, profile, pwsh, rig, script, shell, sync, unchanged }} from \"aqt-rig\";\n{before}\nexport default rig({{ profiles: {{\n{profiles}}},\n{more}\n}} as never);\n"
    )
}

const DEV_AND_LIN: [(&str, &str, &str); 2] = [
    (
        "dev",
        "linux",
        r#"m.step("one", { check: shell`false`, run: shell`true` });
        m.link("~/.a", "shared/a"); m.link("~/.x", "shared/x"); m.clean("~");
        m.link("~/.b", "linux/files/b");
        m.text("~/.c", "c\n");"#,
    ),
    (
        "lin",
        "linux",
        r#"m.link("~/.b", "linux/files/b");
        m.step("two", { check: exists("~/.x"), run: script("linux/two.sh"), undo: shell`rm x`, strictUndo: true, env: { WHO: m.user, "MODE": env.MODE.or("x") } });
        m.when(env.WORK.is("yes"), () => { m.ini("~/.npmrc", { a: 1, s: { b: true } }); });"#,
    ),
];
const DEFAULT: &str = "default: { linux: \"lin\" }";
const SKILL: (&str, &str) = ("common/agents/skills/review/SKILL.md", "# review\n");

fn lin(name: &'static str, body: &str) -> Fixture {
    repo(name, rig("", &[("lin", "linux", body)], DEFAULT))
}

fn patches() -> Vec<Fixture> {
    fn call(plan: &mut Value, call: Value) {
        plan["profiles"]["dev"]["calls"] = json!([call]);
    }
    let cases: Vec<(&'static str, Patch)> = vec![
        ("unknown OS", |plan| plan["profiles"]["dev"]["os"] = "bsd".into()),
        ("OS nearly right", |plan| plan["profiles"]["dev"]["os"] = "linx".into()),
        ("a call of no kind", |plan| call(plan, json!({"id": "x", "kind": "copy"}))),
        ("a file of no format", |plan| {
            call(
                plan,
                json!({"id": "file:~//x", "kind": "file", "format": "yaml", "at": "a/b.ts:7:1", "target": "~//x", "doc": 1}),
            );
        }),
        ("a condition that is none", |plan| {
            call(
                plan,
                json!({"id": "link:~/x", "kind": "link", "when": [{"is": [1, 2]}], "target": "~/x"}),
            );
        }),
        ("a condition with one side", |plan| {
            call(
                plan,
                json!({"id": "link:~/x", "kind": "link", "when": [{"is": [1]}], "target": "~/x"}),
            );
        }),
        ("a value that is none", |plan| {
            call(
                plan,
                json!({"id": "file:~/x", "kind": "file", "format": "json", "target": "~/x", "doc": {"a": {"$rig": {"x": 1}}}}),
            );
        }),
        ("a mode that is none", |plan| {
            call(
                plan,
                json!({"id": "file:~/x", "kind": "file", "format": "json", "target": "~/x", "doc": {"$rig": {"mode": "maybe\n", "value": 1}}}),
            );
        }),
        ("sync of a number", |plan| {
            call(
                plan,
                json!({"id": "file:~/x", "kind": "file", "format": "json", "target": "~/x", "doc": {"$rig": {"mode": "sync", "value": 1, "choices": []}}}),
            );
        }),
        ("sync of a text without choices", |plan| {
            call(
                plan,
                json!({"id": "file:~/x", "kind": "file", "format": "json", "target": "~/x", "doc": {"$rig": {"mode": "sync", "value": "a", "choices": []}}}),
            );
        }),
        ("sync with a number as choice", |plan| {
            call(
                plan,
                json!({"id": "file:~/x", "kind": "file", "format": "json", "target": "~/x", "doc": {"$rig": {"mode": "sync", "value": "a", "choices": [1]}}}),
            );
        }),
        ("default names a missing profile", |plan| plan["default"]["mac"] = "work".into()),
        ("default names a profile for another OS", |plan| {
            plan["default"]["windows"] = "lin".into()
        }),
        ("default for no OS", |plan| plan["default"]["windwos"] = "lin".into()),
        ("default is a list", |plan| plan["default"] = json!(["lin"])),
        ("default holds a list", |plan| plan["default"]["linux"] = json!(["lin"])),
        ("no default for this OS", |plan| {
            plan["profiles"].as_object_mut().unwrap().remove("lin");
            plan["profiles"]["m"] = json!({"os": "mac", "at": "rig.ts:7:19", "calls": []});
            plan["default"] = json!({});
        }),
        ("no profile at all", |plan| {
            plan["profiles"] = json!({});
            plan["default"] = json!({});
        }),
        ("an unsafe download", |plan| {
            let file = |url: &str, target: &str, hash: &str| json!({"id": "step:d", "kind": "step", "name": "d", "check": {"onPath": "d"}, "run": {"download": {"url": url, "target": target, "sha256": hash, "executable": true}}});
            let hash = "Ab".repeat(32);
            plan["profiles"]["dev"]["calls"] = json!([
                file("http://a.example/x", "~/x", &hash),
                file("https://me@a.example/x", "~/x", &hash),
                file("https://a.example/x#y", "~/x", &hash),
                file("https:///x", "~/x", &hash),
                file("https://a.example/%zz", "~/x", &hash),
                file("https://a.example/x", "~/x", "ab"),
                file("https://a.example/x", "~/x", &"xy".repeat(32)),
                file("https://a.example/x", "~/../x", &hash),
                file("https://a.example/x", "~/", &hash),
                file("https://a.example/x", "/x", &hash),
                file("https://a.example/x", "~/a:b", &hash),
                file("https://a.example/x", "~/.config/aqt-rig/x", &hash),
                file("https://a.example:443/x?y=z", "~/bin/x", &hash),
            ]);
        }),
        ("actions that are none", |plan| {
            let step = |check: Value, run: Value, undo: Value| json!({"id": "step:s", "kind": "step", "at": "lib/s.ts:3:1", "name": "s", "check": check, "run": run, "undo": undo});
            let ok = json!({"shell": "true"});
            plan["profiles"]["dev"]["calls"] = json!([
                step(json!({}), ok.clone(), ok.clone()),
                step(json!({"a": "b", "c": "d"}), ok.clone(), ok.clone()),
                step(json!("text"), ok.clone(), ok.clone()),
                step(ok.clone(), json!({"make": "x"}), ok.clone()),
                step(ok.clone(), json!({"shell": 1}), ok.clone()),
                step(ok.clone(), ok.clone(), json!({"script": "x"})),
            ]);
        }),
    ];
    let fixture = |(name, patch)| repo(name, rig("", &DEV_AND_LIN, DEFAULT)).patched(patch);
    cases.into_iter().map(fixture).collect()
}

fn calls() -> Vec<Fixture> {
    let zshrc = "m.link(\"~/.Zshrc\", \"base/zshrc\");\nm.link(\"~/.zshrc\", \"base/zshrc\");\nm.json(\"~/.Claude/settings.json\", { a: 1 });\nm.json(\"~/.claude/settings.json\", { a: 2 });";
    vec![
        repo("two profiles", rig("", &DEV_AND_LIN, DEFAULT)).with(&[
            ("shared/a", ""),
            ("linux/files/b", ""),
            ("linux/two.sh", ""),
            ("machines.yaml", "m-1: dev\nm-2: lin\n001: 001\n"),
        ]),
        lin("a source that does not exist", "m.link(\"~/.z\", \"base/z\");\nm.link(\"~/.b\", \"base/b\");\nm.link(\"~/.c\", \"base/nowhere/x\");\nm.link(\"~/.d\", \"base/Z/\");")
            .with(&[("base/a", ""), ("base/z", "")]),
        lin("sources outside the repo", "m.link(\"~/.a\", \"../outside\");\nm.link(\"~/.b\", \"base/../../x\");\nm.link(\"~/.c\", \"/etc\");\nm.link(\"~/.d\", \".\");\nm.step(\"s\", { check: unchanged(\"../x\"), run: script(\"../y\") });"),
        lin("a source behind a link", "m.link(\"~/.a\", \"base/out/file\");\nm.link(\"~/.b\", \"base/in/file\");\nm.link(\"~/.c\", \"base/loop/file\");\nm.link(\"~/.d\", \"base/dead\");\nm.link(\"~/.e\", \"base/in/fil\");")
            .with(&[("real/file", ""), ("base/x", "")])
            .linking(&[("base/out", "../../"), ("base/in", "../real"), ("base/loop", "loop"), ("base/dead", "gone")]),
        repo(
            "targets that hold the home folder",
            rig(
                "const base = (m: any) => {\n  for (const target of [\"~\", \"~/a/../..\", \"/\", \"~/../other/x\", \"/home/me/nvim/../x\", \"C:\", \"c:/\", \"~/..\", \"~/b/../t\", \"~/c\\\\d\", \"~/././/\", \"~/.x/\"]) {\n    PLACE(m, target);\n  }\n};\nconst PLACE = (m: any, target: string) => { try { m.text(target, \"t\"); } catch {} try { m.link(target, \"base/a\"); } catch {} };",
                &[("lin", "linux", "base(m);"), ("lin2", "linux", "base(m);"), ("mac", "mac", "base(m);")],
                "",
            ),
        )
        .with(&[("base/a", "")])
        .patched(|plan| {
            // m.link() refuses a target outside ~/, which a plan could still hold.
            for target in ["~", "/", "/home/me/nvim/../x", "C:", "c:/", "~/.."] {
                let call = json!({"id": format!("link:{target}"), "kind": "link", "at": "rig.ts:9:1", "target": target, "source": "base/a"});
                plan["profiles"]["lin"]["calls"].as_array_mut().unwrap().push(call);
            }
        }),
        repo(
            "targets among aqt-rig's own files",
            rig(
                "",
                &[
                    ("lin", "linux", "m.link(\"~/.config/aqt-rig/report.token\", \"a\"); m.link(\"~/.local/state/aqt-rig\", \"a\");\nm.link(\"~/.config/aqt-rig-notes\", \"a\"); m.text(\"~/.config/aqt-rig/machine.yaml\", \"t\");\nm.link(\"~/.Config/aqt-rig/x\", \"a\");"),
                    ("lin2", "linux", "m.link(\"~/.local\", \"a\");"),
                    ("mac", "mac", "m.link(\"~/.Config/aqt-rig/x\", \"a\");"),
                ],
                "",
            ),
        )
        .with(&[("a", "")]),
        repo("a target in a linked folder", {
            let body = "m.link(\"~/.config/nvim\", \"base/nvim\"); m.link(\"~/\u{212a}\", \"base/k\");\nm.link(\"~/.config/nvim/local.lua\", \"pc/local.lua\");\nm.link(\"~/.config/nvim/Init.lua\", \"base/nvim/Init.lua\");\nm.link(\"~/\u{212a}/init.lua\", \"base/k/init.lua\");\nm.text(\"~/.config/NVIM/gen.lua\", \"-- gen\\n\");\nm.text(\"~/k/gen.lua\", \"-- gen\\n\");";
            rig("", &[("lin", "linux", body), ("mac", "mac", body)], "")
        })
        .with(&[("base/k/init.lua", ""), ("base/nvim/Init.lua", ""), ("pc/local.lua", "")]),
        repo("targets that differ in case", rig("", &[("lin", "linux", zshrc), ("mac", "mac", zshrc), ("win", "windows", zshrc)], ""))
            .with(&[("base/zshrc", "")]),
        lin("two modes of one leaf", "m.json(\"~/.app.json\", { a: 1, b: 1, c: local(1), l: [1], s: sync(\"a\", [\"a\", \"b\"]) });\nm.json(\"~/.app.json\", { a: local(1), b: 1, l: local([1]), s: sync(\"a\", [\"b\", \"a\"]) });\nm.when(env.MODE.is(\"x\"), () => m.json(\"~/.app.json\", { c: 1 }));\nm.json(\"~/.app.json\", local({ a: { b: 1 }, b: enforce({ c: [1, \"x\", null] }) }));"),
        lin("parts of a gitconfig", "m.gitconfig(\"~/.g\", { Core: { AutoCRLF: \"true\" }, color: { diff: \"auto\" }, x: { y: false } });\nm.gitconfig(\"~/.g\", { core: { autocrlf: \"false\" }, color: { diff: { old: \"red\" } }, X: { y: \"false\" } });\nm.when(env.MODE.is(\"x\"), () => m.gitconfig(\"~/.g\", { core: { autocrlf: \"input\", AutoCRLF: \"false\" } }));"),
        lin("formats that cannot hold a value", "m.ini(\"~/.i\", { a: { b: { c: 1 } } });\nm.ini(\"~/.j\", { a: [1] });\nm.toml(\"~/.t\", { a: null });\nm.toml(\"~/.u\", { a: 12345678901234567000 });\nm.gitconfig(\"~/.g\", { a: 1 });\nm.gitconfig(\"~/.h\", { a: { \"b c\": 1 } });\nm.json(\"~/.k\", [1]);\nm.json(\"~/.l\", m.home);\nm.text(\"~/.l\", \"x\");\nm.link(\"~/.l\", \"x\");\nm.text(\"~/.l\", \"y\");"),
        lin("steps that clash", "m.step(\"a\", { check: onPath(\"x\"), run: shell`x`, undo: shell`u`, env: { A: env.X } });\nm.step(\"a\", { check: isLink(\"~/x\"), run: shell`y ${1}` });\nm.step(\"b\", { check: onPath(\"x\"), run: shell`x`, undo: shell`u`, env: { A: env.X } });\nm.step(\"c\", { check: onPath(\"x\"), run: shell`x`, undo: shell`u`, env: { A: env.Y, a: 1, \"1x\": 1, \"\": 1, PATH: 1, aqt_rig_x: 1, \"\\u00e9\": 2, Home: true } });"),
        repo("PowerShell", rig("", &[("win", "windows", "m.step(\"a\", { check: pwsh`Test-Path x`, run: pwsh`y \"$z\"`, undo: pwsh`z` });")], "default: { windows: \"win\" }")),
        lin("texts and values", "m.text(\"~/.t\", fmt`a ${env.A} \\` ${\"$\"}{b} \\\\ ${m.home}`);\nm.text(\"~/.u\", `x ${env.B.or(m.arch)} y`);\nm.json(\"~/.j\", { \"k<&>\\u2028\\u0001\\u00e9\\u{1f600}\\u200b\\u0301\": [1.5, 1e21, 1e-7, -0, true, null, { a: env.C }], w: m.wsl });\nm.when(m.hostname.is(\"a\\\"b\"), () => m.when(env.D.is(3), () => m.clean(\"~/a,b\", \"~/c\")));\nm.link(\"~/x,y\", \"a,b\");"),
        repo("the same call in a loop", rig("const each = (m: any) => { for (const n of [1, 2]) m.json(\"~/.x\", { n }); };", &[("lin", "linux", "each(m);"), ("dev", "linux", "each(m);")], "")),
        lin("nothing", ""),
    ]
}

fn marks() -> Vec<Fixture> {
    let folder = "m.link(\"~/.config/git\", \"git\", { sync: true });";
    let file = "m.link(\"~/.gitconfig\", \"git/gitconfig\", { sync: true });";
    let skills = "m.skills(\"~/.claude/skills\", \"common/agents/skills\");";
    [
        (
            "a marked folder around the skills",
            format!("{skills}\nm.link(\"~/agentsdir\", \"common/agents\", {{ sync: true }});"),
        ),
        (
            "a marked file in the skills",
            format!(
                "{skills}\nm.link(\"~/r\", \"common/agents/skills/review\", {{ sync: true }});"
            ),
        ),
        ("a marked file inside a marked folder", format!("{file}\n{folder}")),
        ("a marked folder around a marked file", format!("{folder}\n{file}")),
        (
            "two links to one source",
            format!("{folder}\nm.link(\"~/.git2\", \"git/\", {{ sync: true }});"),
        ),
        ("a folder only one of them marks", format!("{file}\nm.link(\"~/.config/git\", \"git\");")),
        ("a mark outside the repo", "m.link(\"~/x\", \"../x\", { sync: true });".into()),
    ]
    .into_iter()
    .map(|(name, body)| lin(name, &body).with(&[("git/gitconfig", ""), SKILL]))
    .collect()
}

fn skills() -> Vec<Fixture> {
    let one = |name, call: &str| lin(name, call).with(&[SKILL]);
    let at = |dirs: &[&str]| -> String {
        dirs.iter().map(|dir| format!("m.skills(\"{dir}\", \"common/agents/skills\");\n")).collect()
    };
    let names = "const agent = (m: any, dir: string) =>\n  m.skills(dir, \"common/agents/skills\", OPTIONS);";
    let agents = "agent(m, \"~/.claude/skills\");\nagent(m, \"~/.agents/skills\");";
    let named = |name, options: &str| {
        repo(name, rig(&names.replace("OPTIONS", options), &[("lin", "linux", agents)], ""))
            .with(&[SKILL])
    };
    vec![
        repo(
            "rig() with skills",
            rig("", &[("lin", "linux", "m.json(\"~/.x.json\", { skills: 1, default: 2 });\nm.skills(\"~/.claude/skills\", \"common/agents/skills\", { requires: { reviwe: \"gh\" } });")], "default: { linux: \"lni\" }, skills: { requires: { review: \"gh\" } }"),
        )
        .with(&[SKILL]),
        one("folders of several agents", "m.skills(\"~/.claude/skills\", \"common/agents/skills\", { exclude: [\"pdf-*\"], requires: { review: \"gh\" } });\nm.skills(\"~/.agents/skills\", \"common/agents/skills\", { only: [\"review\", \"git-*\", \"*/lint\", \"[a-c]-?\", \"[^a-z]\", \"\\\\r*\"] });\nm.skills(\"~/own/skills\", \"./common//agents/skills/\");"),
        one("a folder outside the home folder", &at(&["~/../shared", "~/a..b"])),
        one("folders that overlap", &at(&["~/skills", "~/skills/inner", "~/skills/", "~/Skills/x"])),
        one("sigmas are one letter", &at(&["~/\u{3a3}", "~/\u{3c2}/inner", "~/\u{3c3}"])),
        named("agents that share a folder", "{}").patched(|plan| {
            let call = plan["profiles"]["lin"]["skills"][0].clone();
            plan["profiles"]["lin"]["skills"].as_array_mut().unwrap().push(call);
        }),
        one("a source outside the repo", "m.skills(\"~/.claude/skills\", \"../skills\");\nm.skills(\"~/.b/skills\", \"/skills\");"),
        one("the root as source", "m.skills(\"~/.claude/skills\", \"./\");"),
        one("malformed patterns", "m.skills(\"~/.claude/skills\", \"common/agents/skills\", { only: [\"review[\", \"[]a]\", \"[a-]\", \"a\\\\\", \"[a\\\\]b]\", \"\"], exclude: [\"[-a]\", \"*[\"] });"),
        one("options of the wrong shape", "m.skills(\"~/.claude/skills\", \"common/agents/skills\", { only: \"review\", exlude: [], requires: [\"a\"], exclude: [[\"a\"], 1, null, true] });\nm.skills(\"~/.c/skills\", \"common/agents/skills\", { requires: { review: [1], lint: 2 } });"),
        named("names that are no skill", "{ only: [\"review\", \"rev*\"], exclude: [\"deleted\", \"[x]\"], requires: { \"rev*\": \"gh\" } }"),
        named("skills in groups, two with one name", "{ only: [\"lint\", \"tstack/lint\", \"tstack/lin\"], exclude: [\"pstack/*\"], requires: { lint: \"gh\", \"tstack/lint\": \"x\" } }")
            .with(&[("common/agents/skills/tstack/lint/SKILL.md", ""), ("common/agents/skills/pstack/Review/SKILL.md", ""), ("common/agents/skills/a/b/c/SKILL.md", "")]),
        repo(
            "calls with two sources",
            rig(
                "const agent = (m: any, dir: string, from: string) => m.skills(dir, from);",
                &[
                    ("lin", "linux", "m.skills(\"~/.claude/skills\", \"common/agents/skills\");\nm.skills(\"~/.agents/skills\", \"mac/skills\");"),
                    ("mac", "mac", "m.skills(\"~/.claude/skills\", \"mac/skills\");"),
                    ("win", "windows", "agent(m, \"~/.claude/skills\", \"common/agents/skills\");\nagent(m, \"~/.agents/skills\", \"mac/skills\");"),
                ],
                "",
            ),
        )
        .with(&[SKILL, ("mac/skills/xcode/SKILL.md", "")]),
        repo("a skills folder that a link holds", {
            let skills = at(&["~/.claude/skills", "~/.cursor/skills", "~/.Config/aqt-rig", "~/.claude/skills/x"]);
            let body = |link: &str| format!("{link}\n{skills}");
            rig(
                "",
                &[("lin", "linux", &body("m.link(\"~/.cursor\", \"base/agents\");")), ("mac", "mac", &body("m.link(\"~/.Claude/skills\", \"base/agents/skills\");"))],
                "",
            )
        })
        .with(&[SKILL, ("base/agents/skills/review/SKILL.md", "")]),
        one("a source that does not exist", "m.skills(\"~/.claude/skills\", \"common/agents/skils\");"),
        one("a source to be filled", "m.skills(\"~/.claude/skills\", \"common/agents/new\");"),
        one("a source that is a file", "m.skills(\"~/.claude/skills\", \"common/agents/skills/review/SKILL.md\");"),
        one("copied skills", "m.skills(\"~/.claude/skills\", \"common/agents/skills\");")
            .with(&[("common/agents/upstream-skills.json", "{\"sources\": [{\"skills\": {\"review\": \"x\"}}]}")]),
        one("skills behind links", "m.skills(\"~/.claude/skills\", \"linked\", { only: [\"inner\", \"review\", \"gone\"] });")
            .with(&[("elsewhere/inner/SKILL.md", "")])
            .linking(&[("linked", "common/agents/skills"), ("common/agents/skills/group", "../../../elsewhere"), ("common/agents/skills/dead", "nowhere")]),
    ]
}

fn preferences() -> Vec<Fixture> {
    let app = |name, shared: Option<&str>| {
        let body = "m.json(\"~/.app.json\", { ui: { theme: sync(\"dark\", [\"dark\", \"light\"]), wide: sync(true) } });\nm.gitconfig(\"~/.g\", { a: { b: 1 } });";
        let fixture = lin(name, body);
        match shared {
            Some(shared) => fixture.with(&[(THEME, shared)]),
            None => fixture,
        }
    };
    let value = |value: &str| {
        format!(
            "{{\"target\": \"~/.app.json\", \"key\": [\"ui\", \"theme\"], \"value\": {value}}}\n"
        )
    };
    vec![
        app("no shared value", None),
        app("a shared value", Some(&value("\"light\""))),
        app("a shared value that is not allowed", Some(&value("\"dim\""))),
        app("a shared value of another type", Some(&value("[true]"))),
        app("a shared value and more", Some(&(value("\"light\"") + "{}"))),
        app(
            "a shared value of another key",
            Some("{\"target\": \"~/.app.json\", \"key\": [\"ui\"], \"value\": \"light\"}"),
        ),
        app(
            "a shared value with an unknown field",
            Some(
                "{\"target\": \"~/.app.json\", \"key\": [\"ui\", \"theme\"], \"value\": \"light\", \"x\": 1}",
            ),
        ),
        app("a shared value that is too long", Some(&(value("\"light\"") + &" ".repeat(5000)))),
        app("a folder where a shared value belongs", None).with(&[("preferences/THEME/x", "")]),
        app("a link where a shared value belongs", None)
            .with(&[("light.json", &value("\"light\""))])
            .linking(&[("preferences/THEME", "../light.json")])
            .with(&[("preferences/x", "")]),
        app("a file where the preferences belong", None).with(&[("preferences", "")]),
    ]
}

fn files() -> Vec<Fixture> {
    let plain = |name| repo(name, rig("", &DEV_AND_LIN, DEFAULT));
    vec![
        plain("rig.yaml has a problem").with(&[("rig.yaml", "sync: {every: soon}\ntimers: {}\n")]),
        plain("rig.yaml does not parse").with(&[("rig.yaml", "a: @x\n")]),
        Fixture { name: "no rig.yaml", files: vec![("rig.ts", "x".into())], links: vec![], patch: None },
        Fixture { name: "no rig.yaml but machines", files: vec![("machines.yaml", "m-1: dev\nm 1: x\n".into())], links: vec![], patch: None },
        Fixture { name: "rig.yaml is a folder", files: vec![("rig.yaml/x", String::new())], links: vec![], patch: None },
        repo("rig.ts does not parse", "import {\nconst".into()),
        repo("rig.ts throws", "\nthrow new Error(\"no\");\n".into()),
        repo("rig.ts exports nothing", "export {};\n".into()),
        repo("rig.ts imports what is not there", "import \"./x.ts\";\n".into()),
        plain("machines of every kind").with(&[(
            "machines.yaml",
            "m-1: dve\nm-2: lin\nm-2: dev\nm-3:\nm-4: [dev]\nm-5: &a dev\nm-6: *a\n? [x]\n: dev\n&b m-7: dev\nm 8: dev\n<<: {m-9: dev}\nm-10: \"\"\nm-11: !!binary ZGV2\nm-12: nope\n001: dev\n",
        )]),
        plain("machines that do not parse").with(&[("machines.yaml", "m-1: dev\n  x: [\n")]),
        plain("machines that are a list").with(&[("machines.yaml", "- m-1\n")]),
        plain("machines that are empty").with(&[("machines.yaml", "# none\n")]),
        plain("machines of two documents").with(&[("machines.yaml", "m-1: dev\n---\nm-2: x\n")]),
    ]
}

pub fn all() -> Vec<Fixture> {
    [calls(), patches(), marks(), skills(), preferences(), files()].into_iter().flatten().collect()
}
