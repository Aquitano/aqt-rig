//! What a `rig.ts` that runs away, or that looks for the clock, cannot do.
#![allow(clippy::unwrap_used)]

use std::path::Path;
use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};

use rig_script::{BuildError, Built, Limits, Reason, evaluate};

const HEAD: &str = "import { profile, rig } from \"aqt-rig\";\n";

fn repo(top: &str, text: &str) -> tempfile::TempDir {
    let folder = tempfile::tempdir().unwrap();
    let rig = format!(
        "{HEAD}{top}\nexport default rig({{ profiles: {{ lin: profile(\"linux\", (m) => m.text(\"~/x\", String({text}))) }} }});\n"
    );
    std::fs::write(folder.path().join("rig.ts"), rig).unwrap();
    folder
}

fn run(top: &str, text: &str, limits: &Limits) -> (Result<Built, BuildError>, String) {
    let folder = repo(top, text);
    let mut printed = String::new();
    let built = evaluate(folder.path(), None, limits, &mut |line| {
        printed.push_str(line);
        printed.push('\n');
    });
    (built, printed)
}

fn text(top: &str, text: &str) -> String {
    let built = run(top, text, &Limits::default()).0.unwrap();
    let plan: serde_json::Value = serde_json::from_str(built.plan.get()).unwrap();
    plan["profiles"]["lin"]["calls"][0]["doc"].as_str().unwrap().to_owned()
}

#[test]
fn memory_has_a_limit() {
    for top in [
        "const kept = []; while (true) kept.push(new Uint8Array(4 << 20));",
        "new Float64Array(90 << 20).fill(1);",
        "const kept = []; while (true) kept.push({ a: 1 });",
        "let kept = null; while (true) kept = { kept };",
        "let kept = null; try { while (true) kept = { kept }; } finally { while (true) kept = { kept }; }",
    ] {
        let error = run(top, "1", &Limits { memory: 64 << 20, ..Limits::default() }).0.unwrap_err();
        assert_eq!(error.reason, Reason::Memory, "{top}: {error}");
        assert!(error.to_string().contains("rig.ts used more than 64 MiB of memory"), "{error}");
    }
}

#[test]
fn a_class_without_a_constructor_builds_wherever_it_stands() {
    for top in [
        "class A extends Array {}",
        "const one = 1; class A extends Array {}",
        "class B extends Array {} class A extends B {}",
    ] {
        assert_eq!(text(top, "new A(1, 2).length"), "2", "{top}");
    }
}

#[test]
fn a_thrown_null_is_no_lack_of_memory() {
    let error = run("throw null;", "1", &Limits::default()).0.unwrap_err();
    assert_eq!(error.reason, Reason::Config, "{error}");
}

#[test]
fn a_raised_stop_ends_it() {
    let limits = Limits::default();
    limits.stop.store(true, std::sync::atomic::Ordering::Relaxed);
    let error = run("while (true) {}", "1", &limits).0.unwrap_err();
    assert_eq!(error.reason, Reason::Time, "{error}");
}

#[test]
fn time_has_a_limit() {
    let limits = Limits { time: Duration::from_millis(300), ..Limits::default() };
    for top in [
        "while (true) {}",
        "try { while (true) {} } catch {} finally { while (true) {} }",
        "await (async () => { while (true) await 0; })();",
        "/(a*)*b/.test(\"a\".repeat(40));",
        // The engine looks at the time in none of its own loops.
        "Array.prototype.indexOf.call({ length: 2 ** 53 - 1 }, 1);",
    ] {
        let started = Instant::now();
        let error = run(top, "1", &limits).0.unwrap_err();
        assert_eq!(error.reason, Reason::Time, "{top}: {error}");
        assert_eq!(error.to_string(), "could not run rig.ts: stopped after 300ms");
        assert!(started.elapsed() < Duration::from_secs(10), "{top} took {:?}", started.elapsed());
    }
}

#[test]
fn calls_have_a_limit() {
    for top in [
        "function deeper() { return deeper() + 1; } deeper();",
        "const deeper = () => [1].map(deeper); deeper();",
        "const deeper = { toString: () => `${deeper}` }; `${deeper}`;",
    ] {
        let error = run(top, "1", &Limits::default()).0.unwrap_err();
        assert_eq!(error.reason, Reason::Calls, "{top}: {error}");
    }
}

