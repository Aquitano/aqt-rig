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

/// A v1 profile that writes no gateway leaves an owner's provider settings alone.
#[test]
fn opencode_v1_without_a_gateway_keeps_an_owner_provider_entry() {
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
    "openai": { "settings": { "timeout": 30 } }
  }
}
"#,
    )
    .unwrap();

    fs::write(
        repo.join("rig.ts"),
        r#"import { profile, rig } from "aqt-rig";
import { agents } from "./lib/agents/index.ts";
const main = (os) => profile(os, (m) => agents(m, { for: { opencode: { format: "v1", gateway: false } }, instructions: "common/agents/AGENTS.md", skills: false }));
export default rig({
  profiles: { linux: main("linux"), mac: main("mac"), windows: main("windows") },
  default: { linux: "linux", mac: "mac", windows: "windows" },
});
"#,
    )
    .unwrap();
    let applied = machine.rig(&["apply"]);
    assert!(
        applied.status.success(),
        "{}",
        String::from_utf8_lossy(&[&applied.stdout[..], &applied.stderr[..]].concat())
    );
    let now = config(&machine);
    assert_eq!(now["theme"], "dark");
    assert_eq!(now["providers"]["openai"]["settings"]["timeout"], 30);
}

/// A write that stops short must leave the previous config readable.
#[cfg(unix)]
#[test]
fn a_cut_off_cleanup_keeps_the_previous_opencode_config() {
    use std::os::unix::fs::PermissionsExt;
    use std::process::Command;

    let home = tempfile::tempdir().unwrap();
    let file = home.path().join(".config/opencode/opencode.json");
    fs::create_dir_all(file.parent().unwrap()).unwrap();
    let before = format!(
        "{{\n  \"theme\": \"dark\",\n  \"note\": \"{}\",\n  \"providers\": {{\n    \"openai\": {{ \"settings\": {{ \"baseURL\": \"http://127.0.0.1:1/v1\" }} }}\n  }}\n}}\n",
        "x".repeat(2000)
    );
    fs::write(&file, &before).unwrap();
    fs::set_permissions(&file, fs::Permissions::from_mode(0o600)).unwrap();

    let script = Path::new(env!("CARGO_MANIFEST_DIR"))
        .join("../../examples/config-repo/lib/agents/drop-stale-providers.sh");
    let output = Command::new("sh")
        .arg("-c")
        .arg(format!("ulimit -f 1; exec sh '{}'", script.display()))
        .env("HOME", home.path())
        .output()
        .unwrap();
    assert!(!output.status.success(), "{}", String::from_utf8_lossy(&output.stderr));
    let after = fs::read_to_string(&file).unwrap();
    let parsed: Value = serde_json::from_str(&after).unwrap();
    assert_eq!(parsed["theme"], "dark");
    assert_eq!(parsed["providers"]["openai"]["settings"]["baseURL"], "http://127.0.0.1:1/v1");
    assert_eq!(fs::metadata(&file).unwrap().permissions().mode() & 0o777, 0o600);
}

/// An unattended apply keeps an owner-created link, so cleanup must leave that link and its target.
#[cfg(unix)]
#[test]
fn opencode_v1_leaves_an_owner_created_config_link() {
    let machine = Machine::new();
    let repo = machine.repo();
    copy(
        &Path::new(env!("CARGO_MANIFEST_DIR")).join("../../examples/config-repo/lib/agents"),
        &repo.join("lib/agents"),
    );
    fs::create_dir_all(repo.join("common/agents")).unwrap();
    fs::write(repo.join("common/agents/AGENTS.md"), "hello\n").unwrap();

    let target = machine.home().join("other/opencode.json");
    fs::create_dir_all(target.parent().unwrap()).unwrap();
    let before = r#"{"theme":"dark","providers":{"openai":{"settings":{"baseURL":"http://127.0.0.1:9/v1"}}}}"#;
    fs::write(&target, before).unwrap();
    let link = machine.home().join(".config/opencode/opencode.json");
    fs::create_dir_all(link.parent().unwrap()).unwrap();
    std::os::unix::fs::symlink(&target, &link).unwrap();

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
    let applied = machine.rig(&["apply"]);
    assert!(
        applied.status.success(),
        "{}",
        String::from_utf8_lossy(&[&applied.stdout[..], &applied.stderr[..]].concat())
    );
    assert!(fs::symlink_metadata(&link).unwrap().file_type().is_symlink());
    assert_eq!(fs::read_to_string(&target).unwrap(), before);
}

