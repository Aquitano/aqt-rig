//! Which configs a worker takes and what they mean, compared with the Go worker.

#![allow(clippy::unwrap_used)]

use std::path::Path;

use rig_worker::{Policy, PolicyError};
use serde_json::{Map, Value, json};

/// A folder that is absolute on every system, and need not exist.
fn home() -> String {
    std::env::temp_dir().join("rig-home").to_str().unwrap().into()
}

/// Asks Go about every config: `None` where it refuses.
fn go(file: &str, configs: &[String]) -> Vec<Option<Value>> {
    let question = json!({ "file": file, "home": home(), "configs": configs });
    let answers = rig_oracle::ask(
        "./internal/worker",
        "TestOracleConfigs",
        &serde_json::to_vec(&question).unwrap(),
    );
    serde_json::from_slice(&answers).unwrap()
}

fn parse(file: &str, config: &str) -> Result<Policy, PolicyError> {
    Policy::parse(config.as_bytes(), Path::new(file), Path::new(&home()))
}

/// A policy in the words of Go's settings.
fn as_go(policy: &Policy) -> Value {
    let agents: Map<_, _> = policy
        .agents
        .iter()
        .map(|(id, a)| (id.clone(), json!({ "instructions": a.instructions, "skills": a.skills })))
        .collect();
    let project = |p: &rig_worker::Project| {
        let jobs: Map<_, _> = p
            .jobs
            .iter()
            .map(|(task, r)| {
                let command: Vec<_> = std::iter::once(&r.program).chain(&r.args).collect();
                (task.clone(), json!({ "command": command, "timeout": r.timeout_seconds }))
            })
            .collect();
        json!({ "repo": p.repo, "fetch": p.fetch, "jobs": jobs })
    };
    let projects: Map<_, _> =
        policy.projects.iter().map(|(id, p)| (id.clone(), project(p))).collect();
    json!({
        "url": policy.origin,
        "tokenFile": policy.token_file,
        "slots": policy.slots,
        "reserveGiB": policy.reserve_gib,
        "onBattery": policy.on_battery,
        "volume": policy.volume,
        "configRepo": policy.config_repo.as_deref().unwrap_or(Path::new("")),
        "turnstashId": policy.turnstash_id.as_deref().unwrap_or(""),
        "agents": agents,
        "projects": projects,
        "jobs": policy.job_folders,
    })
}

/// Go writes a map it never read as null, and 20 where Rust writes 20.0.
fn plain(mut go: Value) -> Value {
    for map in ["agents", "projects"] {
        if go[map].is_null() {
            go[map] = json!({});
        }
    }
    go["reserveGiB"] = json!(go["reserveGiB"].as_f64().unwrap());
    // Go adds no separator after a folder name that ends in a colon, which Windows does not allow.
    let jobs = go["jobs"].as_str().unwrap().replace(r"\D:.argus-jobs", r"\D:\.argus-jobs");
    go["jobs"] = json!(jobs);
    go
}

