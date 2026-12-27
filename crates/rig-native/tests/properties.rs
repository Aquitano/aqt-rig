//! What a record keeps and what an edit does to an owner's file, for generated values and files. A record
//! that reads back as another value gives the wrong thing back. Each case has its own fixed seed.
#![allow(clippy::unwrap_used)]

use std::collections::BTreeMap;
use std::process::Command;

use fastrand::Rng;
use rig_domain::Observation;
use rig_native::doc::{
    Change, DocError, Format, Leaf, Path, Problem, Value, check, edit, from_typed, leaves, look,
    parse, to_typed, write_gitconfig, write_ini,
};

const VALUES: u64 = 3_000;
const FILES: u64 = 1_000;
/// Each starts git, which is slow on Windows.
const GIT_FILES: u64 = if cfg!(windows) { 40 } else { 150 };

/// Text that JSON, TOML and Go's writer each escape in their own way.
const TEXTS: [&str; 14] = [
    "",
    "plain",
    "a b",
    "a.b",
    "\"quoted\" \\ 'too'",
    "line\nline\r\nline\r",
    "\t\u{8}\u{c}\u{1f}\u{7f}\0",
    "<&>",
    "\u{2028}\u{2029}\u{85}",
    "\u{feff}é\u{1f600}",
    "# no comment",
    "[a] = {}",
    "true",
    "1979-05-27",
];
const INTEGERS: [&str; 5] = ["0", "-7", "42", "9007199254740993", "-9223372036854775808"];
const FLOATS: [&str; 4] = ["1.50", "-0.0", "6.02E+23", "0.1"];

fn text(rng: &mut Rng) -> String {
    (0..rng.usize(..3)).map(|_| rng.choice(TEXTS).unwrap()).collect()
}

/// A value both formats can hold. `depth` is how far it may nest.
fn value(rng: &mut Rng, depth: usize) -> Value {
    match rng.u8(..if depth == 0 { 4 } else { 6 }) {
        0 => Value::String(text(rng)),
        1 => Value::Integer(rng.choice(INTEGERS).unwrap().into()),
        2 => Value::Float(rng.choice(FLOATS).unwrap().into()),
        3 => Value::Bool(rng.bool()),
        4 => Value::Array((0..rng.usize(..4)).map(|_| value(rng, depth - 1)).collect()),
        _ => {
            let names = ["a", "b.c", "", "\"", "é"].into_iter().filter(|_| rng.bool());
            let names: Vec<_> = names.collect();
            Value::Object(names.into_iter().map(|n| (n.into(), value(rng, depth - 1))).collect())
        }
    }
}

/// A value of any kind that a record can hold.
fn recorded(rng: &mut Rng) -> Value {
    match rng.u8(..8) {
        0 => Value::Null,
        1 => Value::Datetime("1979-05-27 07:32:00.5-07:00".into()),
        2 => Value::text((0..rng.usize(..20)).map(|_| rng.u8(..)).collect()),
        3 => Value::Integer(rng.choice(["0x10", "1_000", "+5", "0b11"]).unwrap().into()),
        4 => Value::Float(rng.choice(["inf", "-nan", "1_0.5", "1e400"]).unwrap().into()),
        _ => value(rng, 3),
    }
}

#[test]
fn a_recorded_value_reads_back_as_it_was() {
    for case in 0..VALUES {
        let value = recorded(&mut Rng::with_seed(case));
        let saved = to_typed(&value);
        let read = from_typed(saved.as_bytes()).unwrap();
        assert_eq!(read, value, "case {case}: {saved}");
        // `==` passes over how a number is spelled, which a give-back restores too.
        assert_eq!(to_typed(&read), saved, "case {case}");
    }
}

/// The keys that a change can name. Some lead through others, so that a value can stand where an object
/// is needed.
const PATHS: [&[&str]; 9] = [
    &["a"],
    &["b"],
    &["t"],
    &["t", "a"],
    &["t", "b c"],
    &["t", "u"],
    &["t", "u", "x"],
    &["v", "w", "x"],
    &["list"],
];

/// A file as an owner writes it, and the lines in it that no change names.
struct Written {
    text: String,
    owners: Vec<String>,
}

/// A table that a comment keeps in the file holds nothing.
fn held(tree: &Value) -> BTreeMap<Path, Value> {
    leaves(tree).into_iter().map(|Leaf { path, value }| (path, value)).collect()
}

fn set(Leaf { path, value }: Leaf) -> Change {
    Change { path, value: Some(value) }
}

fn json_file(rng: &mut Rng) -> Written {
    let mut tree = Value::Object(Vec::new());
    for path in PATHS {
        if rng.bool() && !matches!(look(&tree, &path_of(path)), Observation::Blocked(_)) {
            Change { path: path_of(path), value: Some(value(rng, 1)) }.apply(&mut tree);
        }
    }
    let changes: Vec<_> = leaves(&tree).into_iter().map(set).collect();
    let text = edit(Format::Json, b"{\"mine\": 1.50}", &changes).unwrap();
    Written { text: String::from_utf8(text).unwrap(), owners: vec!["  \"mine\": 1.50".into()] }
}

