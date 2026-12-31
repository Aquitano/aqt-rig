//! Sample repos used to check plan and diagnostic stability.

use std::path::Path;

pub struct Repo {
    pub name: String,
    pub files: Vec<(String, Vec<u8>)>,
    pub links: Vec<(String, String)>,
}

pub fn copy(from: &Path, to: &Path) {
    std::fs::create_dir_all(to).unwrap();
    for entry in std::fs::read_dir(from).unwrap() {
        let entry = entry.unwrap();
        let target = to.join(entry.file_name());
        if entry.file_type().unwrap().is_dir() {
            copy(&entry.path(), &target)
        } else {
            std::fs::copy(entry.path(), target).unwrap();
        }
    }
}

/// The example repo with every module of the library and of Argus in its profiles.
pub fn module_repo(root: &Path) {
    let source = Path::new(env!("CARGO_MANIFEST_DIR")).join("../../");
    copy(&source.join("examples/config-repo"), root);
    copy(&source.join("internal/rigts/lib"), &root.join("lib"));
    copy(&source.join("hub/rig/modules"), &root.join("modules"));
    let asset = |name: &str| {
        format!(
            "{name}: {{ url: \"https://example.org/{name}\", sha256: \"{}\" }}",
            "aB".repeat(32)
        )
    };
    let assets: Vec<_> = ["linux", "mac", "windows"]
        .iter()
        .flat_map(|os| [asset(&format!("{os}_amd64")), asset(&format!("{os}_arm64"))])
        .collect();
    std::fs::write(
        root.join("lib/argus/release.ts"),
        format!("export const release = {{\n  {},\n}} as const;\n", assets.join(",\n  ")),
    )
    .unwrap();
    let digests: Vec<_> = ["linux", "darwin", "windows"]
        .iter()
        .flat_map(|os| {
            ["x64", "arm64"].map(|cpu| format!("\"{os}-{cpu}\": \"{}\"", "aB".repeat(32)))
        })
        .collect();
    std::fs::write(
        root.join("lib/turnstash/release.ts"),
        format!(
            "export const release = {{ version: \"1.0.0\", sha256: {{ {} }} }} as const;\n",
            digests.join(", ")
        ),
    )
    .unwrap();
    std::fs::write(
        root.join("rig.ts"),
        r#"import { env, fmt, local, profile, rig, sync, type Machine } from "aqt-rig";
import { cliproxy } from "./lib/cliproxy/index.ts";
import { gitIdentities } from "./lib/git/index.ts";
import { t3code } from "./lib/t3code/index.ts";
import { codingAgents } from "./modules/agents.ts";
import { base } from "./modules/base.ts";
import { enrolled, pilot } from "./modules/fleet.ts";

function all(m: Machine) {
  base(m);
  codingAgents(m);
  gitIdentities(m, {
    work: { under: ["~/work", "~/work/nested/"], email: env.WORK_EMAIL, name: "Me" },
    home: { under: "~/home", email: fmt`me@${m.hostname}`, signingKey: env.KEY },
  });
  t3code(m, { agents: ["claude"], limits: { url: "http://127.0.0.1:8317", managementKey: env.MANAGEMENT } });
  m.json("~/.app.json", { theme: sync("dark", ["dark", "light"]), size: local(12), list: [1, 2.5, null] });
}

export default rig({
  profiles: {
    linux: profile("linux", all, pilot, (m) => cliproxy(m, { key: env.KEY, managementKey: env.MANAGEMENT })),
    mac: profile("mac", all, enrolled),
    windows: profile("windows", all, enrolled),
  },
  default: { linux: "linux", mac: "mac", windows: "windows" },
});
"#,
    )
    .unwrap();
}

const HEAD: &str = "import { env, fmt, local, onPath, profile, pwsh, rig, script, shell, sync, enforce, unchanged, download, installer, type Machine } from \"aqt-rig\";\n";

struct Repos(Vec<Repo>);

impl Repos {
    fn add(&mut self, name: impl Into<String>, files: &[(&str, &str)]) {
        self.linked(name, files, &[]);
    }

    fn linked(&mut self, name: impl Into<String>, files: &[(&str, &str)], links: &[(&str, &str)]) {
        self.0.push(Repo {
            name: name.into(),
            files: files
                .iter()
                .map(|(file, text)| ((*file).into(), text.as_bytes().to_vec()))
                .collect(),
            links: links.iter().map(|(link, target)| ((*link).into(), (*target).into())).collect(),
        });
    }

    /// `rig.ts` runs `top` from its third line, and `inside` in its one profile from the second line after `top`.
    fn run(&mut self, name: impl Into<String>, top: &str, inside: &str, files: &[(&str, &str)]) {
        let rig = format!(
            "{HEAD}\n{top}\nexport default rig({{ profiles: {{ lin: profile(\"linux\", (m) => {{\n{inside}\n}}) }} }});\n"
        );
        let mut all = vec![("rig.ts", rig.as_str())];
        all.extend(files);
        self.add(name, &all);
    }

    /// `rig.ts` writes the text of each value into its plan.
    fn show(&mut self, name: &str, values: &[&str]) {
        let shown: Vec<_> = values
            .iter()
            .map(|value| format!("(() => {{ try {{ return String({value}); }} catch (error) {{ return \"throws \" + (error as Error).name; }} }})()"))
            .collect();
        self.run(
            name,
            &format!("const shown = [\n{}\n];", shown.join(",\n")),
            "  m.json(\"~/shown.json\", { shown });",
            &[],
        );
    }

    /// `rig.ts` puts a data file into its plan.
    fn data(&mut self, file: &str, text: &str) {
        let name = format!("{file} {text:?}");
        self.run(
            name.chars().take(90).collect::<String>(),
            &format!("import data from \"./{file}\";"),
            "  m.json(\"~/data.json\", { data });",
            &[(file, text)],
        );
    }
}

pub fn small_repos() -> Vec<Repo> {
    let mut repos = Repos(Vec::new());
    imports(&mut repos);
    data(&mut repos);
    errors(&mut repos);
    language(&mut repos);
    determinism(&mut repos);
    calls(&mut repos);
    repos.0
}

