//! Asks the Go packages of this repo what they do. The Go code is the reference until the Rust
//! code replaces it, so a comparison runs it instead of reading a table that could go stale.
#![allow(clippy::expect_used, clippy::panic, reason = "only tests use this crate")]

use std::path::{Path, PathBuf};
use std::process::Command;

pub fn repo_root() -> PathBuf {
    Path::new(env!("CARGO_MANIFEST_DIR")).ancestors().nth(2).expect("crates/ is in the repo").into()
}

/// A program of the repo's Go toolchain, without the git variables a hook or a rebase sets.
pub fn go() -> Command {
    let mut go = Command::new("go");
    go.current_dir(repo_root());
    for (name, _) in std::env::vars_os() {
        if name.to_string_lossy().starts_with("GIT_") {
            go.env_remove(name);
        }
    }
    go
}

/// Runs one oracle test, which reads `in` and writes `out` in the folder `AQT_RIG_ORACLE` names.
pub fn ask(package: &str, test: &str, input: &[u8]) -> Vec<u8> {
    let dir = tempfile::tempdir().expect("make a folder for the oracle");
    std::fs::write(dir.path().join("in"), input).expect("write the oracle's input");
    let output = go()
        .args(["test", "-count=1", "-run", &format!("^{test}$"), package])
        .env("AQT_RIG_ORACLE", dir.path())
        .output()
        .expect("start go, which the tests that compare with Go need on the PATH");
    assert!(
        output.status.success(),
        "{package} {test} failed:\n{}{}",
        String::from_utf8_lossy(&output.stdout),
        String::from_utf8_lossy(&output.stderr)
    );
    std::fs::read(dir.path().join("out"))
        .unwrap_or_else(|error| panic!("{package} {test} wrote no answer: {error}"))
}