#[test]
fn source_nested_without_end_is_an_error_with_its_line() {
    let nested = [
        ("const a = ", "(", "1", ")", ""),
        ("const a = ", "[", "", "]", ""),
        ("const a = ", "{ a: ", "1", " }", ""),
        ("const a = ", "f(", "", ")", ""),
        ("const a = ", "() => ", "1", "", ""),
        ("const a = ", "(() => { ", "", " })", ""),
        ("const a = ", "(function () { ", "", " })", ""),
        ("const a = ", "class { a = ", "1", " }", ""),
        ("const a = ", "`${", "1", "}`", ""),
        ("const a = ", "f`${", "1", "}`", ""),
        ("const a = ", "!", "1", "", ""),
        ("const a = ", "- ", "1", "", ""),
        ("const a = ", "typeof ", "1", "", ""),
        ("const a = ", "await ", "1", "", ""),
        ("const a = ", "new ", "A", "", ""),
        ("const a = ", "<T>", "1", "", ""),
        ("const a = ", "a ? ", "1", " : 1", ""),
        ("const a = ", "a ? 1 : ", "1", "", ""),
        ("let a: any; a = ", "a = ", "1", "", ""),
        ("const a = 1", "", "", " + 1", ""),
        ("const a = ", "2 ** ", "1", "", ""),
        ("const a = 1", "", "", " && a", ""),
        ("const a = 1", "", "", " as any", ""),
        ("const a = 1", "", "", "!", ""),
        ("const a = b", "", "", ".b", ""),
        ("const a = b", "", "", "[0]", ""),
        ("const a = b", "", "", "()", ""),
        ("const a = b", "", "", "?.b", ""),
        ("const a = b", "", "", "``", ""),
        ("const a = b", "", "", "\n.b", ""),
        ("const ", "[", "a", "]", " = []"),
        ("const ", "{ a: ", "b", " }", " = {}"),
        ("let a; (", "[", "a", "]", " = [])"),
        ("", "{", "", "}", ""),
        ("", "if (1) ", "1", "", ""),
        ("", "if (1) {} else ", "{}", "", ""),
        ("", "for (;0;) ", "1", "", ""),
        ("", "while (0) ", "1", "", ""),
        ("", "do ", "1", "; while (0)", ""),
        ("", "try { ", "", " } finally {}", ""),
        ("", "switch (1) { case 1: ", "", " }", ""),
        ("type A = ", "(", "1", ")", ""),
        ("type A = ", "[", "1", "]", ""),
        ("type A = 1", "", "", "[]", ""),
        ("type A = B", "", "", "[1]", ""),
        ("type A = ", "B<", "1", ">", ""),
        ("type A = ", "keyof ", "1", "", ""),
        ("type A = ", "{ a: ", "1", " }", ""),
        ("type A = ", "() => ", "1", "", ""),
        ("type A = ", "1 extends 1 ? 1 : ", "1", "", ""),
        ("type A = ", "`${", "1", "}`", ""),
        ("type A = B", "", "", ".b", ""),
        ("const a = ", "f<", "1", ">", ""),
        ("const a = ", "a < ", "1", "", ""),
        ("namespace A", "", "", ".b", " {}"),
        ("", "namespace A { ", "", " }", ""),
        ("const a = /", "(?:", "a", ")", "/"),
        ("const a = /", "[", "a", "]", "/v"),
    ];
    for (start, open, middle, close, end) in nested {
        for levels in [900, 20_000] {
            let code =
                format!("{start}{}{middle}{}{end}", open.repeat(levels), close.repeat(levels));
            let built = run(&format!("\n{code};"), "1", &Limits::default()).0;
            // The engine reads a regular expression by itself.
            if levels == 20_000 && !start.ends_with('/') {
                let error = built.unwrap_err();
                assert!(error.to_string().contains("nested more than 2000 levels"), "{error}");
                let place = error.problem.map(|problem| (problem.file, problem.line));
                assert_eq!(place, Some(("rig.ts".into(), 3)), "{start}{open}");
            }
        }
    }
}