fn imports(repos: &mut Repos) {
    for specifier in [
        "node:fs",
        "left-pad",
        "https://example.com/x.ts",
        "./a.ts?v=1",
        "./a.ts#v",
        "../outside.ts",
        "../../far/outside.txt",
        "./node_modules/x/index.js",
        "./.git/config.json",
        "./.env.local",
        "./.rig/mapper/package.json",
        "./.rig/lib/agents/index.ts",
        "./$rig.ts",
        "./%24rig.ts",
        "./missing.ts",
        "./a",
        "./folder/",
        "./",
        "/x.ts",
        "//host/x.ts",
        "file:/x.ts",
        "file:x.ts",
        "file:///x.ts",
        "./a%zz.ts",
        "./%61.ts",
        "./a b.ts",
        "./a'(b).ts",
        "./a.ts/b.ts",
        "aqt-rig/git",
        "aqt-rig/agents/adapters/codex",
        "aqt-rig/nope",
        "aqt-rig/",
        "",
        ".",
        "..",
        "a.ts",
        "./folder/../a.ts/",
        "./x.json",
        "...//a.ts",
        "./a[1].ts",
        "./%7Ea.ts",
    ] {
        repos.run(
            format!("import {specifier:?}"),
            &format!("\nimport \"{specifier}\";"),
            "",
            &[("a.ts", "export {};\n"), ("folder/b.ts", "")],
        );
        repos.run(
            format!("import() {specifier:?}"),
            &format!("\nawait import(\n \"{specifier}\");"),
            "",
            &[("a.ts", "export {};\n"), ("folder/b.ts", "")],
        );
    }
    for specifier in [
        "./folder/../a.ts",
        "././a.ts",
        "./folder/.././folder//../a.ts",
        "./$a.ts",
        "./a@1,2;3=4&5+6.ts",
        "./\u{e4} b.ts",
        "./.rig/aqt-rig.ts",
    ] {
        let file = specifier.rsplit("./").next().unwrap();
        repos.run(
            format!("import {specifier:?}"),
            &format!("import * as all from \"{specifier}\";\nconst names = Object.keys(all);"),
            "  m.json(\"~/a.json\", names);",
            &[
                ("a.ts", "export const a = 1;\n"),
                (if file.contains("rig.ts") { "b.ts" } else { file }, "export const a = 1;\n"),
            ],
        );
    }
    repos.run("an escaped specifier has no line", "\nimport \"./miss\\x69ng.ts\";", "", &[]);
    repos.run("a control character", "\nimport \"./a\\u0001.ts\";", "", &[]);
    repos.run("a backslash", "\nimport \"./a\\\\b.ts\";", "", &[]);
    repos.run("a type import comes first", "import type { A } from \"./missing.ts\";\ntype B = import(\"./missing.ts\").B;\nimport \"./missing.ts\";", "", &[]);
    repos.run("only type imports", "import type { A } from \"./missing.ts\";\ntype B = import(\"./missing.ts\").B;\nexport type { C } from \"./missing.ts\";", "", &[]);
    repos.run(
        "a re-export of types that is missing",
        "\nexport { type T } from \"./missing.ts\";",
        "",
        &[],
    );
    repos.run(
        "a re-export of types that runs its module",
        "export { type T as U } from \"./a.ts\";",
        "",
        &[("a.ts", "export type T = 1;\nconsole.log(\"ran\");\n")],
    );
    repos.run("an empty import of types", "import { type A } from \"./missing.ts\";", "", &[]);
    repos.run(
        "a missing file two imports deep",
        "import \"./a.ts\";",
        "",
        &[("a.ts", "\n\nimport {\n  b,\n} from \"./b.ts\";\n")],
    );
    repos.run(
        "a missing file behind a folder that is a file",
        "import \"./opt/a.ts\";",
        "",
        &[("opt", "")],
    );
    repos.run(
        "a computed import",
        "const { a } = await import(\"./fol\" + [\"der\", \"a.ts\"].join(\"/\"));",
        "  m.text(\"~/a\", a);",
        &[("folder/a.ts", "export const a = import.meta.url.split(\"/\").pop();\n")],
    );
    repos.run(
        "a computed import that is missing",
        "\nconst name = \"b\";\nawait import(`./${name}.ts`);",
        "",
        &[],
    );
    repos.run(
        "missing files that rig.ts caught",
        "for (const name of [\"x\", \"y\"]) try { await import(`./${name}.ts`); } catch {}",
        "",
        &[],
    );
    repos.run("an import refused in a function", "const load = async () => {\n  await 0;\n  return import(\"../outside.ts\");\n};\nawait load();", "", &[]);
    repos.run(
        "a missing file rig.ts throws again",
        "try {\n  await import(\"./missing.ts\");\n} catch (error) {\n  throw error;\n}",
        "",
        &[],
    );
    repos.run(
        "an import in eval",
        "const { a } = await eval(\"import('./a.ts')\");",
        "  m.text(\"~/a\", a);",
        &[("a.ts", "export const a = \"a\";\n")],
    );
    repos.run(
        "an import rig.ts does not wait for",
        "void import(\"./a.ts\");",
        "",
        &[("a.ts", "console.log(\"ran\");\n")],
    );
    for broken in [
        "export const = ;\n",
        "throw new Error(\"no\");\n",
        "import \"./missing.ts\";\n",
        "import \"./throws.ts\";\nexport { value } from \"./value.ts\";\n",
        "import \"./throws.ts\";\nexport * from \"./value.ts\";\n",
        "import { nope } from \"./value.ts\";\n",
        "import \"../outside.txt\";\n",
    ] {
        let files = [
            ("broken.ts", broken),
            ("throws.ts", "throw new Error(\"no\");\n"),
            ("value.ts", "\nexport const value = 1;\n"),
        ];
        repos.run(
            format!("caught twice {broken:?}"),
            "for (const _ of [1, 2]) try { await import(\"./broken.ts\"); } catch {}",
            "",
            &files,
        );
        repos.run(format!("not caught {broken:?}"), "\nawait import(\"./broken.ts\");", "", &files);
        repos.run(format!("static {broken:?}"), "\nimport \"./broken.ts\";", "", &files);
    }
    repos.run(
        "code that runs while an import is refused",
        "let stack: any;\nObject.defineProperty(Error.prototype, \"message\", { set() { stack = new TypeError().stack; }, configurable: true });\nfor (const name of [\"broken\", \"missing\"]) try { await import(`./${name}.ts`); } catch {}",
        "",
        &[("broken.ts", "export const = ;\n")],
    );
    repos.run("modules that import each other", "import { a } from \"./a.ts\";", "  m.text(\"~/a\", a());", &[("a.ts", "import { b } from \"./b.ts\";\nexport const one = 1;\nexport const a = () => b();\n"), ("b.ts", "import { one } from \"./a.ts\";\nexport const b = () => `b${one}`;\n")]);
    repos.run(
        "a module that imports rig.ts",
        "import { late } from \"./a.ts\";\nexport const here = \"rig\";",
        "  m.text(\"~/a\", late());",
        &[("a.ts", "import { here } from \"./rig.ts\";\nexport const late = () => here;\n")],
    );
    repos.run("import.meta", "const { url, filename, dirname } = import.meta;\nconst same = [url.endsWith(\"/rig.ts\"), url.startsWith(\"file:///\"), filename.endsWith(\"rig.ts\"), filename.startsWith(dirname), Object.keys(import.meta).join()];", "  m.json(\"~/meta.json\", same);", &[]);
    repos.run("the folder of this machine", "", "  m.text(\"~/leak\", import.meta.dirname);", &[]);
    repos.run(
        "the URL of this machine",
        "",
        "  m.json(\"~/leak\", { [import.meta.url]: 1 });",
        &[],
    );
    repos.run("the folder in what it prints", "console.log(import.meta.filename, 1, null, { a: 1 }, [1, [2]]);\nconsole.error(import.meta.url);", "", &[]);
    repos.run(
        "a script of type commonjs",
        "import { a } from \"./a.js\";",
        "  m.text(\"~/a\", a);",
        &[("package.json", "{\"type\":\"commonjs\"}"), ("a.js", "export const a = \"esm\";\n")],
    );
    repos.run(
        "a .mts and a .mjs file",
        "import a from \"./a.mts\";\nimport b from \"./b.mjs\";",
        "  m.text(\"~/a\", `${a}${b}`);",
        &[("a.mts", "export default 1 as number;\n"), ("b.mjs", "export default 2;\n")],
    );
    repos.run(
        "types in a .js file",
        "import \"./a.js\";",
        "",
        &[("a.js", "\nconst a: number = 1;\n")],
    );
    repos.run("attributes", "import a from \"./a.json\" with { type: \"json\" };\nconst b = await import(\"./a.json\", { with: { type: \"json\" } });\nexport { default as c } from \"./a.json\" with { type: \"json\" };", "  m.json(\"~/a\", [a, b.default]);", &[("a.json", "{\"a\":1}")]);
    repos.add("no rig.ts", &[("rig.yaml", "")]);
    repos.add("no default export", &[("rig.ts", "export const a = 1;\n")]);
    repos.add(
        "a default export that is no rig()",
        &[("rig.ts", "export default { profiles: {} };\n")],
    );
    repos.add("an empty rig.ts", &[("rig.ts", "")]);
    let importing = |file: &str| {
        format!("{HEAD}\nimport \"./{file}\";\nexport default rig({{ profiles: {{}} }});\n")
    };
    repos.linked(
        "a file behind a link",
        &[("rig.ts", &importing("a.ts")), ("b.ts", "")],
        &[("a.ts", "b.ts")],
    );
    repos.linked(
        "a folder behind a link",
        &[("rig.ts", &importing("a/b.ts")), ("c/b.ts", "")],
        &[("a", "c")],
    );
    repos.linked(
        "a link out of the repo",
        &[("rig.ts", &importing("a.ts"))],
        &[("a.ts", "../outside.ts")],
    );
    repos.linked("a link to nothing", &[("rig.ts", &importing("a.ts"))], &[("a.ts", "nowhere.ts")]);
    repos.linked(
        "links in a circle",
        &[("rig.ts", &importing("a.ts"))],
        &[("a.ts", "b.ts"), ("b.ts", "a.ts")],
    );
}

