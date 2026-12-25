//! Compares what no caller sees with the Go code: the pins, the hints, the reading of Varlock's
//! messages and what an archive may put on the disk.

use std::collections::BTreeMap;
use std::fs;
use std::io::Write;
use std::path::Path;

use base64::Engine;
use base64::prelude::BASE64_STANDARD;
use flate2::Compression;
use flate2::write::GzEncoder;
use serde::Deserialize;
use serde_json::json;
use tar::EntryType;
use zip::write::SimpleFileOptions;

use crate::pins::{Packing, Tool, platform};
use crate::tools::{install_hint, missing_hint};
use crate::unpack::unpack;
use crate::varlock::Cause;

#[derive(Deserialize)]
#[serde(rename_all = "PascalCase")]
struct Answers {
    tools: Vec<GoTool>,
    causes: Vec<String>,
    unpacked: Vec<Unpacked>,
}

#[derive(Deserialize)]
#[serde(rename_all = "PascalCase")]
struct GoTool {
    tool: String,
    version: String,
    own: String,
    assets: BTreeMap<String, GoAsset>,
    install: Vec<String>,
    missing: Vec<String>,
}

#[derive(Debug, PartialEq, Deserialize)]
#[serde(rename_all = "PascalCase")]
struct GoAsset {
    #[serde(rename = "URL")]
    url: String,
    #[serde(rename = "SHA256")]
    sha256: String,
    size: u64,
    packing: usize,
    program: String,
}

#[derive(Debug, PartialEq, Deserialize)]
#[serde(rename_all = "PascalCase")]
struct Unpacked {
    error: String,
    files: Vec<String>,
}

struct Random(u64);

impl Random {
    fn below(&mut self, end: usize) -> usize {
        self.0 ^= self.0 << 13;
        self.0 ^= self.0 >> 7;
        self.0 ^= self.0 << 17;
        usize::try_from(self.0 % end as u64).unwrap()
    }
}

const PLATFORMS: [&str; 10] = [
    "linux/amd64",
    "linux/arm64",
    "linux-musl/amd64",
    "linux-musl/arm64",
    "darwin/amd64",
    "darwin/arm64",
    "windows/amd64",
    "windows/arm64",
    "freebsd/amd64",
    "linux/386",
];

fn messages() -> Vec<String> {
    let functions = [
        "exec",
        "ref",
        "forEnv",
        "regex",
        "randomNum",
        "randomHex",
        "randomString",
        "generateOtp",
        "cache",
        "op",
        "two words",
        "",
    ];
    let rests = [
        "expects exactly 1 argument",
        "expects at least 12 arguments",
        "expects at most x arguments",
        "expects at most 2",
        "Resolver does not support key-value args",
        "Resolver expects only key-value args here",
        "first argument must be a static string",
        "exec() the arg_2 expects a single static value",
        "the \"x\" must be a static string",
        "a: b() must be a static string",
        "must be static",
        "digits must be 6",
        "period is wrong",
        "cannot cache this",
        "command failed with exit code 1",
        "After switching to key-value function args",
        "",
    ];
    let mut messages: Vec<String> = [
        "Value is required but is currently empty",
        "Value is required but is currently empty.",
        "error resolving value: locked",
        "After switching to key-value function args, x",
        "Value must be a valid port number (0-65535)",
        "",
    ]
    .map(String::from)
    .into();
    for function in functions {
        messages.extend(rests.iter().map(|rest| format!("{function}(): {rest}")));
    }
    messages
}