/// The Node fallback has to migrate a file, keep a BOM, and leave the previous file after a short write.
#[cfg(unix)]
#[test]
fn the_node_cleanup_migrates_and_keeps_the_file_when_a_write_stops() {
    use std::os::unix::fs::{PermissionsExt, symlink};
    use std::process::Command;

    let tools = tempfile::tempdir().unwrap();
    let node = std::env::split_paths(&std::env::var_os("PATH").unwrap())
        .map(|folder| folder.join("node"))
        .find(|path| path.is_file())
        .expect("node");
    symlink(node, tools.path().join("node")).unwrap();
    let path = tools.path().display().to_string();
    let script = Path::new(env!("CARGO_MANIFEST_DIR"))
        .join("../../examples/config-repo/lib/agents/drop-stale-providers.sh");

    let home = tempfile::tempdir().unwrap();
    let file = home.path().join(".config/opencode/opencode.json");
    fs::create_dir_all(file.parent().unwrap()).unwrap();
    fs::write(
        &file,
        b"\xef\xbb\xbf{\"theme\":\"dark\",\"id\":9007199254740993,\"providers\":{\"openai\":{\"settings\":{\"baseURL\":\"http://127.0.0.1:1/v1\"}}}}\n",
    )
    .unwrap();
    let migrated = Command::new("/bin/sh")
        .arg(&script)
        .env("HOME", home.path())
        .env("PATH", &path)
        .output()
        .unwrap_or_else(|error| panic!("{}: {error}", script.display()));
    assert!(migrated.status.success(), "{}", String::from_utf8_lossy(&migrated.stderr));
    let after = fs::read(&file).unwrap();
    assert!(after.starts_with(b"\xef\xbb\xbf"), "{after:?}");
    let text = std::str::from_utf8(&after[3..]).unwrap();
    assert!(text.contains("9007199254740993"), "{text}");
    assert!(!text.contains("9007199254740992"), "{text}");
    let parsed: Value = serde_json::from_slice(&after[3..]).unwrap();
    assert_eq!(parsed["theme"], "dark");
    assert!(parsed.get("providers").is_none(), "{parsed}");

    let bad = tempfile::tempdir().unwrap();
    let bad_file = bad.path().join(".config/opencode/opencode.json");
    fs::create_dir_all(bad_file.parent().unwrap()).unwrap();
    let invalid = b"{\"theme\":\"da\xffrk\",\"providers\":{\"openai\":{\"settings\":{\"baseURL\":\"http://127.0.0.1:1/v1\"}}}}\n";
    fs::write(&bad_file, invalid).unwrap();
    let refused = Command::new("/bin/sh")
        .arg(&script)
        .env("HOME", bad.path())
        .env("PATH", &path)
        .output()
        .unwrap();
    assert!(!refused.status.success(), "{}", String::from_utf8_lossy(&refused.stderr));
    assert_eq!(fs::read(&bad_file).unwrap(), invalid);

    let cut = tempfile::tempdir().unwrap();
    let cut_file = cut.path().join(".config/opencode/opencode.json");
    fs::create_dir_all(cut_file.parent().unwrap()).unwrap();
    let before = format!(
        "{{\n  \"theme\": \"dark\",\n  \"note\": \"{}\",\n  \"providers\": {{\n    \"openai\": {{ \"settings\": {{ \"baseURL\": \"http://127.0.0.1:1/v1\" }} }}\n  }}\n}}\n",
        "x".repeat(2000)
    );
    fs::write(&cut_file, &before).unwrap();
    fs::set_permissions(&cut_file, fs::Permissions::from_mode(0o600)).unwrap();
    let stopped = Command::new("/bin/sh")
        .arg("-c")
        .arg(format!("ulimit -f 1; exec /bin/sh '{}'", script.display()))
        .env("HOME", cut.path())
        .env("PATH", &path)
        .output()
        .unwrap();
    assert!(!stopped.status.success(), "{}", String::from_utf8_lossy(&stopped.stderr));
    let kept = fs::read_to_string(&cut_file).unwrap();
    let parsed: Value = serde_json::from_str(&kept).unwrap();
    assert_eq!(parsed["theme"], "dark");
    assert_eq!(parsed["providers"]["openai"]["settings"]["baseURL"], "http://127.0.0.1:1/v1");
}

/// Apply keeps a config that is not UTF-8, so cleanup must leave those bytes alone.
#[test]
fn opencode_v1_leaves_a_config_that_is_not_utf8() {
    let setup = |bytes: &[u8]| {
        let machine = Machine::new();
        let repo = machine.repo();
        copy(
            &Path::new(env!("CARGO_MANIFEST_DIR")).join("../../examples/config-repo/lib/agents"),
            &repo.join("lib/agents"),
        );
        fs::create_dir_all(repo.join("common/agents")).unwrap();
        fs::write(repo.join("common/agents/AGENTS.md"), "hello\n").unwrap();
        let file = machine.home().join(".config/opencode/opencode.json");
        fs::create_dir_all(file.parent().unwrap()).unwrap();
        fs::write(&file, bytes).unwrap();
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
        (machine, file)
    };

    let text = "{\n  \"theme\": \"dark\",\n  \"providers\": {\n    \"openai\": { \"settings\": { \"baseURL\": \"http://127.0.0.1:1/v1\" } }\n  }\n}\n";
    let utf16: Vec<u8> = text.encode_utf16().flat_map(u16::to_le_bytes).collect();
    let mut utf16_bom = vec![0xff, 0xfe];
    utf16_bom.extend_from_slice(&utf16);
    let (machine, file) = setup(&utf16_bom);
    let _ = machine.rig(&["apply"]);
    assert_eq!(fs::read(&file).unwrap(), utf16_bom);

    let invalid = b"{\"theme\":\"da\xffrk\",\"providers\":{\"openai\":{\"settings\":{\"baseURL\":\"http://127.0.0.1:1/v1\"}}}}\n";
    let (machine, file) = setup(invalid);
    let _ = machine.rig(&["apply"]);
    assert_eq!(fs::read(&file).unwrap(), invalid);
}