fn data(repos: &mut Repos) {
    for text in [
        "{\"a\": 1, \"__proto__\": {\"b\": 2}, \"2\": 1, \"1\": 2}",
        "{\"a\": \"b: \\\"c\\\"\", \"b\" : [\"a\", \"a\", {\"a\": -1.5e-3}], \"\": \"\\\\\"}",
        "[1, 2.50, 1e3, -0, 0.1, 1E-7, true, null]",
        "\"text\"",
        "12",
        "null",
        "",
        " ",
        "{",
        "{\n\"a\": 1,\n}",
        "{\n  \"a\": 1\n  \"b\": 2\n}",
        "{\n\"a\": 1,\n\"a\": 2\n}",
        "{\"a\": 1, \"\\u0061\": 2}",
        "[\n1,\n9007199254740993]",
        "[9007199254740991, -9007199254740991]",
        "[9007199254740992]",
        "[1e400]",
        "[\n1.5e16]",
        "[9007199254740991.5]",
        "[01]",
        "[+1]",
        "[.5]",
        "[1.]",
        "[1,\n]",
        "{\"a\": 1,,}",
        "[1,",
        "[nul]",
        "[1] 2",
        "[1]\n\n]",
        "\u{feff}{\"bom\": true}",
        "[\"\\ud800\"]",
        "[\"\\ud83d\\ude00 \u{1f600}\"]",
        "[\"a\nb\"]",
        "[\"\\x\"]",
        "// no\n{}",
        "{\"a\": [{\"b\": 1, \"b\": 2}]}",
        "\"\u{2028}\"",
        "{\n  \"a\": 1,\n  // note\n  \"b\": 2\n}",
        "{\n  \"a\": 1,\n\n\n  b: 2\n}",
        "[1,\n:",
        "[1,\n\n]",
        "[1,\n,2]",
        "[1,\n  }",
        "{\n  \"a\": tru\n}\n",
        "{\n  \"a\": 1.\n}\n",
    ] {
        repos.data("data.json", text);
    }
    for text in [
        "",
        "a = 1\nb = 'x'\n[c]\nd = [1, 2.5, true]\n",
        "a = 0x1F\nb = 0o17\nc = 0b11\nd = 1_000\ne = +5\nf = -0\n",
        "a = 1.0\nb = 1e3\nc = 6.02E-2\nd = +1.5\n",
        "a = 1_000.5\n",
        "\na = inf\n",
        "\na = nan\n",
        "\na = 9007199254740992\n",
        "a = 9223372036854775807\n",
        "a = 9223372036854775808\n",
        "a = 0x20_0000_0000_0000\n",
        "a = 1979-05-27T07:32:00Z\nb = 1979-05-27 07:32:00.5\nc = 1979-05-27\nd = 07:32:00\ne = 1979-05-27t07:32:00z\nf = 1979-05-27T00:32:00.999999-07:00\n",
        "a = 07:32\n",
        "a = 1979-02-30\n",
        "a = 1979-05-27T07:32Z\n",
        "a = 1\na = 2\n",
        "a = 1\n[a]\n",
        "[a]\n[a]\n",
        "a.b = 1\na.c = 2\nd = 3\n",
        "a.b = 1\n[a]\nc = 1\n",
        "[[a]]\nb = 1\n[[a]]\nb = 2\n[a.c]\nd = 1\n",
        "a = { b = 1, c.d = 2 }\n",
        "a = { b = 1, }\n",
        "a = {\n b = 1\n}\n",
        "a = \"\\e\"\n",
        "a = \"\\x41\"\n",
        "a = \"\"\"\nx\ny\\\n  z\"\"\"\nb = '''\n'q' '''\n",
        "\"quoted key\" = 1\n'2' = 2\n1 = 3\n\"\" = 4\n",
        "\n\na = !\n",
        "a = [1,\n2,\n!]\n",
        "a =\n",
        "[a\n",
        "a 1\n",
        "\u{feff}a = 1\n",
        "a = \"\\ud800\"\n",
        "__proto__ = 1\n",
        "a = [\n 1, # c\n 'x',\n]\n",
        "[b.a]\nx = 1\n[a]\n[b]\ny = 2\n",
        "[x.y.z]\n[x]\n[x.a]\n",
        "a = \"\t\"\n",
        "a = \"\u{1}\"\n",
        "a = 1 b = 2\n",
        "a = 01\n",
        "a = 1__0\n",
        "a = tru\n",
        "a = \"x\n\"\n",
        "a = \"x\nb = 1\n",
        "a = 'x\nb = 'y'\n",
        "a = \"\"\"x\nb = 1\n",
        "[a]\nb = 1\n\n[a.b]\nc = 1\n",
        "a = [1,\n2\nb = 3\n",
        "a = 1\nb 2\nc = 3\n",
        "a = [ { b = 1 }, { b = 2 } ]\r\nc = 3\r\n",
    ] {
        repos.data("data.toml", text);
    }
    for text in [
        "",
        "# nothing\n",
        "---\n",
        "a: 1\nb: [x, 'y', \"z\"]\nc:\n  - d: 1\n  -\n",
        "text",
        "- 1\n- 2\n",
        "a: yes\nb: on\nc: True\nd: 'true'\ne: FALSE\nf: y\n",
        "a: ~\nb: null\nc:\nd: Null\n",
        "a: 0777\nb: 0o17\nc: 0x1F\nd: 0b11\ne: 1_000\nf: +5\ng: -5\nh: 089\ni: -0\nj: 1__0\nk: 0_7\n",
        "a: 1.5\nb: .5\nc: 1.\nd: 1e3\ne: 1.0\nf: -1.5e-3\ng: 1_0.5\nh: 1e400\ni: '1'\nj: 1:30\nk: +.5\nl: .\nm: .e1\nn: -\n",
        "a: 1\nb: .nan\n",
        "\na: .inf\n",
        "a: -.INF\n",
        "\n\na: 9007199254740992\n",
        "a: 18446744073709551615\n",
        "a: 18446744073709551616\n",
        "a: 1e16\n",
        "a: 2026-01-15\nb: 2026-01-15T10:00:00Z\nc: 2026-01-15 10:00:00\nd: 2026-1-5\n",
        "a: 1\na: 2\n",
        "a: 1\n'a': 2\n",
        "1: a\n\"1\": b\n",
        "a: &x 1\nb: *x\n",
        "a: 1\nb: &x [1]\n",
        "&x a: 1\n",
        "a: *nope\n",
        "<<: {a: 1}\n",
        "'<<': 1\n",
        "a: <<\n",
        "? [a]\n: 1\n",
        "? a\n: 1\n? b\n",
        "{a: 1, b: [1, {c: d}]}\n",
        "[a, b: c]\n",
        "a: !!str 5\nb: !!int \"5\"\nc: !!float 5\nd: !!null ''\ne: !!bool true\nf: ! 5\ng: !!timestamp 2026-01-01\n",
        "a: !!int x\n",
        "a: !!bool yes\n",
        "a: !!binary aGk=\n",
        "a: !custom 1\n",
        "a: !!seq [1]\nb: !x {c: 1}\n",
        "a: !!int 1.5\n",
        "a: |\n  one\n  two\nb: >-\n  one\n  two\n\n  three\nc: |+\n  x\n\n",
        "a: \"x\\ty\\u00e4\\\n  z\"\nb: 'it''s'\n",
        "---\na: 1\n---\na: 2\n",
        "a: 1\n...\n",
        "a: 1\n--- \n",
        "%YAML 1.2\n---\na: 1\n",
        "%YAML 1.1\n---\na: 1\n",
        "a: !!str\nb: ! 'x'\n",
        "a: [1\n",
        "\na: 1\n b: 2\n",
        "a:\n\t- 1\n",
        "a: b: c\n",
        "a: 'x\n",
        "a: @x\n",
        "a: %x\n",
        "- a\nb: 1\n",
        "a: \"\\q\"\n",
        "\u{feff}a: 1\n",
        "__proto__: 1\n",
        "a: 1 # c\n#d\nb: x#y\n",
        "a: x\n  y\nb: \"m\n\n  n\"\n",
        "- - 1\n  - 2\n- a: 1\n  b: 2\n",
        "a: {b: 1\n",
        "key with spaces: v\n",
        "a: ''\n? ''\n: 1\n",
        "a: \u{1}\n",
        "run: |\n  one\n  two",
        "a: >-\n  one two",
        "- |\n abcdefg",
        "a: |\n  one\n  ",
        "a: |+\n  one\n\n  ",
        "a: \"x\\",
        "a: [!b,c]\n",
        "a: 1\n\t\nb: 2\n",
        "a: 1\n\t# x\nb: 2\n",
        "- : 1\n",
        "-\tx\n",
        "...\na: 1\n",
        "a: 1\n---\nb: [\n",
    ] {
        repos.data(if text.len() % 2 == 0 { "data.yaml" } else { "data.yml" }, text);
    }
    repos.run("data is frozen and shared", "import a from \"./a.yaml\";\nconst { default: b } = await import(\"./a.yaml\");\nconst frozen = [a === b, Object.isFrozen(a), Object.isFrozen(a.b), Object.isFrozen(a.b[0]), Object.getPrototypeOf(a) === Object.prototype];", "  m.json(\"~/a\", frozen);", &[("a.yaml", "b: [{c: 1}]\n")]);
    repos.run(
        "a change to data",
        "import a from \"./a.json\";\na.b = 1;",
        "",
        &[("a.json", "{\"b\": 2}")],
    );
    repos.run(
        "broken data two imports deep",
        "import \"./a.ts\";",
        "",
        &[("a.ts", "import \"./b.toml\";\n"), ("b.toml", "a = 1\nb = !\n")],
    );
    repos.0.push(Repo {
        name: "data that is no UTF-8".into(),
        files: vec![
            ("rig.ts".into(), b"import \"./a.json\";\n".to_vec()),
            ("a.json".into(), b"{\n\"a\": \"\xff\"}".to_vec()),
        ],
        links: Vec::new(),
    });
}

