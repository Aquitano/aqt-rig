//! Code that would build a plan that is not what it says is refused, and code like it that is right is not.
#![allow(clippy::unwrap_used)]

use rig_script::{BuildError, Built, Limits, Reason, evaluate};

/// Evaluates a `rig.ts` with `top` from its third line, and `inside` in its profile from the line after
/// `top` and one more.
fn build(top: &str, inside: &str) -> Result<Built, BuildError> {
    let folder = tempfile::tempdir().unwrap();
    let rig = format!(
        "import * as all from \"aqt-rig\";\nimport {{ env, env as values, profile, rig, type Linux, type Machine, type Module }} from \"aqt-rig\";\n{top}\nexport default rig({{ profiles: {{ lin: profile(\"linux\", (m) => {{\n{inside}\n}}) }} }});\n"
    );
    std::fs::write(folder.path().join("rig.ts"), rig).unwrap();
    evaluate(folder.path(), None, &Limits::default(), &mut |_| {})
}

#[test]
fn a_value_of_the_machine_decides_nothing_while_rig_ts_runs() {
    let when =
        |name: &str, value: &str| format!("write m.when({name}.is({value}), () => {{ ... }})");
    for (code, write) in [
        ("if (env.NAME) m.text(\"~/a\", \"set\");", when("env.NAME", "value")),
        ("if (!env.NAME) m.text(\"~/a\", \"set\");", when("env.NAME", "value")),
        ("if (!!(env.NAME as any)!) m.text(\"~/a\", \"set\");", when("env.NAME", "value")),
        ("while (env[\"NAME\"]) break;", when("env.NAME", "value")),
        ("do { break; } while (values.NAME);", when("env.NAME", "value")),
        ("for (; all.env.NAME; ) break;", when("env.NAME", "value")),
        ("m.text(\"~/a\", m.wsl ? \"a\" : \"b\");", when("m.wsl", "value")),
        ("m.wsl && m.text(\"~/a\", \"\");", when("m.wsl", "value")),
        (
            "if (m.os === \"linux\" && (1 > 2 || m.wsl)) m.text(\"~/a\", \"\");",
            when("m.wsl", "value"),
        ),
        ("m.text(\"~/a\", env.NAME || \"b\");", "write env.NAME.or(fallback)".into()),
        ("if (env.NAME.or(\"b\")) m.text(\"~/a\", \"set\");", when("env.NAME", "value")),
        ("if (env.NAME.is(\"b\")) m.text(\"~/a\", \"set\");", when("env.NAME", "\"b\"")),
        ("if (m.arch === \"arm64\") m.text(\"~/a\", \"\");", when("m.arch", "\"arm64\"")),
        ("if (\"me\" == m.user) m.text(\"~/a\", \"\");", when("m.user", "\"me\"")),
        ("const work = env.WORK !== true;", when("env.WORK", "true")),
        (
            "const { arch: cpu } = m;\n  if (cpu != \"arm64\") m.text(\"~/a\", \"\");",
            when("m.arch", "\"arm64\""),
        ),
        ("const { NAME } = env;\n  if (NAME) m.text(\"~/a\", \"\");", when("env.NAME", "value")),
        (
            "switch (m.arch) { case \"arm64\": m.text(\"~/a\", \"\"); }",
            "write m.match(m.arch, { ... })".into(),
        ),
        (
            "m.match(m.arch, { amd64: (on) => { if (on.home) on.text(\"~/a\", \"\"); }, arm64: () => {} });",
            when("on.home", "value"),
        ),
        ("if (m.os === \"linux\" ? m.wsl : false) m.text(\"~/a\", \"\");", when("m.wsl", "value")),
        ("if (env.NAME ?? \"b\") m.text(\"~/a\", \"\");", when("env.NAME", "value")),
        (
            "if (m.os === \"linux\" && m.wsl || 1 > 2) m.text(\"~/a\", \"\");",
            when("m.wsl", "value"),
        ),
        ("if (env\n    .NAME) m.text(\"~/a\", \"set\");", when("env.NAME", "value")),
    ] {
        let error = build("", &format!("\n  {code}")).unwrap_err();
        let line = 6 + u32::from(code.contains(";\n  "));
        assert_eq!(error.reason, Reason::Config);
        assert_eq!(
            error.problem.clone().map(|at| (at.file, at.line)),
            Some(("rig.ts".into(), line)),
            "{code}: {error}"
        );
        assert!(error.to_string().ends_with(&write), "{code}: {error}");
    }
    for module in [
        "function base(m: Machine) {\n  if (m.home) return;\n}",
        "const base: Module = (m) => {\n  if (m.home) return;\n};",
        "const base: all.Module<\"linux\"> = function (m) {\n  if (m.home) return;\n};",
        "const base = (m: Linux, on = true) => {\n  if (on && m.home) return;\n};",
        "const base = (m: Machine) => { const wsl = m.os === \"linux\" && m.wsl;\n  if (wsl) m.text(\"~/a\", \"\");\n};",
        "const base = ({ os, home }: all.Linux) => os === \"linux\" &&\n  !home;",
    ] {
        let error = build(module, "").unwrap_err();
        assert_eq!(error.problem.clone().map(|at| at.line), Some(4), "{module}: {error}");
        let name = if module.contains("wsl") { "m.wsl" } else { "m.home" };
        assert!(error.to_string().ends_with(&when(name, "value")), "{module}: {error}");
    }
}