#[test]
fn what_it_sends_back_has_a_limit() {
    let (built, printed) = run(
        "for (let i = 0; i < 2048; i++) console.log(\"x\".repeat(1023));\nthrow new Error(\"after the output\");",
        "1",
        &Limits::default(),
    );
    assert!(built.unwrap_err().to_string().contains("Error: after the output"));
    assert!(printed.ends_with("rig.ts printed 1048576 bytes more than the 1024 KiB shown\n"));
    assert!(printed.len() < (1 << 20) + 100);

    let error = run("", "\"x\".repeat((16 << 20) + 1)", &Limits::default()).0.unwrap_err();
    assert_eq!(
        (error.reason, error.to_string().as_str()),
        (Reason::Result, "rig.ts evaluated to more than 16 MiB, which no config needs")
    );

    let error =
        run("throw new Error(\"x\".repeat(3 << 20));", "1", &Limits::default()).0.unwrap_err();
    assert!(error.to_string().len() < (1 << 20) + 200);
}

#[test]
fn a_file_saved_while_it_runs_fails_the_run() {
    for (saved, reason) in
        [("changed\n", Some(Reason::Changed)), ("", Some(Reason::Changed)), ("same", None)]
    {
        let folder = repo("try { await import(\"./late.ts\"); } catch {}\nconsole.log(1);", "1");
        let file = folder.path().join("rig.ts");
        let source = std::fs::read_to_string(&file).unwrap();
        let built = evaluate(folder.path(), None, &Limits::default(), &mut |_| match saved {
            "" => std::fs::write(folder.path().join("late.ts"), "").unwrap(),
            "same" => std::fs::write(&file, source.replace('\n', "\r\n")).unwrap(),
            other => std::fs::write(&file, other).unwrap(),
        });
        assert_eq!(built.err().map(|error| error.reason), reason, "{saved:?}");
    }
}

#[test]
fn any_way_to_write_the_folder_of_the_repo_works() {
    let home = tempfile::tempdir().unwrap();
    let real = home.path().join("real");
    for folder in ["real/lib", "other"] {
        std::fs::create_dir_all(home.path().join(folder)).unwrap();
    }
    std::fs::write(real.join("lib/a.ts"), "export const a = \"a\";\n").unwrap();
    std::fs::write(real.join("rig.ts"), format!("import {{ a }} from \"./lib/a.ts\";\n{HEAD}export default rig({{ profiles: {{ lin: profile(\"linux\", (m) => m.text(\"~/x\", a)) }} }});\n")).unwrap();
    let spellings =
        vec!["real", "real/", "real/.", "other/../real", "other/../real/", "real/lib/.."];
    #[cfg(unix)]
    let spellings = {
        std::os::unix::fs::symlink("real", home.path().join("link")).unwrap();
        [spellings, vec!["link", "link/", "other/../link/", "link/lib/../"]].concat()
    };
    for spelling in spellings {
        let repo = home.path().join(spelling);
        let built = evaluate(&repo, Some(home.path()), &Limits::default(), &mut |_| {});
        let files = built
            .map(|built| built.files.into_keys().collect::<Vec<_>>())
            .map_err(|error| error.to_string());
        assert_eq!(files, Ok(vec!["lib/a.ts".into(), "rig.ts".into()]), "{spelling}");
    }
}