fn errors(repos: &mut Repos) {
    let any = "const a: any = {};\n";
    for body in [
        "throw new Error(\"boom\");",
        "throw \"text\";",
        "throw { a: 1 };",
        "throw null;",
        "function f() {\n  throw new TypeError(\"boom\");\n}\nf();",
        "a\n  .b\n  .c\n  .d();",
        "a.x(1,\n 2);",
        "const q = [\n  1,\n  a.x.y,\n];",
        "const q = {\n  b: 1,\n  c: nope,\n};",
        "throw new Error(\n  \"x\",\n);",
        "const e =\n  new Error(\"x\");\nthrow e;",
        "const s = `a\nb ${a.x.y}\nc`;",
        "const s = 1 +\n  a.x +\n  a.b.c;",
        "class A { constructor() {\n  this.b();\n }\n b() { throw new Error(\"m\"); } }\nnew\n A();",
        "[1].forEach((x) => {\n  a.b.c;\n});",
        "null!.x;",
        "a();",
        "new a();",
        "(() => {\n  a.b.c = 1;\n})();",
        "const f = (x: number) =>\n  x === 1 ? a.b.c : 2;\nf(1);",
        "if (a.b.c) {\n  1;\n}",
        "for (const x of a) {}",
        "const { x: { y } } = a;",
        "function g({ z }: any) { return z; }\ng(\n  undefined,\n);",
        "BigInt(1.5);",
        "JSON.parse(\"{\");",
        "[].reduce((x) => x);",
        "\"x\".repeat(-1);",
        "Object.freeze([1]).push(2);",
        "const c = 1;\nc = 2;",
        "const c = 1;\nlet d = 0;\n\nc = 2;\nd = 1;\nconst later = 5;",
        "const c = 1;\nc =\n  2;\nconst later = 5;",
        "const c = 1;\nc += 1;\nconst later = 5;",
        "const c = 1;\nc++;\nconst later = 5;",
        "const c = 1;\n1;\n[c] = [2];\nconst later = 5;",
        "const c = 1;\n1;\nfor (c of [1]) {}\nconst later = 5;",
        "const f = () => {\n  c = 2;\n};\nconst c = 1;\nf();",
        "let x;\n\n({ x } = a.q);\n1;",
        "let x;\n1;\n({\n  x\n} =\n  a.q);\n1;",
        "let x;\n1;\n[x] = a.q;\n1;",
        "let x;\n1;\nfor ({ x } of [undefined]) {}\n1;",
        "1;\nfor (const { x } of [undefined]) {}\n1;",
        "class A {}\n\n(A as any)();\n1;",
        "class A { constructor() {} }\n\n(A as any)();\n1;",
        "class A {\n  x = 1;\n  constructor() {\n    1;\n  }\n}\n\n(A as any)(\n  1);\n1;",
        "class B {}\nclass A extends B {}\n\n(A as any)();\n1;",
        "const A = class {};\n\n(A as any)();\n1;",
        "const A = class extends Array {};\nfunction f() {\n  (A as any)();\n}\nf();",
        "class B {\n  constructor() {\n    throw new Error(\"B\");\n  }\n}\nclass A extends B {}\nnew A();",
        "1;\nclass A extends (undefined as any) {}\n1;",
        "1;\nclass A extends a.b.c {}\n1;",
        "class A {\n  x = a.b.c;\n}\n\nnew A();",
        "class A extends Array {\n  x = a.b.c;\n}\n\nnew A();",
        "1;\nclass A {\n  static x = a.b.c;\n}",
        "x;\nlet x = 1;",
        "enum E { A = 1 }\nnamespace N { export const y = a.b.c; }",
        "await Promise.reject(new Error(\"late\"));",
        "await (async () => {\n  await 0;\n  a.b.c;\n})();",
        "const t = a.b?.c\n  .d;\na.b.c;",
        "function* h() {\n  yield a.b.c;\n}\n[...h()];",
        "try {\n  a.b.c;\n} finally {\n  1;\n}",
        "try {\n  a.b.c;\n} catch (error) {\n  throw new Error(\"again\");\n}",
        "a[Symbol.iterator] = 1;\nconst [k] = a;",
        "\"\u{e4}\u{1f600}\"; a.b.c;",
        "new Promise(() => {});\nawait new Promise(() => {});",
        "a.b.c; \"\u{e4}\";",
        "delete Object.freeze({ z: 1 }).z;",
        "a in 1;",
        "a instanceof 1;",
        "super_();",
        "switch (1) {\n  case a.b.c:\n}",
        "do {\n  a.b.c;\n} while (false);",
        "const o = { get p() {\n  return a.b.c;\n} };\no.p;",
        "`${{ toString() {\n  throw new Error(\"text\");\n} }}`;",
    ] {
        repos.run(format!("throws {body:?}"), &format!("{any}{body}"), "", &[]);
        if !body.contains("await") && !body.contains("enum") {
            repos.run(format!("throws in a profile {body:?}"), any, body, &[]);
        }
    }
    repos.run("an error of a module of the repo", "import { f } from \"./folder/a.ts\";", "  m.when(env.A.is(1), () => {\n    f();\n  });", &[("folder/a.ts", "type T = {\n  a: 1;\n};\n\nexport const f = (): T => {\n  throw new RangeError(\"deep\");\n};\n")]);
    for text in [
        "const broken: = 1;",
        "let a = ;",
        "const a = 1;\nconst a = 2;",
        "function (",
        "a b",
        "\"text",
        "`text",
        "/* open",
        "return 1;",
        "let x = 08n;",
        "{",
        "}",
        "class { }",
        "const { a, = b;",
        "import { from \"./a.ts\";",
        "x = 1 +",
        "let y = @;",
        "/[/;",
        "break;",
        "const z;",
        "export { nope };",
        "type T = 1;\nexport { T };",
        "import type { Machine as M } from \"aqt-rig\";\nexport { M };",
        "await = 1;",
        "import plain = require(\"./plain.ts\");\nplain;",
        "require(\"fs\");",
    ] {
        repos.run(format!("does not parse {text:?}"), &format!("\n{text}"), "", &[]);
    }
    repos.run("a type imported as a value", "\nimport {\n  Step } from \"aqt-rig\";", "", &[]);
    repos.run(
        "a missing default export",
        "\nimport a from \"./a.ts\";",
        "",
        &[("a.ts", "export const a = 1;\n")],
    );
    repos.run(
        "a missing export behind another",
        "import \"./a.ts\";",
        "",
        &[("a.ts", "\n\nexport { nope } from \"./b.ts\";\n"), ("b.ts", "export const b = 1;\n")],
    );
    repos.run(
        "a missing export of data",
        "import { a } from \"./a.json\";",
        "",
        &[("a.json", "{\"a\":1}")],
    );
    repos.run(
        "a recursion without end",
        "function deeper(): number { return deeper() + 1; }\ndeeper();",
        "",
        &[],
    );
    repos.run(
        "two thousand calls",
        "const deep = (n: number): number => (n === 0 ? 0 : deep(n - 1) + 1);",
        "  m.text(\"~/a\", String(deep(2000)));",
        &[],
    );
}

