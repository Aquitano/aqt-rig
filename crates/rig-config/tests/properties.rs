//! `machine.yaml` holds the repo, the profile and the signers of a machine, so what is saved has to read back
//! as it was, whatever YAML makes of the text. Each case has its own fixed seed.
#![allow(clippy::unwrap_used)]

use std::path::PathBuf;

use fastrand::Rng;
use rig_config::{Machine, machine_file};

const CASES: u64 = 400;

/// Text that YAML reads as something else, folds, trims or has to escape.
const PIECES: [&str; 37] = [
    "work",
    "on",
    "off",
    "yes",
    "~",
    "null",
    "0x10",
    "0o7",
    "1e3",
    ".inf",
    "12:30",
    "2026-12-26",
    "<<",
    " ",
    "  ",
    "\n",
    "\n\n",
    "\t",
    "\r",
    ": ",
    " #",
    "#",
    "- ",
    "? ",
    "'",
    "\"",
    "\\",
    "&a",
    "*a",
    "!!int ",
    "%",
    "@",
    "| ",
    "{[,",
    "\u{1f600}\u{2028}\u{85}",
    "\u{2029}",
    "\u{feff}\u{7f}\u{1}",
];

fn text(rng: &mut Rng) -> String {
    let text: String = (0..rng.usize(1..5)).map(|_| rng.choice(PIECES).unwrap()).collect();
    if rng.u8(..10) == 0 { text.repeat(30) } else { text }
}

fn folder(rng: &mut Rng) -> PathBuf {
    let root = if cfg!(windows) { "C:\\" } else { "/" };
    #[cfg(target_os = "linux")]
    if rng.u8(..5) == 0 {
        use std::os::unix::ffi::OsStringExt;
        let name = (0..rng.usize(1..80)).map(|_| rng.u8(1..)).collect();
        return PathBuf::from(root).join(std::ffi::OsString::from_vec(name));
    }
    format!("{root}{}", text(rng)).into()
}

fn machine(rng: &mut Rng) -> Machine {
    let mut maybe = |make: fn(&mut Rng) -> String| rng.bool().then(|| make(rng));
    let id = |rng: &mut Rng| {
        rng.choice(["on", "1e3", "~x", "-", "2026-12-26", "a_b.c"]).unwrap().replace('~', "")
    };
    let url = |rng: &mut Rng| {
        rng.choice(["https://hub.example/r?a=%20&b", "http://127.0.0.1:8/x", "https://[::1]/"])
            .unwrap()
            .into()
    };
    let (profile, id, report_url) = (maybe(text), maybe(id), maybe(url));
    Machine {
        repo: rng.bool().then(|| folder(rng)),
        profile,
        id,
        report_url,
        extensions_off: rng.bool(),
        signers: rng.bool().then(|| folder(rng)),
        self_upgrade: rng.bool(),
    }
}

#[test]
fn a_saved_machine_reads_back_as_it_was() {
    let home = tempfile::tempdir().unwrap();
    for case in 0..CASES {
        let machine = machine(&mut Rng::with_seed(case));
        machine.save(home.path()).unwrap();
        let shown =
            || String::from_utf8(std::fs::read(machine_file(home.path())).unwrap()).unwrap();
        assert_eq!(Machine::load(home.path()).as_ref(), Ok(&machine), "case {case}:\n{}", shown());
        assert!(
            !machine.save(home.path()).unwrap(),
            "case {case}: a second save writes:\n{}",
            shown()
        );
    }
}