/// Writes each value in one of the ways TOML has for it, among lines of the owner.
fn toml_file(rng: &mut Rng) -> Written {
    const VALUES: [&str; 10] = [
        "1",
        "0x1F # hex",
        "1.50",
        "'C:\\path'",
        "\"\"\"\ntwo\nlines\"\"\"",
        "1979-05-27T07:32:00Z",
        "[1, 2] # some",
        "[\n  \"a\", # first\n  \"b\",\n]",
        "true",
        "\"é # text\"",
    ];
    let mut written = Written { text: String::new(), owners: Vec::new() };
    let mut owners = |rng: &mut Rng, text: &mut String| {
        let line = match rng.u8(..4) {
            0 => format!("# note {}", written.owners.len()),
            1 => format!("mine{} = 0x2A # mine", written.owners.len()),
            2 => return text.push('\n'),
            _ => return,
        };
        text.push_str(&line);
        text.push('\n');
        written.owners.push(line);
    };
    let text = &mut written.text;
    let mut keys = |rng: &mut Rng, text: &mut String, names: &[&str]| {
        for name in names {
            owners(rng, text);
            if rng.bool() {
                let space = rng.choice(["", " ", "  "]).unwrap();
                let value = rng.choice(VALUES).unwrap();
                text.push_str(&format!("{name}{space}={space}{value}\n"));
            }
        }
        owners(rng, text);
    };
    keys(rng, text, &["a", "b"]);
    match rng.u8(..5) {
        0 => text.push_str("t = { a = 1, \"b c\" = 'x', u = { x = 2 } } # inline\n"),
        1 => keys(rng, text, &["t.a", "t.\"b c\"", "t.u.x"]),
        2 => {
            text.push_str("\n[t] # table\n");
            keys(rng, text, &["a", "'b c'", "u.x"]);
        }
        3 => {
            text.push_str("[t]\n");
            keys(rng, text, &["a"]);
            text.push_str("\n  [t.u]\n");
            keys(rng, text, &["  x"]);
        }
        _ => {}
    }
    match rng.u8(..4) {
        0 => text.push_str("\n[[list]]\nname = 1\n[list.sub]\nx = 1\n\n[[list]]\nname = 2\n"),
        1 => {
            text.push_str("[v.w]\n");
            keys(rng, text, &["x"]);
        }
        2 => text.push_str("[v.w] # empty\n"),
        _ => {}
    }
    if rng.u8(..4) == 0 {
        text.pop();
    }
    written
}

fn path_of(keys: &[&str]) -> Path {
    Path(keys.iter().map(ToString::to_string).collect())
}

fn changes(rng: &mut Rng, tree: &Value) -> Vec<Change> {
    let mut tree = tree.clone();
    let mut changes = Vec::new();
    // A plan names each address once.
    let mut paths = PATHS;
    rng.shuffle(&mut paths);
    for path in paths.into_iter().take(rng.usize(1..5)).map(path_of) {
        // The rule writes no address that the shape of the file keeps out, and removes only what is there.
        let value = match look(&tree, &path) {
            Observation::Blocked(_) => continue,
            Observation::Present(_) if rng.bool() => None,
            Observation::Present(_) | Observation::Vacant => {
                let value = value(rng, 2);
                let is_leaf = !matches!(value, Value::Object(_));
                Some(if is_leaf { value } else { Value::Bool(false) })
            }
        };
        let change = Change { path, value };
        change.apply(&mut tree);
        changes.push(change);
    }
    changes
}

/// Whether the changes take the last key out of a table below the path first. A comment keeps such a
/// [table] in the file, and then `edit` refuses the whole change rather than lose the comment.
fn is_emptied(changes: &[Change], path: &Path) -> bool {
    changes.iter().any(|change| change.value.is_none() && change.path.0.starts_with(&path.0))
}

#[test]
fn an_edit_gives_what_the_rule_decided_and_keeps_the_owners_lines() {
    let mut edited = 0;
    for case in 0..FILES {
        let mut rng = Rng::with_seed(case);
        for format in [Format::Json, Format::Toml] {
            let Written { mut text, owners } = match format {
                Format::Json => json_file(&mut rng),
                Format::Toml => toml_file(&mut rng),
                Format::Ini | Format::Gitconfig => continue,
            };
            if rng.u8(..4) == 0 {
                text = text.replace('\n', "\r\n");
            }
            let before = parse(format, text.as_bytes()).unwrap_or_else(|e| panic!("{e}:\n{text}"));
            let changes = changes(&mut rng, &before);
            let mut wanted = before.clone();
            changes.iter().for_each(|change| change.apply(&mut wanted));

            let why = || format!("case {case}: {changes:#?} in\n{text}");
            let after = match edit(format, text.as_bytes(), &changes) {
                Ok(after) => String::from_utf8(after).unwrap(),
                Err(DocError::Leaf { path, problem: Problem::NotLeaf })
                    if format == Format::Toml && is_emptied(&changes, &path) =>
                {
                    continue;
                }
                Err(error) => panic!("{error}, {}", why()),
            };
            let read = parse(format, after.as_bytes()).unwrap();
            assert_eq!(held(&read), held(&wanted), "{} gave\n{after}", why());
            for line in &owners {
                let kept = after.lines().any(|kept| kept.trim_end_matches(',') == line);
                assert!(kept, "{line:?} is gone, {} gave\n{after}", why());
            }
            if text.contains("\r\n") {
                let bare = after.replace("\r\n", "").contains('\n');
                assert!(!bare, "a bare line feed, {} gave\n{after}", why());
            }
            if held(&wanted) == held(&before) {
                assert_eq!(after, text, "nothing changed, {}", why());
            }
            let there: Vec<_> = leaves(&read).into_iter().map(set).collect();
            let same = String::from_utf8(edit(format, after.as_bytes(), &there).unwrap()).unwrap();
            assert_eq!(same, after, "values that are there already, {}", why());
            edited += usize::from(after != text);
        }
    }
    assert!(edited > FILES as usize, "only {edited} files were edited");
}

