//! What the agents module writes, built from the example repo.

#![allow(clippy::unwrap_used)]

#[allow(dead_code, reason = "this test needs the example repo alone")]
mod repos;

use rig_script::{Limits, evaluate};
use serde_json::{Value, json};

/// OpenCode 1 leaves out the keys of version 2, so its requests would go past the gateway.
#[test]
fn opencode_gets_the_gateway_keys_of_its_format() {
    let keys = |options: &str| {
        let folder = tempfile::tempdir().unwrap();
        repos::module_repo(folder.path());
        let rig = format!(
            "import {{ profile, rig }} from \"aqt-rig\";\nimport {{ agents }} from \"./lib/agents/index.ts\";\nexport default rig({{ profiles: {{ lin: profile(\"linux\", (m) => agents(m, {{ for: {{ opencode: {options} }}, gateway: {{ url: \"http://127.0.0.1:1\" }}, instructions: \"common/agents/AGENTS.md\", skills: false }})) }} }});\n"
        );
        std::fs::write(folder.path().join("rig.ts"), rig).unwrap();
        let built = evaluate(folder.path(), None, &Limits::default(), &mut |_| {}).unwrap();
        let plan: Value = serde_json::from_str(built.plan.get()).unwrap();
        let calls = plan["profiles"]["lin"]["calls"].as_array().unwrap();
        calls.iter().find_map(|call| call.get("doc")).unwrap().clone()
    };
    let at = |kind: &str| {
        json!({
            "anthropic": { (kind): { "baseURL": "http://127.0.0.1:1/v1" } },
            "openai": { (kind): { "baseURL": "http://127.0.0.1:1/v1" } },
        })
    };
    assert_eq!(keys("{}"), json!({ "providers": at("settings") }));
    assert_eq!(keys("{ format: \"v1\" }"), json!({ "provider": at("options") }));
}