/// An archive of a few entries whose names, kinds and modes go wrong together.
fn archive(random: &mut Random, packing: Packing) -> Vec<u8> {
    const NAMES: [&str; 18] = [
        "tool",
        "tool",
        "tool",
        "bin/tool",
        "./bin/x",
        "a/../b",
        "a//c",
        "a/b/../../../out",
        "../out",
        "/abs",
        "a\\b",
        "c:d",
        "a",
        "a/b",
        "bin/",
        "tool/",
        "./",
        "a/..",
    ];
    let count = 1 + random.below(4);
    let mut entries: Vec<(&str, usize, u32)> = (0..count)
        .map(|_| {
            (
                NAMES[random.below(18)],
                random.below(12),
                [0o644, 0o755, 0o4755, 0o400][random.below(4)],
            )
        })
        .collect();
    if random.below(3) > 0 {
        entries.push(("bin/program", 0, 0o600));
    }
    let mut data = match packing {
        Packing::TarGz => {
            let mut archive = tar::Builder::new(GzEncoder::new(Vec::new(), Compression::fast()));
            for (name, kind, mode) in entries {
                let kind = match kind {
                    1 => EntryType::Symlink,
                    2 => EntryType::Link,
                    3 => EntryType::Fifo,
                    4 => EntryType::Char,
                    5 | 6 => EntryType::Directory,
                    _ => EntryType::Regular,
                };
                let content = if kind == EntryType::Regular { name.as_bytes() } else { b"" };
                let mut header = tar::Header::new_ustar();
                header.as_mut_bytes()[..name.len()].copy_from_slice(name.as_bytes());
                header.set_entry_type(kind);
                header.set_mode(mode);
                header.set_size(content.len() as u64);
                if kind == EntryType::Symlink || kind == EntryType::Link {
                    header.set_link_name("../../out").unwrap();
                }
                header.set_cksum();
                archive.append(&header, content).unwrap();
            }
            archive.into_inner().unwrap().finish().unwrap()
        }
        Packing::Zip => {
            let mut archive = zip::ZipWriter::new(std::io::Cursor::new(Vec::new()));
            for (name, kind, mode) in entries {
                let options = SimpleFileOptions::default().unix_permissions(mode);
                // The writer refuses to hold one name twice.
                let written = match kind {
                    1 | 2 => archive.add_symlink(name, "../../out", options),
                    5 | 6 => archive.add_directory(name, options),
                    _ => archive.start_file(name, options),
                };
                if written.is_ok() && !matches!(kind, 1 | 2 | 5 | 6) && !name.ends_with('/') {
                    archive.write_all(name.as_bytes()).unwrap();
                }
            }
            archive.finish().unwrap().into_inner()
        }
    };
    if random.below(20) == 0 {
        data.truncate(data.len() / 2);
    }
    data
}

fn unpacked(data: &[u8], packing: Packing) -> Unpacked {
    fn list(root: &Path, folder: &Path, out: &mut Vec<String>) {
        for entry in fs::read_dir(folder).unwrap() {
            let path = entry.unwrap().path();
            let info = fs::symlink_metadata(&path).unwrap();
            #[cfg(unix)]
            let mode = std::os::unix::fs::PermissionsExt::mode(&info.permissions()) & 0o777;
            #[cfg(windows)]
            let mode = if info.is_dir() {
                0o777
            } else if info.permissions().readonly() {
                0o444
            } else {
                0o666
            };
            let content =
                if info.is_dir() { String::new() } else { fs::read_to_string(&path).unwrap() };
            let name = path.strip_prefix(root).unwrap().to_str().unwrap().replace('\\', "/");
            out.push(format!("{name} {mode:o} {content}"));
            if info.is_dir() {
                list(root, &path, out);
            }
        }
    }
    let folder = tempfile::tempdir().unwrap();
    let (download, into) = (folder.path().join("archive"), folder.path().join("into"));
    fs::write(&download, data).unwrap();
    fs::create_dir(&into).unwrap();
    let mut files = Vec::new();
    let done = unpack(&download, packing, &into, "bin/program");
    if done.is_ok() {
        list(&into, &into, &mut files);
        files.sort();
    }
    assert_eq!(fs::read_dir(folder.path()).unwrap().count(), 2, "it wrote outside its folder");
    Unpacked { error: done.err().map(|error| error.to_string()).unwrap_or_default(), files }
}

