#![allow(clippy::unwrap_used)]

use std::path::Path;

use rig_worker::{Policy, PolicyError};
/// A folder that is absolute on every system, and need not exist.
fn home() -> String {
    std::env::temp_dir().join("rig-home").to_str().unwrap().into()
}

fn parse(file: &str, config: &str) -> Result<Policy, PolicyError> {
    Policy::parse(config.as_bytes(), Path::new(file), Path::new(&home()))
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
    for text in &configs {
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