#[test]
fn a_constant_is_known_in_a_function_before_it() {
    for constants in [
        "const flag = env.NAME;",
        "const first = env.NAME;\nconst flag = first;",
        "const { NAME: flag } = values;",
    ] {
        let top = format!(
            "function base(m: Machine) {{\n  if (flag) m.text(\"~/a\", \"\");\n}}\n{constants}"
        );
        let error = build(&top, "  base(m);").unwrap_err();
        assert_eq!(error.problem.clone().map(|at| at.line), Some(4), "{constants}: {error}");
    }
    let top = "function base(m: Machine) {\n  const inner = () => { if (last) m.text(\"~/a\", \"\"); };\n  const last = first;\n  inner();\n}\nconst first = env.NAME;";
    let error = build(top, "  base(m);").unwrap_err();
    assert_eq!(error.problem.clone().map(|at| at.line), Some(4), "{error}");
    let top =
        "function base(m: Machine) {\n  if (flag) m.text(\"~/a\", \"\");\n}\nconst flag = true;";
    assert!(build(top, "  base(m);").unwrap().plan.get().contains("~/a"));
}

/// Read as text, the name would be the one of the other file.
#[cfg(target_os = "linux")]
#[test]
fn a_file_whose_name_is_no_text_is_not_taken_for_another() {
    use std::os::unix::ffi::OsStrExt;

    let folder = tempfile::tempdir().unwrap();
    let file = |name: &[u8]| folder.path().join(std::ffi::OsStr::from_bytes(name));
    std::fs::write(file(b"\xff.ts"), "export const a = \"right\";\n").unwrap();
    std::fs::write(file("\u{fffd}.ts".as_bytes()), "export const a = \"wrong\";\n").unwrap();
    std::fs::write(file(b"rig.ts"), "import { profile, rig } from \"aqt-rig\";\nimport { a } from \"./%FF.ts\";\nexport default rig({ profiles: { lin: profile(\"linux\", (m) => { m.text(\"~/a\", a); }) } });\n").unwrap();
    let error = evaluate(folder.path(), None, &Limits::default(), &mut |_| {}).unwrap_err();
    assert_eq!(error.problem.clone().map(|at| at.line), Some(2), "{error}");
    assert!(error.to_string().contains("valid text, not ./%FF.ts"), "{error}");
}