fn language(repos: &mut Repos) {
    repos.run("enums", "enum A { One, Two = 5, Three, Text = \"t\", Sum = Two | 8 }\nconst enum B { X = 1 << 3 }\nenum A { More = 9 }\ndeclare enum C { No }", "  m.json(\"~/a\", [A.One, A[5], A.Three, A.Text, A.Sum, B.X, A.More, Object.keys(A)]);", &[]);
    repos.run(
        "enums whose texts come from another enum or stand behind a cast",
        "enum Shell { Fish = \"fish\", Zsh = \"zsh\" }\nnamespace N { export enum Color { Red = \"red\" } }\nenum Default {\n  Work = Shell\n    .Fish,\n  Key = Shell[\n    \"Zsh\"\n  ],\n  Home = \"zsh\" as string,\n  Sure = (\"c\")!,\n  Old = <any>\"d\",\n  Both = (\"a\" as string) + \"b\",\n  Main = N\n    .Color\n    .Red,\n}",
        "  for (const k of Object.keys(Default)) m.text(`~/${k}`, \"1\");",
        &[],
    );
    repos.run(
        "an enum whose value throws",
        "const none: any = {};\nenum E {\n  A = none\n    .x\n    .y,\n}",
        "",
        &[],
    );
    repos.run(
        "an enum of another file",
        "import { E, type T } from \"./e.ts\";\nconst t: T = 1;",
        "  m.json(\"~/a\", { e: E.A, all: E });",
        &[("e.ts", "export enum E { A = \"a\", B = 2 }\nexport type T = number;\n")],
    );
    repos.run("namespaces", "namespace N { export const a = 1; export namespace M { export const b = a + 1; } export function f() { return M.b; } }\nnamespace N { export const c = 3; }\ndeclare namespace D { const x: number; }", "  m.json(\"~/a\", [N.a, N.M.b, N.f(), N.c]);", &[]);
    for (name, namespaces, value) in [
        ("exports a let", "namespace N {\n  export let a = 1;\n  a = 5;\n}", "N.a"),
        (
            "exports a var",
            "namespace N { export var a = 1; export const b = () => ++a; }",
            "[N.b(), N.a]",
        ),
        (
            "reads its earlier part",
            "namespace N { export const a = 1; }\nnamespace N {\n  export const b = a + 1; }",
            "N.b",
        ),
        (
            "reads its earlier part inside another",
            "const a = 9;\nnamespace N.M { export const a = 1; }\nnamespace N { export namespace M {\n    export const b = () => ({ a }); } }",
            "N.M.b()",
        ),
        (
            "reads a function of its earlier part",
            "namespace N { export function f() { return 1; } }\nnamespace N { export const b = f(); }",
            "N.b",
        ),
    ] {
        repos.run(
            format!("a namespace that {name}"),
            namespaces,
            &format!("  m.json(\"~/a\", [{value}]);"),
            &[],
        );
    }
    repos.run("namespaces that share names", "const a = 1;\nnamespace N { export const a = 2; export type T = 1; }\nnamespace N { const a = 3; type T = 2; export const b = [a, N.a]; export const c = (a: number): T | number => a; }\nnamespace N { namespace P { export const x = 1; } export const d = P.x; export const { e, f: [g] } = { e: 5, f: [6] }; }\nnamespace O { namespace P { export const y = 1; } export const h = P.y; }\nfunction F() { return F.i; }\nnamespace F { export const i = 7; }\nclass C { static j = C.k; }\nnamespace C { export const k = 8; }\nenum E { A = 1 }\nnamespace E { export const l = E.A; }\nexport namespace Q { export namespace R { export const n = 1; } export const s = R.n; }", "  m.json(\"~/a\", [a, N.a, N.b, N.c(4), N.d, N.e, N.g, O.h, F(), C.k, E.l, Q.s] as any);", &[]);
    repos.run(
        "an enum in two parts",
        "const One = 7;\nenum E { One = 1, Two }\nenum E { Three = One + 2, Four = E.Two * 2 }",
        "  m.json(\"~/a\", [E.Three, E.Four]);",
        &[],
    );
    repos.run("a namespace that exports a type with the name of a value", "const a = 9;\nnamespace N { export type a = number; export interface b { c: a } }\nconst b = 8;\nnamespace N { export const c = [a, b]; }", "  m.json(\"~/a\", N.c);", &[]);
    repos.run("the name of aqt-rig's own function", "const $aqt_rig_holder = [1];\nfunction $aqt_rig_holder_(of: any) { return String(of.at(0)); }\nfunction f($aqt_rig_holder: number) { return String($aqt_rig_holder); }\nconst g = ($aqt_rig_holder__: number) => String(1);", "  m.json(\"~/a\", [$aqt_rig_holder, $aqt_rig_holder_([3]), f(2), g(4)]);", &[]);
    repos.run("an enum and a namespace that shadow a name", "const One = 7, Two = 8;\nenum E { One = 1 }\nnamespace E { export const two = One + 1; }\nnamespace F { export const Two = 1; }\nenum F { Three = Two + 1 }", "  m.json(\"~/a\", [E.two, F.Three]);", &[]);
    repos.run(
        "an enum and a namespace",
        "enum E { One = 1 }\nnamespace E { export const two = One + 1; }",
        "  m.json(\"~/a\", [E.two]);",
        &[],
    );
    repos.run("classes", "abstract class A<T> { constructor(readonly a: T, protected b = 2) {} abstract f(): void; declare z: number; y?: string; static s = 1; #p = 3; get p() { return this.#p; } }\nclass B extends A<number> { override f(): void {} }\nconst b = new B(1);", "  m.json(\"~/a\", [Object.keys(b), b.a, b.p, A.s]);", &[]);
    repos.run("types everywhere", "const a = <T,>(x: T): x is T & {} => !!(x as unknown);\nlet b!: number;\nconst c = { d: 1 } satisfies object;\nfunction e(this: void, f?: number): asserts f;\nfunction e(f?: number) { return f; }\ntype G<T> = { [K in keyof T]?: T[K] };\ninterface H { (): void }\nb = c!.d!;", "  m.json(\"~/a\", [a(1), b, e(2) as any]);", &[]);
    repos.run("generators and async", "async function* g() { yield 1; yield* [2, 3]; }\nconst all: number[] = [];\nfor await (const x of g()) all.push(x);\nlabel: for (;;) { for (;;) break label; }", "  m.json(\"~/a\", all);", &[]);
    repos.run(
        "new and its parentheses",
        "const k: any = function (this: any, ...a: any[]) { this.a = a; this.t = new.target === undefined; };\nconst G: any = function (this: any) { this.k = k; this.l = [k]; };\nconst g = () => ({ k });",
        "  const n = (x: any) => JSON.stringify(x) ?? \"\";\n  m.json(\"~/a\", [n(new (new G(0).k)(1)), n(new (new G().l[0])(1)), n(new (g().k)(g(), 2)), n(new new G(0).k()), n(new (class { a = g(); })())]);",
        &[],
    );
    repos.run("newer syntax", "const o: any = { a: null };\no.a ??= 1; o.b ||= 2; o.a &&= 3;\nconst r = /(?<y>\\d{4})/u.exec(\"in 2026\")?.groups?.y;\nconst n = 1_000n ** 2n;", "  m.json(\"~/a\", [o, r!, String(n), [3, 1, 2].toSorted(), [1, 2, 3].at(-1)!, Object.groupBy([1, 2], (x) => x % 2 ? \"odd\" : \"even\")] as any);", &[]);
    repos.run("templates keep their text", "const raw = String.raw`a\\n\u{e4}${1}\\u0041`;", "  m.json(\"~/a\", [raw, `line\n\\t\u{1f600}`, 'q\\'\"', \"\\u{1f600}\\0\"]);\n  m.step(\"s\", { check: shell`grep '\\.json$' \"\\${VALUE}\" \\`true\\` ${1}`, run: shell`a\\tb` });", &[]);
    repos.run(
        "a byte order mark and CRLF",
        "const a = 1;\r\nconst t = `x\r\ny`;\r",
        "  m.text(\"~/a\", t);\r\n  m.text(\"~/b\", \"b\");",
        &[],
    );
    repos.run(
        "lines that end with a line separator",
        "const a = \"\u{2028}\";\u{2028}const b: any = 1;\u{2029}\rconst c = 1;",
        "  m.text(\"~/a\", a);",
        &[],
    );
    repos.run(
        "comments",
        "/** doc */\n// @ts-ignore\n/* a\nb */ const a = 1; // end\n#!no",
        "",
        &[],
    );
    repos.add("a hashbang", &[("rig.ts", "#!/usr/bin/env node\nimport { rig } from \"aqt-rig\";\nexport default rig({ profiles: {} });\n")]);
    repos.run(
        "the order of keys",
        "",
        "  m.json(\"~/a\", { b: 1, a: 2, 10: 3, 2: 4, \"-1\": 5, [\"c\" + 1]: 6 });",
        &[],
    );
    repos.run("numbers", "", "  m.json(\"~/a\", [0.1 + 0.2, 1e21, 1e-7, 123456789012345680000, -0, 5e-324, 1.7976931348623157e308, 0xff]);", &[]);
}

