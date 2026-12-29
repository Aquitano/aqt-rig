//! What the agents module leaves in an OpenCode config that an earlier apply wrote.
#![allow(clippy::unwrap_used)]

#[allow(dead_code, reason = "other tests use the rest")]
mod common;

use std::fs;
use std::path::Path;

use common::Machine;
use serde_json::Value;

fn copy(from: &Path, to: &Path) {
    fs::create_dir_all(to).unwrap();
    for entry in fs::read_dir(from).unwrap() {
        let entry = entry.unwrap();
        let target = to.join(entry.file_name());
        if entry.file_type().unwrap().is_dir() {
            copy(&entry.path(), &target);
        } else {
            fs::copy(entry.path(), target).unwrap();
        }
    }
}

fn config(machine: &Machine) -> Value {
    let path = machine.home().join(".config/opencode/opencode.json");
    serde_json::from_str(&fs::read_to_string(path).unwrap()).unwrap()
}

/// OpenCode 1 rejects a leftover `providers` key, so a later apply of format v1 has to take the old
/// gateway keys with it and keep every other setting.
#[test]
fn opencode_v1_drops_the_gateway_keys_an_earlier_apply_wrote() {
    let machine = Machine::new();
    let repo = machine.repo();
    copy(
        &Path::new(env!("CARGO_MANIFEST_DIR")).join("../../examples/config-repo/lib/agents"),
        &repo.join("lib/agents"),
    );
    fs::create_dir_all(repo.join("common/agents")).unwrap();
    fs::write(repo.join("common/agents/AGENTS.md"), "hello\n").unwrap();

    let leftover = machine.home().join(".config/opencode/opencode.json");
    fs::create_dir_all(leftover.parent().unwrap()).unwrap();
    fs::write(
        &leftover,
        r#"{
  "theme": "dark",
  "providers": {
    "anthropic": { "settings": { "baseURL": "http://127.0.0.1:1/v1" } },
    "openai": { "settings": { "baseURL": "http://127.0.0.1:1/v1" } }
  }
}
"#,
    )
    .unwrap();

    machine.declare(
        r#"m.json("~/.config/opencode/opencode.json", { providers: { anthropic: { settings: { baseURL: "http://127.0.0.1:1/v1" } }, openai: { settings: { baseURL: "http://127.0.0.1:1/v1" } } } });"#,
    );
    let first = machine.rig(&["apply"]);
    assert!(first.status.success(), "{}", String::from_utf8_lossy(&first.stderr));
    assert!(config(&machine).get("providers").is_some());

    fs::write(
        repo.join("rig.ts"),
        r#"import { profile, rig } from "aqt-rig";
import { agents } from "./lib/agents/index.ts";
const main = (os) => profile(os, (m) => agents(m, { for: { opencode: { format: "v1" } }, gateway: { url: "http://127.0.0.1:1" }, instructions: "common/agents/AGENTS.md", skills: false }));
export default rig({
  profiles: { linux: main("linux"), mac: main("mac"), windows: main("windows") },
  default: { linux: "linux", mac: "mac", windows: "windows" },
});
"#,
    )
    .unwrap();
    let second = machine.rig(&["apply"]);
    assert!(
        second.status.success(),
        "{}",
        String::from_utf8_lossy(&[&second.stdout[..], &second.stderr[..]].concat())
    );
    let now = config(&machine);
    assert_eq!(now["theme"], "dark");
    assert!(now.get("providers").is_none(), "{now}");
    assert_eq!(now["provider"]["anthropic"]["options"]["baseURL"], "http://127.0.0.1:1/v1");
    assert_eq!(now["provider"]["openai"]["options"]["baseURL"], "http://127.0.0.1:1/v1");
}