#[test]
fn nothing_leads_to_the_clock() {
    let attempts = [
        "Error.prepareStackTrace = (_, sites) => sites; const at = { valueOf() { seen = new Error().stack; return 0; } }; new Date(at); return seen?.map?.((site) => site.getFunction()()).join();",
        "const real = Reflect.construct; Reflect.construct = (target, ...rest) => { seen = target; return real(target, ...rest); }; new Date(0); return seen?.();",
        "Function.prototype.call = Function.prototype.apply = function () { seen = this; return 0; }; new Date(0); new Date(0).toString(); \"a\".localeCompare(\"b\"); return seen?.();",
        "return new (Object.getPrototypeOf(new Date(0)).constructor)();",
        "return Object.getOwnPropertyDescriptor(Date.prototype, \"constructor\").value();",
        "return Object.getPrototypeOf(Date)();",
        "return (function* () {}).constructor(\"yield Date()\")().next().value;",
        "return Object.getPrototypeOf(async () => {}).constructor(\"return Date.now()\")();",
        "try { null.x; } catch (error) { return error.constructor.constructor(\"return Date()\")(); }",
        "return new Function(\"return Date.now()\")();",
        "return (0, eval)(\"new Date()\");",
        "class Later extends Date { constructor() { super(); } } return new Later();",
        "return Reflect.construct(Object, [], Date).getTime();",
        "return new Date(undefined);",
        "return Date.prototype.getTime.call(Object.create(Date.prototype));",
        "return new Proxy(Date, {})();",
        "return [Error.captureStackTrace, Error.stackTraceLimit, Error.prepareStackTrace].join() || \"nothing\";",
        "return performance.now();",
        "return Math.random();",
        "const { random } = Math; return random();",
        "return import.meta.now ?? \"nothing\";",
    ];
    let now = SystemTime::now().duration_since(UNIX_EPOCH).unwrap().as_millis();
    let year = 1970 + now / 31_556_952_000;
    for attempt in attempts {
        let top = format!(
            "let seen: any;\nconst found = await (async () => {{ try {{ return String(await (async () => {{ {attempt} }})()); }} catch (error) {{ return `refused: ${{error}}`; }} }})();"
        );
        let found = text(&top, "found");
        println!("{found}");
        assert!(
            !found.contains(&year.to_string()) && !found.contains(&(now / 100_000_000).to_string()),
            "{attempt} gave {found}"
        );
        assert!(!found.contains("0."), "{attempt} gave {found}");
    }
}

const DATES: &str = "[new Date(0), new Date(2026, 6, 1), new Date(\"2026-07-01T00:00\"), new Date(\"Jul 1 2026\"), new Date(0).getHours(), new Date(0).getTimezoneOffset(), new Date(0).toLocaleString(), new Date(new Date(0).setHours(5)).toISOString()].join()";

#[test]
fn print_dates() {
    println!("dates: {}", text("", DATES));
}

#[test]
fn the_time_zone_of_the_machine_does_not_matter() {
    for zone in ["Asia/Tokyo", "America/New_York", "JST-9", "UTC"] {
        let output = std::process::Command::new(std::env::current_exe().unwrap())
            .args(["--exact", "print_dates", "--nocapture"])
            .env("TZ", zone)
            .output()
            .unwrap();
        let output = String::from_utf8(output.stdout).unwrap();
        let dates = output.split("dates: ").nth(1).unwrap().lines().next().unwrap();
        assert_eq!(
            dates,
            "Thu Jan 01 1970 00:00:00 GMT+0000 (UTC),Wed Jul 01 2026 00:00:00 GMT+0000 (UTC),Wed Jul 01 2026 00:00:00 GMT+0000 (UTC),Wed Jul 01 2026 00:00:00 GMT+0000 (UTC),0,0,01/01/1970, 00:00:00,1970-01-01T05:00:00.000Z",
            "{zone}"
        );
    }
}

#[test]
fn the_folder_and_the_home_folder_stay_out_of_messages() {
    let home = tempfile::tempdir().unwrap();
    let root = home.path().join("a repo");
    std::fs::create_dir(&root).unwrap();
    std::fs::write(
        root.join("rig.ts"),
        "console.log(import.meta.dirname, import.meta.url);\nimport \"../outside.ts\";\n",
    )
    .unwrap();
    let error = evaluate(&root, Some(home.path()), &Limits::default(), &mut |_| {}).unwrap_err();
    assert!(error.to_string().ends_with("not ~/outside.ts") || cfg!(windows), "{error}");
    assert!(!error.to_string().contains(home.path().to_str().unwrap()), "{error}");
    assert_eq!(
        error.problem.map(|problem| (problem.file, problem.line)),
        Some(("rig.ts".into(), 2))
    );
    let missing =
        evaluate(Path::new("no such folder"), None, &Limits::default(), &mut |_| {}).unwrap_err();
    assert_eq!(
        missing.to_string(),
        "could not run rig.ts:\ncannot find rig.ts at the root of the repo"
    );
}