/// What stands between the letters of a name or a value, where INI and git each read some in their own way.
const PIECES: [&str; 20] = [
    "a",
    "B",
    "-",
    ".",
    " ",
    "\t",
    "\n",
    "\r",
    "\"",
    "'",
    "\\",
    ";",
    "#",
    "=",
    "[",
    "]",
    "\0",
    "\u{feff}",
    "\u{1f980}",
    "true",
];

fn pieces(rng: &mut Rng, most: usize) -> String {
    (0..rng.usize(..=most)).map(|_| rng.choice(PIECES).unwrap()).collect()
}

/// The keys and values of a whole file, most of which its format can hold.
fn whole(rng: &mut Rng, format: Format) -> Value {
    let mut tree = Value::Object(Vec::new());
    for name in ["a", "b"] {
        let last =
            format!("{name}{}", if rng.u8(..8) == 0 { pieces(rng, 2) } else { String::new() });
        let mut path = vec!["Main".to_owned(), last];
        if rng.bool() {
            path.insert(1, pieces(rng, 3));
        }
        if format == Format::Ini {
            path.drain(..path.len() - rng.usize(1..=2));
        }
        let items = if format == Format::Gitconfig { rng.usize(1..=2) } else { 1 };
        let mut items: Vec<_> = (0..items).map(|_| Value::String(pieces(rng, 3))).collect();
        let value = if items.len() == 1 { items.remove(0) } else { Value::Array(items) };
        if !matches!(look(&tree, &Path(path.clone())), Observation::Blocked(_)) {
            Change { path: Path(path), value: Some(value) }.apply(&mut tree);
        }
    }
    tree
}

/// `validate` only checks a file, so a problem that the write alone finds stops the next apply instead.
#[test]
fn a_whole_file_that_passes_the_check_is_written_and_git_reads_it_back() {
    let folder = tempfile::tempdir().unwrap();
    let file = folder.path().join("config");
    let mut written = 0;
    for case in 0..FILES {
        let tree = whole(&mut Rng::with_seed(case), Format::Ini);
        let (checked, made) = (check(Format::Ini, &tree), write_ini(&leaves(&tree)));
        assert_eq!(checked.is_ok(), made.is_ok(), "case {case}: {tree:?}: {checked:?}, {made:?}");
    }
    for case in 0..GIT_FILES {
        let tree = whole(&mut Rng::with_seed(case), Format::Gitconfig);
        let (checked, made) = (check(Format::Gitconfig, &tree), write_gitconfig(&leaves(&tree)));
        assert_eq!(checked.is_ok(), made.is_ok(), "case {case}: {tree:?}: {checked:?}, {made:?}");
        let Ok(text) = made else { continue };
        written += 1;
        std::fs::write(&file, &text).unwrap();
        let read =
            Command::new("git").args(["config", "--list", "-z", "--file"]).arg(&file).output();
        let read = String::from_utf8(read.unwrap().stdout).unwrap();
        let mut wanted = String::new();
        for Leaf { path, value } in leaves(&tree) {
            // Git writes the section and the name in lower case, and a subsection as it is.
            let last = path.0.len() - 1;
            let fold = |(at, key): (usize, &String)| {
                if at == 0 || at == last { key.to_lowercase() } else { key.clone() }
            };
            let name = path.0.iter().enumerate().map(fold).collect::<Vec<_>>().join(".");
            let items = if let Value::Array(items) = value { items } else { vec![value] };
            for item in items {
                let Value::String(item) = item else { unreachable!() };
                wanted += &format!("{name}\n{item}\0");
            }
        }
        let sorted = |list: &str| {
            let mut all: Vec<_> = list.split_terminator('\0').map(str::to_owned).collect();
            // Of two values of one name, the last one counts.
            all.sort_by_key(|one| one.split('\n').next().map(str::to_owned));
            all
        };
        assert_eq!(sorted(&read), sorted(&wanted), "case {case}: {text:?}");
    }
    assert!(written > GIT_FILES / 3, "git read only {written} files");
}