fn determinism(repos: &mut Repos) {
    for body in [
        "new Date();",
        "Date();",
        "Date.now();",
        "Math.random();",
        "new (new Date(0).constructor)();",
        "Reflect.construct(Date, []);",
        "(Date.prototype.constructor as DateConstructor).now();",
        "class D extends Date {}\nnew D();",
    ] {
        repos.run(format!("refuses {body:?}"), &format!("\n{body}"), "", &[]);
    }
    repos.show("the globals", &["[...Object.getOwnPropertyNames(globalThis), ...Object.getOwnPropertySymbols(globalThis).map(String)].sort().join()", "typeof process + typeof require + typeof fetch + typeof setTimeout + typeof Intl + typeof performance + typeof WeakRef + typeof std + typeof os"]);
    repos.show(
        "eval and Function",
        &[
            "eval(\"1 + 1\")",
            "new Function(\"a\", \"return a * 2\")(4)",
            "(0, eval)(\"typeof console.log\")",
            "(function* () {}).constructor(\"yield 1\")().next().value",
        ],
    );
    let dates = [
        "0",
        "1e12",
        "-1e12",
        "-62198755200000",
        "253402300800000",
        "8.64e15",
        "NaN",
        "2026, 0, 2, 3, 4, 5, 6",
        "99, 0",
        "2026, 12",
        "\"2026-01-02T03:04:05\"",
        "\"2026-01-02T03:04:05Z\"",
        "\"2026-01-02\"",
        "new Date(5)",
        "{ valueOf: () => 7 } as any",
        "{ [Symbol.toPrimitive]: () => \"2026\" } as any",
        "null as any",
        "undefined as any",
        "true as any",
    ];
    let methods = [
        "toString()",
        "toDateString()",
        "toTimeString()",
        "toLocaleString()",
        "toLocaleDateString(\"de-DE\")",
        "toLocaleTimeString()",
        "toUTCString()",
        "toISOString()",
        "toJSON()",
        "getTimezoneOffset()",
        "getHours()",
        "getDay()",
        "getFullYear()",
        "getMonth()",
        "getDate()",
        "getMinutes()",
        "getSeconds()",
        "getMilliseconds()",
        "valueOf()",
        "getYear()",
    ];
    for date in dates {
        let values: Vec<_> =
            methods.iter().map(|method| format!("(new Date({date}) as any).{method}")).collect();
        repos.show(
            &format!("new Date({date})"),
            &values.iter().map(String::as_str).collect::<Vec<_>>(),
        );
    }
    repos.show(
        "setters",
        &[
            "new Date(0).setHours(25, 61)",
            "new Date(0).setFullYear(2000, 1, 30)",
            "new Date(0).setMonth(13)",
            "new Date(0).setDate(0)",
            "new Date(0).setMinutes(1, 2, 3)",
            "new Date(0).setSeconds(1)",
            "new Date(0).setMilliseconds(5)",
            "(new Date(0) as any).setYear(99)",
            "(() => { let year = 2052; return (new Date(0) as any).setYear({ valueOf: () => year -= 26 }); })()",
            "new Date(NaN).setHours(1)",
            "Date.UTC(2026)",
            "Date.UTC(2026, 1, 2)",
            "`${new Date(0)}`",
            "(new Date(0) as any) + 1",
            "(new Date(5) as any) - 1",
            "Date.prototype.getHours.call({} as any)",
            "new (class D extends Date { x = 1 })(5).getTime()",
        ],
    );
    let texts = [
        "2026",
        "2026-1-2",
        "2026-01",
        "2026-13-01",
        "2026-02-31",
        "2026-01-02T24:00:00",
        "2026-01-02T24:00:01",
        "2026-01-02T03:04",
        "2026-01-02T03",
        "2026-01-02T03:04:05.1234",
        "2026-01-02T03:04:05,5",
        "2026-01-02T03:04:05+02:00",
        "2026-01-02T03:04:05-0330",
        "2026-01-02T03:04:05+2",
        "+002026-01-02",
        "-000001-01-01",
        "-000000-01-01",
        "2026-01-02 03:04:05",
        "2026-01-02t03:04:05z",
        "Jan 2 2026",
        "2 Jan 2026",
        "January 2, 2026 3:04 PM",
        "Fri, 02 Jan 2026 03:04:05 GMT",
        "Fri Jan 02 2026 03:04:05 GMT+0200 (CEST)",
        "1/2/2026",
        "1/2/26",
        "1/2/70",
        "13/2/2026",
        "2026/1/2",
        "Jan 2 26",
        "Jan 2026",
        "Jan 32",
        "12:30",
        "Jan 1 2026 12:30 am",
        "Jan 1 2026 12:30 EST",
        "Jan 1 2026 12:30 XYZ",
        "Jan 1 2026 25:00",
        "",
        " ",
        "x",
        "monday Jan 5 2026",
        "Jan 5 2026 (a (b) c) 10:00",
        "Jan 5 2026 (a",
        "5",
        "0",
        "50",
        "2026-01-02Z",
        "2026-01-02T03:04:05 Z",
        "Jan 5 2026 10:00 +0530",
        "Jan 5 2026 10:00 -5",
        "Jan 5 2026 10:00+123456",
        "1 2 3 4",
        "2001-02-03 04:05 pm",
        "Sept 5 2026",
        "2026-W01",
        "275760-09-13",
        "+275760-09-13T00:00:00.001Z",
        "J\u{e4}n 5 2026",
        "Jan 1 584556019",
        "Jan 1 999999999",
        "Jan 1 -999999999",
        "Jan 1 275761",
    ];
    let parses: Vec<_> = texts
        .iter()
        .map(|text| {
            format!(
                "Date.parse({}) + \" \" + new Date({}).getTime()",
                serde_json::Value::from(*text),
                serde_json::Value::from(*text)
            )
        })
        .collect();
    repos.show("Date.parse", &parses.iter().map(String::as_str).collect::<Vec<_>>());
    repos.show(
        "text without a locale",
        &[
            "(1234.5).toLocaleString()",
            "(1234.5).toLocaleString(\"de-DE\")",
            "123456789n.toLocaleString()",
            "[1234.5, \"a\", null].toLocaleString()",
            "\"stra\u{df}e\".toLocaleUpperCase()",
            "\"I\u{130}\".toLocaleLowerCase(\"tr\")",
            "\"a\".localeCompare(undefined as any)",
            "\"undefined\".localeCompare(undefined as any)",
            "String.prototype.localeCompare.call(null, \"a\")",
            "\"\u{e9}\".normalize(\"NFD\").length",
            "(1e21).toLocaleString()",
            "new Uint8Array([1, 2]).toLocaleString()",
        ],
    );
    let words = "[\"\",\"a\",\"B\",\"b\",\"A\",\"\u{e4}\",\"a\\u0308\",\"z\",\"Z\",\"-\",\"_\",\"1\",\"10\",\"2\",\" \",\"\u{e9}\",\"e\",\"\u{df}\",\"ss\",\"co-op\",\"coop\",\"co op\",\"CO-OP\",\".x\",\"x\",\"X.y\",\"xy\",\"\u{4e00}\",\"\u{3042}\",\"\u{430}\",\"\u{3b1}\",\"$\",\"~\",\"@\",\"#\",\"/\",\"\\\\\",\"'\",\"resume\",\"r\u{e9}sum\u{e9}\",\"Resume\",\"\u{1f600}\",\"\\n\",\"\\u0000\",\"o\",\"\u{f8}\",\"l\",\"\u{142}\",\"i\",\"\u{131}\",\"\u{ff41}\",\"\u{2160}\",\"claude-code\",\"claude.code\",\"claude_code\",\"claudecode\"]";
    repos.show("localeCompare", &[&format!("{words}.map((a, _, all) => all.map((b) => a.localeCompare(b)).join(\"\")).join(\"\\n\")"), &format!("JSON.stringify({words}.sort((a, b) => a.localeCompare(b)))")]);
    repos.run("console is frozen", "\n(console as any).log = () => {};", "", &[]);
    repos.run("console.time is not there", "\n(console as any).time(\"x\");", "", &[]);
}