/// Go and the libraries here word a damaged archive and an error of the system differently.
fn told_apart(mut unpacked: Unpacked) -> Unpacked {
    if !unpacked.error.is_empty() && !unpacked.error.starts_with("the download holds") {
        unpacked.error = "failed".into();
    }
    if cfg!(windows) {
        // Go also carries over that a file is read-only.
        unpacked.files.iter_mut().for_each(|file| *file = file.replacen(" 444 ", " 666 ", 1));
    }
    unpacked.files.sort();
    unpacked
}

#[test]
fn pins_hints_causes_and_archives_are_those_of_go() {
    let mut random = Random(0xa5c4_11fe);
    let archives: Vec<_> = (0..400)
        .map(|index| if index % 2 == 0 { Packing::TarGz } else { Packing::Zip })
        .map(|packing| (archive(&mut random, packing), packing))
        .collect();
    let number = |packing| match packing {
        Packing::TarGz => 0,
        Packing::Zip => 1,
    };
    let asked: Vec<_> = archives
        .iter()
        .map(|(data, packing)| json!({"Data": BASE64_STANDARD.encode(data), "Packing": number(*packing), "Program": "bin/program"}))
        .collect();
    let messages = messages();
    let home = tempfile::tempdir().unwrap();
    let input = json!({"Home": home.path(), "Platforms": PLATFORMS, "Messages": messages, "Archives": asked});
    let answers = rig_oracle::ask(
        "./internal/secrets",
        "TestOracleTools",
        &serde_json::to_vec(&input).unwrap(),
    );
    let answers: Answers = serde_json::from_slice(&answers).unwrap();

    let mut pinned = 0;
    for (tool, go) in Tool::ALL.into_iter().zip(answers.tools) {
        assert_eq!((tool.name(), tool.version()), (go.tool.as_str(), go.version.as_str()));
        pinned += go.assets.len();
        for on in PLATFORMS.into_iter().chain(go.assets.keys().map(String::as_str)) {
            let asset = tool.download_for(on).map(|asset| GoAsset {
                packing: number(asset.packing),
                url: asset.url,
                sha256: asset.sha256,
                size: asset.size,
                program: asset.program,
            });
            assert_eq!(asset.as_ref(), go.assets.get(on), "{tool} on {on}");
        }
        let place = crate::Place {
            home: home.path().into(),
            repo: rig_config::Repo {
                path: home.path().into(),
                named_by: rig_config::NamedBy::Flag,
                skipped: None,
            },
            environment: crate::Environment::default(),
            interrupt: crate::Interrupt::default(),
        };
        assert_eq!(
            crate::Tools::new(&place).own(tool).to_str(),
            Some(go.own.as_str()),
            "on {}",
            platform()
        );
        let asked = PLATFORMS.iter().flat_map(|on| [(on, true), (on, false)]);
        for ((on, needed), (install, missing)) in asked.zip(go.install.iter().zip(&go.missing)) {
            assert_eq!(
                &install_hint(tool, needed, on).unwrap_or_default(),
                install,
                "{tool} on {on}"
            );
            assert_eq!(
                &missing_hint(tool, needed, on).unwrap_or_default(),
                missing,
                "{tool} on {on}"
            );
        }
    }
    assert_eq!(pinned, 22);

    assert_eq!(answers.causes.len(), messages.len());
    let mut misused = 0;
    for (message, go) in messages.iter().zip(&answers.causes) {
        assert_eq!(&format!("{:?}", Cause::of(message)), go, "{message}");
        misused += usize::from(go == "Misused");
    }
    assert!((50..messages.len()).contains(&misused), "{misused}");
    assert_eq!(Cause::of("Dependency TOKEN is invalid"), Cause::Dependency);

    assert_eq!(answers.unpacked.len(), archives.len());
    let mut good = 0;
    for ((data, packing), go) in archives.iter().zip(answers.unpacked) {
        good += usize::from(go.error.is_empty());
        assert_eq!(
            told_apart(unpacked(data, *packing)),
            told_apart(go),
            "{packing:?} {:?}",
            String::from_utf8_lossy(data)
        );
    }
    assert!((50..350).contains(&good), "{good} of 400 archives are good");
}
