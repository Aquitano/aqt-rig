#![allow(clippy::unwrap_used)]
use rig_native::doc::{
    Change, DocError, Format, Path, Value, edit, from_json, from_typed, parse, to_typed,
};
use serde::Deserialize;
use serde_json::value::RawValue;
fn repo_root() -> std::path::PathBuf {
    std::path::PathBuf::from(env!("CARGO_MANIFEST_DIR")).join("../..").canonicalize().unwrap()
}

#[derive(Deserialize)]
struct KnownChange {
    path: Vec<String>,
    value: Option<Box<RawValue>>,
}
fn text(text: &str) -> Value {
    Value::String(text.into())
}
#[test]
fn an_edit_takes_one_byte_order_mark_and_leaves_a_second_to_the_parser() {
    for (format, text) in [(Format::Toml, "a = 1\n"), (Format::Json, "{\n  \"a\": 1\n}\n")] {
        let marked = |marks: usize| ("\u{feff}".repeat(marks) + text).into_bytes();
        assert_eq!(edit(format, &marked(1), &[]).unwrap(), marked(1));
        assert!(edit(format, &marked(2), &[]).is_err(), "{format}");
    }
}

#[test]
fn edits_keep_the_owners_comments_and_layout() {
    for (format, name) in [(Format::Json, "json"), (Format::Toml, "toml")] {
        let folder = repo_root().join("internal/doc/testdata").join(name);
        let mut count = 0;
        for entry in std::fs::read_dir(folder).unwrap() {
            let path = entry.unwrap().path();
            let Some(case) =
                path.file_name().unwrap().to_str().unwrap().strip_suffix(&format!(".in.{name}"))
            else {
                continue;
            };
            let listed =
                std::fs::read(path.with_file_name(format!("{case}.changes.json"))).unwrap();
            let listed: Vec<KnownChange> = serde_json::from_slice(&listed).unwrap();
            let changes: Vec<_> = listed
                .into_iter()
                .map(|c| Change {
                    path: Path(c.path),
                    value: c.value.map(|raw| from_json(raw.get().as_bytes()).unwrap()),
                })
                .collect();
            let data = std::fs::read(&path).unwrap();
            let expected =
                std::fs::read(path.with_file_name(format!("{case}.want.{name}"))).unwrap();
            assert_eq!(edit(format, &data, &changes).unwrap(), expected, "{case}");
            count += 1;
        }
        assert!(count > 0);
    }
}

#[test]
fn whole_file_records_keep_arbitrary_bytes() {
    let bytes: Vec<u8> = (0..=255).collect();
    let value = Value::text(bytes);
    assert_eq!(from_typed(to_typed(&value).as_bytes()).unwrap(), value);
}
/// A parse error says where, and what stands in for it says nothing of the file.
#[test]
fn a_parse_error_names_the_line_and_can_be_withheld() {
    for (format, data) in [
        (Format::Json, "{\n  \"token\": \"hunter2\",\n  \"b\": {\"c\":\n \"\\ud800\"}\n}"),
        (Format::Json, "{\n\"a\": {\n\n\"hunter2\": 1, \"hunter2\": 2}}"),
        (Format::Toml, "\u{feff}token = \"hunter2\"\n\n\nb = hunter2\n"),
        (Format::Toml, "[a.b]\n\n[a]\nb.hunter2 = 1\n"),
    ] {
        let error = parse(format, data.as_bytes()).unwrap_err();
        assert!(matches!(&error, DocError::Parse(e) if e.line == 4), "{error}");
        assert_eq!(error.withheld(), "does not parse");
    }
}

/// Go reads a document nested 10,000 deep. A fixed stack does not, so it is an error, never a crash.
#[test]
fn deep_nesting_is_an_error() {
    let nested = |depth: usize| "[".repeat(depth) + &"]".repeat(depth);
    let deepest = from_json(nested(128).as_bytes()).unwrap();
    assert_eq!(from_typed(to_typed(&deepest).as_bytes()).unwrap(), deepest);
    assert!(from_json(nested(20_000).as_bytes()).is_err());
    assert!(parse(Format::Toml, format!("a = {}", nested(20_000)).as_bytes()).is_err());
    let change = Change { path: Path(vec!["a".into(); 200]), value: Some(text("x")) };
    assert!(edit(Format::Json, b"{}", &[change]).is_err());
}