#[test]
fn other_conditions_are_left_alone() {
    let top = "\
interface Options { home?: string; NAME?: string; key?: unknown; nested?: { arch: string } }
function base(m: Machine, { key, ...options }: Options = {}, env: Options = {}) {
  if (options.home || options.nested?.arch === \"arm64\") m.text(\"~/a\", options.home ?? \"\");
  if (env.NAME && env.NAME !== \"x\" && !env.home) m.text(\"~/b\", env.NAME);
  if (key) m.json(\"~/c\", { key: key as string });
  let value: unknown = values.OTHER;
  value = false;
  if (value) m.text(\"~/no\", \"\");
}
const machines = [{ home: \"\", arch: \"arm64\", user: \"me\" }].filter((m) => m.home || m.arch === \"arm64\");";
    let inside = "\
  base(m, { home: \"h\", key: env.KEY }, { NAME: \"n\" });
  if (m.os === \"linux\") m.when(m.wsl.is(true), () => m.text(\"~/d\", \"\"));
  for (const m of machines) if (m.user === \"me\" && m.home === \"\") continue;
  if (\"wsl\" in m && typeof env.NAME === \"object\" && machines.length === 1) m.text(\"~/e\", env.NAME);";
    let plan = build(top, inside).unwrap().plan;
    let plan: serde_json::Value = serde_json::from_str(plan.get()).unwrap();
    let calls = plan["profiles"]["lin"]["calls"].as_array().unwrap();
    let targets: Vec<_> = calls.iter().map(|call| call["target"].as_str().unwrap()).collect();
    assert_eq!(targets, ["~/a", "~/b", "~/c", "~/d", "~/e"]);
}

#[test]
fn a_value_that_may_not_be_there_can_be_asked_for() {
    let modules = [
        "const wsl = (m as Linux).wsl;\n  if (wsl !== undefined) m.when(wsl.is(true), () => m.text(\"~/a\", \"\"));",
        "const wsl = (m as Linux).wsl;\n  if (null != wsl && wsl !== void 0) m.when(wsl.is(true), () => m.text(\"~/a\", \"\"));",
        "const wsl = (m as Linux).wsl;\n  if (wsl) m.when(wsl.is(true), () => m.text(\"~/a\", \"\"));",
        "if ((m as Linux).wsl) m.when((m as Linux).wsl.is(true), () => m.text(\"~/a\", \"\"));",
        "const wsl = m.os === \"linux\" && m.wsl;\n  if (!wsl) return;\n  m.when(wsl.is(true), () => m.text(\"~/a\", \"\"));",
        "const name = m.os === \"linux\" ? env.NAME : undefined;\n  if (name) m.text(\"~/a\", name);",
        "m.text(\"~/a\", m.os === \"linux\" && env.NAME || \"b\");",
        "const name = [\"x\"].at(0) || env.NAME;\n  if (name === \"x\") m.text(\"~/a\", name);",
        "const wsl = m.os === \"linux\" && m.wsl;\n  if (wsl !== false) m.text(\"~/a\", \"\");",
    ];
    for module in modules {
        let built = build(&format!("function base(m: Machine) {{\n  {module}\n}}"), "  base(m);");
        assert!(built.is_ok_and(|built| built.plan.get().contains("~/a")), "{module}");
    }
}

#[test]
fn a_file_whose_text_would_change_is_refused() {
    let folder = tempfile::tempdir().unwrap();
    let rig = |file: &str| {
        let rig = format!(
            "import {{ profile, rig }} from \"aqt-rig\";\nimport a from \"./{file}\";\nexport default rig({{ profiles: {{ lin: profile(\"linux\", (m) => {{ m.json(\"~/a\", {{ a }}); }}) }} }});\n"
        );
        std::fs::write(folder.path().join("rig.ts"), rig).unwrap();
        evaluate(folder.path(), None, &Limits::default(), &mut |_| {}).unwrap_err().to_string()
    };
    std::fs::write(folder.path().join("latin1.ts"), b"export default \"caf\xe9\";\n").unwrap();
    std::fs::write(folder.path().join("large.yaml"), "limit: 1e999\n").unwrap();
    assert!(rig("latin1.ts").contains("UTF-8"), "{}", rig("latin1.ts"));
    assert!(rig("large.yaml").contains("safe range"), "{}", rig("large.yaml"));
}