/// The JSON texts to try for each field. The first ones are fine.
fn candidates() -> Vec<(&'static str, Vec<String>)> {
    let texts = |values: &[&str]| values.iter().map(|v| json!(v).to_string()).collect::<Vec<_>>();
    let raw = |values: &[&str]| values.iter().map(|v| (*v).to_owned()).collect::<Vec<_>>();
    let job = |job: &str| format!(r#"{{"a":{{"repo":"r","jobs":{{"t":{job}}}}}}}"#);
    let long = "n".repeat(64);
    let many = |count: usize| {
        let jobs: Map<_, _> =
            (0..count).map(|i| (format!("t{i}"), json!({ "command": ["x"] }))).collect();
        json!({ "a": { "repo": "r", "jobs": jobs }, "b": { "repo": "r", "jobs": { "t": { "command": ["x"] } } } })
            .to_string()
    };
    let mut urls = texts(&[
        "https://hub.example.org",
        "https://Hub.Example:8443/",
        "HTTPS://hub",
        "http://localhost:80",
        "http://127.0.0.1:4321",
        "http://127.9.9.9",
        "http://[::1]:1",
        "http://[::ffff:127.0.0.1]",
        "https://hub:",
        "https://hub#",
        "https://hub/#",
        "https://b\u{fc}cher.example",
        "https://b%C3%BCcher.example",
        "https://a%25b",
        "https://[fe80::1%25en0]",
        "https://[fe80::1%25e%20n]:5",
        "https://a<b>\"c",
        "https://a]",
        "https://999.1.1.1",
        "https://a,b;c=d",
        "",
        "*",
        "hub.example",
        "//hub",
        "https:hub",
        "https:/hub",
        "https:///hub",
        "https://",
        "https://:443",
        "https://hub//",
        "https://hub/path",
        "https://hub/%2f",
        "https://hub?",
        "https://hub/?a=b",
        "https://hub#x",
        "https://hub##",
        "https://user@hub",
        "https://@hub",
        "https://user:word@hub",
        "https://hub:80x",
        "https://hub:80:90",
        "https://a b",
        "https://a\\b",
        "https://a\nb",
        " https://hub",
        "https://hub ",
        "https://a%41",
        "https://a%zz",
        "https://a%2",
        "https://[::1",
        "https://a[::1]",
        "https://[1.2.3.4]",
        "https://[::1]x",
        "https://[::1%25]",
        "https://[::1%en0]",
        "https://[::1%25a%2f]",
        "https://[]",
        "http://hub",
        "http://localhost.example",
        "http://LOCALHOST",
        "http://127.1",
        "http://0.0.0.0",
        "http://127.0.0.1]",
        "http://[::1%25lo]",
        "http://[::2]",
        "ftp://localhost",
        "1http://localhost",
        "ht_tp://localhost",
        "://hub",
    ]);
    urls.extend(raw(&["null", "5", "[]"]));
    let mut paths = texts(&[
        "token",
        "~/token",
        "~//token",
        "~/../x/./y//z",
        "./a/../../b",
        "../../../../../../../../../../../../../../../x",
        "/etc/token",
        "/a/../../b/",
        "~",
        "~x/y",
        "a/..",
        "D:",
        "D:x",
        "C:\\a\\D:",
        " ",
        "\u{fc}\u{0}",
        "",
    ]);
    paths.push(json!(home()).to_string());
    if cfg!(unix) {
        // On Windows this names a network share.
        paths.push(json!("//a//b").to_string());
    }
    paths.extend(raw(&["null", "true", "{}"]));
    let uuid = "0f8fad5b-d9cb-469f-a165-70867728950e";
    let bare = uuid.replace('-', "");
    let mut projects = raw(&[
        r#"{"a":{"repo":"~/r","fetch":true,"jobs":{"t":{"command":["go","test"]},"b.c-d_e":{"command":["x"],"timeout":86400}}},"B":{"repo":"r","jobs":{}}}"#,
        "{}",
        "null",
        "[]",
        r#"{"a":null}"#,
        r#"{"a":[]}"#,
        r#"{"a":{"repo":"r"}}"#,
        r#"{"a":{"repo":"r","jobs":null}}"#,
        r#"{"a":{"repo":"","jobs":{}}}"#,
        r#"{"a":{"jobs":{}}}"#,
        r#"{"a":{"repo":"r","fetch":null,"jobs":{}}}"#,
        r#"{"a":{"repo":"r","fetch":1,"jobs":{}}}"#,
        r#"{"a":{"repo":"r","jobs":{},"extra":1}}"#,
        r#"{"a":["r",true,{}]}"#,
    ]);
    projects.extend(
        [
            r#"{"command":["x"],"timeout":1}"#,
            r#"{"command":["x"],"timeout":null}"#,
            r#"{"command":["x"," "]}"#,
            r#"{"command":["x"],"timeout":0}"#,
            r#"{"command":["x"],"timeout":-1}"#,
            r#"{"command":["x"],"timeout":86401}"#,
            r#"{"command":["x"],"timeout":4294967297}"#,
            r#"{"command":["x"],"timeout":60.0}"#,
            r#"{"command":["x"],"timeout":6e1}"#,
            r#"{"command":["x"],"timeout":"60"}"#,
            r#"{"command":[]}"#,
            r#"{"command":null}"#,
            r#"{"command":[null]}"#,
            r#"{"command":[""]}"#,
            r#"{"command":["x",""]}"#,
            r#"{"command":["x",null]}"#,
            r#"{"command":["x",1]}"#,
            r#"{"command":"x"}"#,
            r#"{"command":["x"],"shell":true}"#,
            r#"[["x"],5]"#,
            "null",
            "{}",
        ]
        .map(job),
    );
    let names = [&long, "a.b", "_", "-a", "9", ".a", "", "a b", "a/b", "\u{fc}", "a\n"];
    let names = names.iter().map(|name| (*name).to_owned()).chain([format!("{long}n")]);
    let mut agents = raw(&[
        r#"{"Claude":{"instructions":"~/c.md","skills":"s"}}"#,
        "{}",
        "null",
        "3",
        r#"{"a":null}"#,
        r#"{"a":["i","s"]}"#,
        r#"{"a":{"instructions":"i"}}"#,
        r#"{"a":{"instructions":"i","skills":""}}"#,
        r#"{"a":{"instructions":"i","skills":"s","x":1}}"#,
    ]);
    for name in names {
        agents.push(json!({ &name: { "instructions": "i", "skills": "s" } }).to_string());
        projects.push(json!({ &name: { "repo": "r", "jobs": {} } }).to_string());
        projects.push(
            json!({ "a": { "repo": "r", "jobs": { &name: { "command": ["x"] } } } }).to_string(),
        );
    }
    projects.extend([many(255), many(256)]);
    vec![
        ("url", urls),
        ("tokenFile", paths.clone()),
        ("volume", paths.clone()),
        ("configRepo", paths),
        (
            "slots",
            raw(&[
                "1",
                "64",
                "null",
                "0",
                "65",
                "-1",
                "-0",
                "1.0",
                "1e0",
                "01",
                "256",
                "257",
                "\"1\"",
                "99999999999999999999",
            ]),
        ),
        (
            "reserveGiB",
            raw(&[
                "0",
                "20",
                "0.1",
                "1e3",
                "-0",
                "123.45678901234567",
                "null",
                "-1",
                "1e999",
                "1e-999",
                "5e-324",
                "\"1\"",
                "true",
            ]),
        ),
        ("onBattery", raw(&["true", "false", "null", "1", "\"true\""])),
        (
            "turnstashId",
            texts(&[
                uuid,
                &uuid.to_uppercase(),
                &bare,
                &format!("{{{uuid}}}"),
                &format!("URN:uuid:{uuid}"),
                "",
                &format!("{{{bare}}}"),
                &format!("urn:uuix:{uuid}"),
                &format!("({uuid})"),
                &uuid.replacen('-', "0", 1),
                &format!("g{}", &uuid[1..]),
                "\u{fc}\u{fc}\u{fc}\u{fc}\u{fc}\u{fc}\u{fc}\u{fc}\u{fc}\u{fc}\u{fc}\u{fc}\u{fc}\u{fc}\u{fc}\u{fc}",
            ]),
        ),
        ("agents", agents),
        ("projects", projects),
        ("extra", raw(&["1", "null"])),
    ]
}

fn config(fields: &[(&str, &str)]) -> String {
    let fields: Vec<_> = fields.iter().map(|(name, value)| format!("\"{name}\":{value}")).collect();
    format!("{{{}}}", fields.join(","))
}

#[test]
fn every_config_means_what_it_means_to_go() {
    const URL: (&str, &str) = ("url", r#""https://hub.example.org""#);
    const TOKEN: (&str, &str) = ("tokenFile", r#""token""#);
    let candidates = candidates();
    let mut configs: Vec<String> = [
        "",
        "null",
        "[]",
        "{}",
        "{",
        "\u{feff}{}",
        r#"{"url":"https://hub","tokenFile":"t"} "#,
        r#"{"url":"https://hub","tokenFile":"t"} x"#,
        r#"{"url":"https://hub","tokenFile":"t"}{}"#,
        r#"{"url":"https://hub","tokenFile":"t",}"#,
        r#"["https://hub","t"]"#,
        include_str!("../../../hub/worker.example.json"),
    ]
    .map(String::from)
    .into();
    configs.extend([config(&[URL]), config(&[TOKEN]), config(&[URL, TOKEN])]);
    for (field, values) in &candidates {
        for value in values {
            let mut fields = vec![(*field, value.as_str())];
            fields.extend([URL, TOKEN].iter().filter(|(name, _)| name != field));
            configs.push(config(&fields));
        }
    }
    // Every other one draws only from the first two values, which are all fine except for `extra`.
    let mut seed = 7_u64;
    let mut below = |limit: usize| {
        seed = seed.wrapping_mul(6_364_136_223_846_793_005).wrapping_add(1_442_695_040_888_963_407);
        usize::try_from(seed >> 33).unwrap() % limit
    };
    for round in 0..600 {
        let mut fields = Vec::new();
        for (field, values) in &candidates {
            let needed = matches!(*field, "url" | "tokenFile");
            if *field == "extra" && below(20) > 0 || !needed && below(3) == 0 {
                continue;
            }
            let odd = round % 2 == 1 && below(4) == 0;
            fields.push((*field, values[below(if odd { values.len() } else { 2 })].as_str()));
        }
        configs.push(config(&fields));
    }

    let file = Path::new(&home()).join("argus").join("worker.json");
    let file = file.to_str().unwrap();
    let mut taken = 0;
    for (text, go) in configs.iter().zip(go(file, &configs)) {
        match (parse(file, text), go) {
            (Ok(policy), Some(go)) => {
                assert_eq!(as_go(&policy), plain(go), "{text}");
                taken += 1;
            }
            (Err(_), None) => {}
            (Ok(_), None) => panic!("only Go refuses {text}"),
            (Err(error), Some(_)) => panic!("only Rust refuses {text}: {error}"),
        }
    }
    println!("{} configs, {taken} of them valid", configs.len());
    assert!(configs.len() > 800 && taken > 300 && configs.len() - taken > 200);
}

#[test]
fn a_config_that_can_be_read_in_two_ways_is_refused() {
    let base = r#""url":"https://hub","tokenFile":"t""#;
    let recipe = r#"{"command":["private-value"]}"#;
    let configs = [
        format!(r#"{{{base},"slots":1,"slots":2}}"#),
        format!(r#"{{{base},"projects":{{}},"projects":{{}}}}"#),
        format!(
            r#"{{{base},"projects":{{"a":{{"repo":"r","jobs":{{}}}},"a":{{"repo":"r","jobs":{{}}}}}}}}"#
        ),
        format!(
            r#"{{{base},"projects":{{"a":{{"repo":"r","jobs":{{"t":{recipe},"t":{recipe}}}}}}}}}"#
        ),
        format!(
            r#"{{{base},"projects":{{"a":{{"repo":"r","jobs":{{"t":{{"command":["private-value"],"command":["y"]}}}}}}}}}}"#
        ),
        format!(r#"{{{base},"Slots":2}}"#),
        format!(
            r#"{{{base},"projects":{{"demo":{{"repo":"r","jobs":{{"t":{{"command":["\ud800"]}}}}}}}}}}"#
        ),
    ];
    for (text, go) in configs.iter().zip(go("worker.json", &configs)) {
        assert!(go.is_some(), "this is no longer a difference from Go: {text}");
        let error = parse("worker.json", text).unwrap_err().to_string();
        assert!(!error.contains("private-value"), "{error}");
    }
    assert!(Policy::parse(b"{\"url\":\"\xff\"}", Path::new("w"), Path::new("/")).is_err());
}

#[test]
fn an_error_names_the_field_and_never_its_value() {
    for (config, want) in [
        (r#"{"tokn":"private-value"}"#, "unknown field `tokn`"),
        (r#"{"slots":"private-value"}"#, "a value has the wrong type"),
        (r#"{"url":"private-value"#, "not a single JSON object"),
        (r#"{"url":"https://private-value@hub"}"#, "without a path, credentials or query"),
    ] {
        let error = parse("worker.json", config).unwrap_err().to_string();
        assert!(error.contains(want) && !error.contains("private-value"), "{error}");
    }
}