/// Calls about as deep as QuickJS's stack trace shows, and deeper.
fn deep_calls(repos: &mut Repos) {
    for depth in [55, 60, 61, 62, 63, 64, 65, 200] {
        repos.run(
            format!("deep calls, {depth}"),
            "function f(n: number, m: Machine) {\n  if (n === 0) m.text(\"~/a\", \"x\"); else f(n - 1, m);\n}",
            &format!("  f({depth}, m);\n  m.text(\"~/b\", \"\");"),
            &[],
        );
    }
    repos.run(
        "deep calls through the engine and the helper",
        "function f(n: number, m: Machine) {\n  if (n === 0) return m.text(\"~/a\", \"x\");\n  [n].forEach(() =>\n    m.when(env.A.is(n), () => f(n - 1, m)));\n}",
        "  f(30, m);",
        &[],
    );
}

fn calls(repos: &mut Repos) {
    repos.run("where calls stand", "function f(m: Machine, path: string) {\n  m.text(path as never, \"x\");\n}", "  m\n    .text(\n      \"~/a\",\n      \"x\");\n  const t = m.text;\n  t(\"~/b\", \"x\"); t(\"~/c\", \"y\");\n  [1].forEach(() => m.text(\"~/d\", \"x\"));\n  f(\n    m,\n    \"~/e\",\n  );\n  m.when(\n    env.A.is(\"a\"),\n    () => {\n      m.text(\"~/f\", [\n        \"a\",\n        String(1),\n      ].join(\",\"));\n    },\n  );\n  const all = { a: () =>\n    m.link(\"~/g\", \"g\") };\n  all.a();\n  all\n    .a();\n  all[\"a\"]();\n  /* \u{e4}\u{1f600} */ m.text(\"~/h\", \"\u{e4}\"); m.text(\"~/i\", \"\");\n  for (const x of [\"j\", \"k\"]) m.text(`~/${x}`, x);\n  true && m.text(\"~/l\", \"\");\n  new (class { constructor() {\n    m.text(\"~/m\", \"\");\n  } })();\n  m.text?.(\"~/n\", \"\");\n  (m.text as any)(...[\"~/o\", \"\"]);\n  m.text.call(m, \"~/p\", \"\");\n  Reflect.apply(m.text, m, [\"~/q\", \"\"]);", &[]);
    repos.run(
        "calls from classes without a constructor",
        "class A { constructor(m: Machine, readonly path: string) { m.text(path as never, \"\"); } }\nclass B extends A {}\nclass C extends B { y = this.path; }\nconst D = class extends C {};\nlet machine: Machine;\nclass E { z = machine.text(\"~/e\", \"\"); }\nclass F extends E {\n  get f() { return machine.text(\"~/f\", \"\"); }\n  g() {\n    return this.f;\n  }\n}",
        "  new A(m, \"~/a\");\n  new B(m, \"~/b\");\n  new C(m, \"~/c\");\n  new D(m, \"~/d\");\n  machine = m;\n  new E();\n  new F().g();",
        &[],
    );
    deep_calls(repos);
    repos.run("m.when and m.match", "", "  m.when(env.A.is(\"x\"), () => {\n    m.link(\"~/a\", \"a\", { sync: true });\n    m.when(m.arch.is(\"arm64\"), () => m.clean(\"~\", \"~/b\"));\n    m.match(m.arch, { amd64: (m) => m.text(\"~/c\", \"c\"), arm64: () => {\n      m.text(\"~/c\", \"d\");\n    } });\n  });\n  m.link(\"~/d\", \"d\");", &[]);
    repos.run("every kind of call", "", "  m.json(\"~/a\", { a: local({ b: 1 }), c: enforce([1]), d: sync(true), e: env.E, f: `${env.F} x`, g: fmt`a${env.G}b${1}`, h: env.H.or(\"h\"), i: undefined });\n  m.toml(\"~/b\", { a: 1 });\n  m.ini(\"~/c\", { s: { k: m.home } });\n  m.gitconfig(\"~/d\", { user: { name: m.user } });\n  m.skills(\"~/.s\", \"skills\", { exclude: [\"x\"] });\n  m.step(\"s\", { env: { A: env.A, B: 1 }, check: onPath(\"x\"), run: script(\"a.sh\"), undo: shell`rm x`, strictUndo: true });\n  m.step(\"t\", { check: unchanged(\"a\"), run: installer(\"https://example.com/x\") });\n  m.step(\"u\", { check: download({ url: \"https://example.com/x\", sha256: \"AB\", target: \"~/x\" }), run: shell`x` });\n  if (m.os === \"linux\") m.when(m.wsl.is(true), () => m.text(\"~/w\", \"\"));", &[]);
    repos.add("m.tool on every OS", &[("rig.ts", "import { profile, rig, type Machine } from \"aqt-rig\";\nfunction all(m: Machine) {\n  m.tool(\"lazygit\", { install: { mise: \"lazygit@0.44.1\", brew: \"it's\", winget: \"it's\" } });\n  m.tool(\"rg\", { command: \"ripgrep\", install: { winget: undefined, mise: \"rg\" } });\n}\nexport default rig({ profiles: { linux: profile(\"linux\", all), mac: profile(\"mac\", all), windows: profile(\"windows\", all) } });\n")]);
    for inside in [
        "  m.tool(\"a\", { install: { winget: \"A.A\" } });",
        "  m.tool(\"a\", { install: { apt: \"a\" } } as never);",
        "  m.tool(\"a\", { install: { brew: \"--force\" } });",
        "  m.tool(\"a\", { install: { brew: `${env.A}` } });",
        "  m.tool(\"a\", { install: { brew: \"a\" }, version: \"1\" } as never);",
        "  m.tool(\"a\", {} as never);",
        "  m.link(\"/etc/a\" as never, \"a\");",
        "  m.when(\"x\" as never, () => {});",
        "  m.when(env.A.is({} as never), () => {});",
        "  m.when(env.A.is(1), async () => {});",
        "  m.match(\"x\" as never, {});",
        "  m.match(m.arch, { amd64: 1 } as never);",
        "  m.match(m.arch, null as never);",
        "  m.json(\"~/a\", { a: () => 1 } as never);",
        "  m.json(\"~/a\", { a: NaN });",
        "  m.json(\"~/a\", [undefined] as never);",
        "  m.json(\"~/a\", { d: new Date(0) } as never);",
        "  m.json(\"~/a\", JSON.stringify(env.A));",
        "  m.json(\"~/a\", { [`${env.A}`]: 1 });",
        "  m.text(\"~/a\", `${env.A}`.slice(1));",
        "  (m.json as Function)(\"~/a\", 1, 2);",
        "  m.step(\"s\", { check: shell`x`, run: shell`echo ${m.user as never}` });",
        "  m.step(\"s\", { check: shell`x`, run: pwsh`x` as never });",
        "  m.when(env.A.is(1), () => m.skills(\"~/s\", \"s\"));",
        "  (env as any).A = 1;",
        "  m.ini(\"~/a\", { a: enforce(1) } as never);",
        "  m.json(\"~/a\", { ...local({ a: 1 }) } as never);",
        "  m.json(\"~/a\", { a: sync(\"x\" as never, [\"y\"]) });",
        "  void Promise.resolve().then(() => m.text(\"~/late\", \"late\"));",
        "  void import(\"./a.ts\").then(() =>\n    m.text(\"~/late\", \"late\"));",
        "  return (async () => {})() as never;",
        "  (m as any).x = 1;",
        "  m.json(\"~/a\", (() => { const a: any = {}; a.a = a; return a; })());",
    ] {
        repos.run(
            format!("refuses {inside:?}"),
            "",
            &format!("\n{inside}"),
            &[("a.ts", "export {};\n")],
        );
    }
    repos.add("rig() with a key it does not take", &[("rig.ts", "import { rig } from \"aqt-rig\";\n\nexport default rig({ profiles: {}, plugins: [] } as never);\n")]);
    repos.add("a profile that is none", &[("rig.ts", "import { rig } from \"aqt-rig\";\n\nexport default rig({ profiles: { a: {} } } as never);\n")]);
    repos.add("an async module", &[("rig.ts", "import { profile, rig } from \"aqt-rig\";\nexport default rig({ profiles: { lin: profile(\"linux\", () => {}, async (m) => { m.link(\"~/.a\", \"a\"); }) } });\n")]);
    repos.add("a call after its profile was read", &[("rig.ts", "import { profile, rig, type Machine } from \"aqt-rig\";\nlet saved: Machine | undefined;\nconst config = rig({ profiles: { lin: profile(\"linux\", (m) => { saved = m; }) } });\nexport default { [Object.getOwnPropertySymbols(config)[0]]: (sites: unknown) => { const result = (config as any)[Object.getOwnPropertySymbols(config)[0]](sites); saved!.link(\"~/.a\", \"base/a\"); return result; } };\n")]);
    repos.run("rig.ts changes the language", "Array.prototype.map = () => [];\nObject.prototype.toString = () => \"x\";\n(globalThis as any).Error = class {};\n(globalThis as any).String = () => \"no\";", "  m.text(\"~/a\", \"a\");", &[]);
}