/// Apply keeps a config whose second BOM makes JSON invalid, so Node cleanup must leave those bytes.
#[cfg(unix)]
#[test]
fn opencode_v1_node_cleanup_leaves_a_config_with_two_boms() {
    use std::os::unix::fs::symlink;

    let machine = Machine::new();
    let repo = machine.repo();
    copy(
        &Path::new(env!("CARGO_MANIFEST_DIR")).join("../../examples/config-repo/lib/agents"),
        &repo.join("lib/agents"),
    );
    fs::create_dir_all(repo.join("common/agents")).unwrap();
    fs::write(repo.join("common/agents/AGENTS.md"), "hello\n").unwrap();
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

    let before = b"\xef\xbb\xbf\xef\xbb\xbf{\"theme\":\"dark\",\"providers\":{\"openai\":{\"settings\":{\"baseURL\":\"http://127.0.0.1:1/v1\"}}}}\n";
    let file = machine.home().join(".config/opencode/opencode.json");
    fs::create_dir_all(file.parent().unwrap()).unwrap();
    fs::write(&file, before).unwrap();

    let tools = tempfile::tempdir().unwrap();
    let path_now = std::env::var_os("PATH").unwrap();
    for name in ["node", "git", "sh", "bash"] {
        let found = std::env::split_paths(&path_now)
            .map(|folder| folder.join(name))
            .find(|path| path.is_file())
            .unwrap_or_else(|| panic!("{name}"));
        symlink(found, tools.path().join(name)).unwrap();
    }
    let applied = machine.start(&["apply"]).env("PATH", tools.path()).output().unwrap();
    let output = [&applied.stdout[..], &applied.stderr[..]].concat();
    let said = String::from_utf8_lossy(&output);
    assert!(said.contains("opencode-v1-providers"), "{said}");
    assert!(!said.contains("bash is required"), "{said}");
    assert_eq!(fs::read(&file).unwrap(), before, "{said}");
}

/// Node cleanup must keep an unrelated `__proto__` member that a plain object would drop.
#[cfg(unix)]
#[test]
fn opencode_v1_node_cleanup_keeps_a_literal_proto_member() {
    use std::os::unix::fs::symlink;

    let machine = Machine::new();
    let repo = machine.repo();
    copy(
        &Path::new(env!("CARGO_MANIFEST_DIR")).join("../../examples/config-repo/lib/agents"),
        &repo.join("lib/agents"),
    );
    fs::create_dir_all(repo.join("common/agents")).unwrap();
    fs::write(repo.join("common/agents/AGENTS.md"), "hello\n").unwrap();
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

    let file = machine.home().join(".config/opencode/opencode.json");
    fs::create_dir_all(file.parent().unwrap()).unwrap();
    fs::write(
        &file,
        r#"{
  "provider": {
    "custom": {
      "options": {
        "__proto__": { "keep": true },
        "timeout": 30
      }
    }
  },
  "providers": {
    "openai": { "settings": { "baseURL": "http://127.0.0.1:1/v1" } }
  }
}
"#,
    )
    .unwrap();

    let tools = tempfile::tempdir().unwrap();
    let path_now = std::env::var_os("PATH").unwrap();
    for name in ["node", "git", "sh", "bash"] {
        let found = std::env::split_paths(&path_now)
            .map(|folder| folder.join(name))
            .find(|path| path.is_file())
            .unwrap_or_else(|| panic!("{name}"));
        symlink(found, tools.path().join(name)).unwrap();
    }
    let applied = machine.start(&["apply"]).env("PATH", tools.path()).output().unwrap();
    let output = [&applied.stdout[..], &applied.stderr[..]].concat();
    let said = String::from_utf8_lossy(&output);
    assert!(applied.status.success(), "{said}");
    let after = fs::read_to_string(&file).unwrap();
    assert!(after.contains("\"__proto__\""), "{after}");
    assert!(after.contains("\"keep\""), "{after}");
    assert!(after.contains("\"timeout\""), "{after}");
    assert!(!after.contains("\"providers\""), "{after}");
}
