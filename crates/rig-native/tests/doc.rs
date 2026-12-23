#![allow(clippy::unwrap_used)]

use std::collections::BTreeMap;
use std::fmt::Write as _;

use rig_domain::Observation;
use rig_native::doc::{
    Change, DocError, Format, Number, Path, Value, check, edit, from_json, from_typed, in_format,
    leaves, look, overlaps, parse, same_leaf, to_json, to_typed, write_gitconfig, write_ini,
};
use rig_oracle::{ask, repo_root};
use serde::Deserialize;
use serde_json::json;
use serde_json::value::RawValue;

const PACKAGE: &str = "./internal/doc";

struct File {
    format: Format,
    data: Vec<u8>,
    changes: Vec<Change>,
}

#[derive(Deserialize)]
struct Answer {
    error: String,
    tree: Option<Box<RawValue>>,
    numbers: Option<Vec<usize>>,
    json: Option<String>,
    edited: Option<String>,
    edit_error: String,
    looks: Option<Vec<Look>>,
    applied: Option<Vec<Option<Box<RawValue>>>>,
    checks: Option<BTreeMap<String, String>>,
    ini: Option<String>,
    gitconfig: Option<String>,
    leaves: Option<Vec<LeafAnswer>>,
    equal: bool,
}

#[derive(Deserialize)]
struct Look {
    value: Option<Box<RawValue>>,
    blocked: bool,
}

#[derive(Deserialize)]
struct LeafAnswer {
    path: Vec<String>,
    is: BTreeMap<String, Option<Box<RawValue>>>,
    overlaps: BTreeMap<String, Vec<bool>>,
    same_leaf: BTreeMap<String, Vec<bool>>,
}

/// A change in the Go tests. Without a value it is a removal.
#[derive(Deserialize)]
struct KnownChange {
    path: Vec<String>,
    value: Option<Box<RawValue>>,
}

fn hex(data: &[u8]) -> String {
    data.iter().fold(String::new(), |mut out, b| {
        write!(out, "{b:02x}").unwrap();
        out
    })
}

fn unhex(text: &str) -> Vec<u8> {
    text.as_bytes()
        .chunks(2)
        .map(|c| u8::from_str_radix(str::from_utf8(c).unwrap(), 16).unwrap())
        .collect()
}

fn answers(questions: &[serde_json::Value]) -> Vec<Answer> {
    let input = serde_json::to_vec(questions).unwrap();
    let out = ask(PACKAGE, "TestOracleDoc", &input);
    let answers: Vec<Answer> = out
        .split(|b| *b == b'\n')
        .filter(|l| !l.is_empty())
        .map(|l| serde_json::from_slice(l).unwrap())
        .collect();
    assert_eq!(answers.len(), questions.len());
    answers
}

fn typed(value: Option<&Value>) -> Option<String> {
    value.map(to_typed)
}

fn raw(value: Option<&RawValue>) -> Option<String> {
    value.map(|raw| raw.get().into())
}

fn offsets(value: &Value, out: &mut Vec<usize>) {
    match value {
        Value::Integer(number) | Value::Float(number) => out.push(number.offset),
        Value::Array(items) => items.iter().for_each(|item| offsets(item, out)),
        Value::Object(members) => members.iter().for_each(|(_, value)| offsets(value, out)),
        Value::String(_) | Value::Bytes(_) | Value::Bool(_) | Value::Null | Value::Datetime(_) => {}
    }
}

/// Numbers from a seed, so a failure happens again.
struct Random(u64);

impl Random {
    fn below(&mut self, n: usize) -> usize {
        self.0 ^= self.0 << 13;
        self.0 ^= self.0 >> 7;
        self.0 ^= self.0 << 17;
        usize::try_from(self.0 >> 33).unwrap() % n
    }

    fn one_in(&mut self, n: usize) -> bool {
        self.below(n) == 0
    }

    fn pick<'a>(&mut self, of: &[&'a str]) -> &'a str {
        of[self.below(of.len())]
    }
}

const TOML_KEYS: &[&str] = &[
    "a",
    "b",
    "c",
    "d",
    "key",
    "x-1",
    "_y",
    "12",
    "\"q k\"",
    "'l.k'",
    "\"\\u0061\"",
    "\"\"",
    "\"é\"",
    "\"h#h\"",
    "'\"'",
    "\"b\\\\s\\t\"",
    "é",
    "true",
    "1979-05-27",
];

const TOML_SCALARS: &[&str] = &[
    "1",
    "-17",
    "+5",
    "0x1F",
    "0o17",
    "0b101",
    "1_000",
    "9223372036854775807",
    "-9223372036854775808",
    "9223372036854775808",
    "0xFFFFFFFFFFFFFFFF",
    "007",
    "-0",
    "1.5",
    "-0.0",
    "6.02e23",
    "1e5",
    "1_0.2_5",
    "1e999",
    "inf",
    "-inf",
    "+nan",
    "nan",
    "1.",
    ".5",
    "true",
    "false",
    "1979-05-27",
    "1979-05-27T07:32:00Z",
    "1979-05-27 07:32:00.123456789012+01:30",
    "07:32:00",
    "07:32",
    "1979-05-27t07:32z",
    "1979-02-30",
    "2000-02-29",
    "1979-05-27T07:32:60Z",
    "1979-05-27T24:00:00",
    "\"\"",
    "\"text\"",
    "\"é \u{1f600} #no\"",
    "\"esc \\\" \\\\ \\n \\u00e9 \\x41 \\e\"",
    "\"\\ud800\"",
    "\"\\q\"",
    "'lit \\ # \"'",
    "''",
    "\"\"\"\nmulti\n  # not a comment\n\\\n   end\"\"\"",
    "'''raw\nx = 1\n[y]\n'''",
    "\"\"\"\"q\"\" \"\"\"\"\"",
    "\"open",
    "",
];

fn toml_space(r: &mut Random) -> &'static str {
    r.pick(&["", "", "", " ", " ", "\t", "  "])
}

fn toml_key(r: &mut Random, longest: usize) -> String {
    let mut key = r.pick(TOML_KEYS).to_string();
    for _ in 0..r.below(longest) {
        let dot = format!("{}.{}", r.pick(&["", "", " "]), r.pick(&["", "", " "]));
        key = format!("{key}{dot}{}", r.pick(TOML_KEYS));
    }
    key
}

fn toml_value(r: &mut Random, depth: usize) -> String {
    let gap = |r: &mut Random| match r.below(12) {
        0 => "\n".into(),
        1 => format!(" # {}\n  ", r.pick(&["in", "], }", "é", ""])),
        _ => toml_space(r).to_string(),
    };
    let kind = if depth == 0 { 9 } else { r.below(9) };
    if kind > 2 {
        let known = if r.one_in(3) { TOML_SCALARS.len() } else { 10 };
        return r.pick(&TOML_SCALARS[..known]).replace("9223372036854775808", "3");
    }
    let mut parts = String::new();
    let count = r.below(4);
    for i in 0..count {
        let comma = if i + 1 < count || r.one_in(4) { "," } else { "" };
        let item = toml_value(r, depth - 1);
        let (before, after) = (gap(r), gap(r));
        if kind == 0 {
            let equals = format!("{}={}", toml_space(r), toml_space(r));
            write!(parts, "{before}{}{equals}{item}{after}{comma}", toml_key(r, 2)).unwrap();
        } else {
            write!(parts, "{before}{item}{after}{comma}").unwrap();
        }
    }
    let end = gap(r);
    if kind == 0 { format!("{{{parts}{end}}}") } else { format!("[{parts}{end}]") }
}

fn toml_file(r: &mut Random) -> Vec<u8> {
    let mut out = String::new();
    for _ in 0..r.below(9) {
        let indent = r.pick(&["", "", "", "", "  ", "\t"]);
        let comment = r.pick(&["", "", "", " # why", "#", "\t# é [x] = 'y'  "]);
        let space = toml_space(r);
        match r.below(12) {
            0 | 1 => out.push_str(r.pick(&["", "", "  ", "\t"])),
            2 | 3 => write!(out, "{indent}# {}", r.pick(&["about", "a = 1", "[a]", "é"])).unwrap(),
            4 | 5 => write!(out, "{indent}[{space}{}{space}]{comment}", toml_key(r, 3)).unwrap(),
            6 => write!(out, "{indent}[[{space}{}{space}]]{comment}", toml_key(r, 3)).unwrap(),
            _ => {
                let key = toml_key(r, 3);
                let (a, b) = (toml_space(r), toml_space(r));
                write!(out, "{indent}{key}{a}={b}{}{comment}", toml_value(r, 3)).unwrap();
            }
        }
        out.push('\n');
    }
    finish_file(r, out)
}

/// Gives a file its line endings, and sometimes a byte order mark, no last line break or damage.
fn finish_file(r: &mut Random, mut text: String) -> Vec<u8> {
    match r.below(5) {
        0 => text = text.replace('\n', "\r\n"),
        1 if r.one_in(3) => text = text.replacen('\n', "\r\n", 1),
        _ => {}
    }
    if r.one_in(4) {
        text = text.trim_end().into();
    }
    let mut data = text.into_bytes();
    if r.one_in(12) {
        data.splice(0..0, *b"\xef\xbb\xbf");
    }
    if r.one_in(12) && !data.is_empty() {
        let at = r.below(data.len());
        match r.below(3) {
            0 => data[at] = [b'\r', 0, 0xff, 0xc3, b'"', b'=', b'[', 0x7f][r.below(8)],
            1 => drop(data.remove(at)),
            _ => data.truncate(at),
        }
    }
    data
}

const JSON_KEYS: &[&str] = &[
    "a",
    "b",
    "user",
    "User",
    "name",
    "NAME",
    "core",
    "a.b",
    "a=b",
    "x[]",
    "[odd",
    "k#",
    "",
    "é",
    "__proto__",
    "s]",
    "with space",
    " p ",
    "q\\\"q",
    "b\\\\s",
    "\\n",
    "1x",
    "sub-1",
    "<&>",
    "'q'",
];

const JSON_SCALARS: &[&str] = &[
    "1",
    "-0",
    "12345678901234567890123",
    "1.50",
    "1e5",
    "-2.5E-3",
    "1e999",
    "true",
    "false",
    "null",
    "\"\"",
    "\"text\"",
    "\"a;b\"",
    "\"a#b\"",
    "\" p \"",
    "\"\\\"q\\\"\"",
    "\"'s'\"",
    "\"'\"",
    "\"\\\"\"",
    "\"\\\"\\\\ud800\\\"\"",
    "\"C:\\\\dir\\\\\\\\x\\\\;y\"",
    "\"end\\\\\"",
    "\"<é & \u{1f600}>\"",
    "\"\\u2028\\ufeff\"",
    "\"\\u0000\"",
    "\"\\u0008\\f\\u001f\\u007f\"",
    "\"l1\\nl2\\tx\\r\"",
    "\"\\/\\u00e9\\ud83d\\ude00\"",
    "\"~/.ssh\"",
    "01",
    "+1",
    "1.",
    "nul",
    "\"\\ud800\"",
    "\"\\x\"",
    "\"tab\tin\"",
    "",
];

fn json_text(r: &mut Random, depth: usize, top: bool) -> String {
    let space = |r: &mut Random| r.pick(&["", "", "", " ", "\n", "\t", "\r\n  "]);
    let kind = if top {
        0
    } else if depth == 0 {
        9
    } else {
        r.below(7)
    };
    if kind > 2 {
        let known = JSON_SCALARS.len() - if r.one_in(20) { 0 } else { 8 };
        return r.pick(&JSON_SCALARS[..known]).into();
    }
    let mut parts = Vec::new();
    let mut names = Vec::new();
    for _ in 0..r.below(5) {
        let item = json_text(r, depth - 1, false);
        let name = r.pick(JSON_KEYS);
        if kind < 2 && names.contains(&name) && !r.one_in(20) {
            continue;
        }
        names.push(name);
        let key = if kind < 2 { format!("\"{name}\"{}:", space(r)) } else { String::new() };
        parts.push(format!("{}{key}{}{item}{}", space(r), space(r), space(r)));
    }
    let end = if r.one_in(60) { "," } else { "" };
    let (open, close) = if kind < 2 { ("{", "}") } else { ("[", "]") };
    format!("{open}{}{end}{close}", parts.join(","))
}

/// An object of sections, most of which a git config file can hold.
fn git_text(r: &mut Random) -> String {
    let mut sections = Vec::new();
    for name in ["user", "core", "url", "sub-1", "a_b", "1x"] {
        if r.one_in(if name.contains(['_', '1']) { 9 } else { 2 }) {
            let value = |r: &mut Random| r.pick(&JSON_SCALARS[..JSON_SCALARS.len() - 8]);
            let (first, second, third) = (value(r), value(r), value(r));
            let variable = r.pick(&["name", "Name", "x-1", "x-1", "1x"]);
            let below = r.pick(&["Sub.é", "q\\\"q", "b\\\\", "s]", ""]);
            let list = format!("[{}]", [first, second][..r.below(3)].join(","));
            sections.push(format!(
                "\"{name}\":{{\"{variable}\":{first},\"NAMES\":{list},\"{below}\":{{\"v\":{third}}}}}"
            ));
        }
    }
    format!("{{{}}}", sections.join(","))
}

fn text(text: &str) -> Value {
    Value::String(text.into())
}

fn changed_value(r: &mut Random) -> Value {
    let int = |n: &str| Value::Integer(Number::from(n));
    match r.below(12) {
        0..=2 => int("5"),
        3 => text("a \"b\" \\ \n\r\t\u{1} é \u{7f}"),
        4 => int("0x10"),
        5 => Value::Float("1_0.5".into()),
        6 => Value::Datetime("1979-05-27".into()),
        7 => Value::Array(vec![]),
        8 => Value::Array(vec![
            Value::Object(vec![
                ("k y".into(), Value::Bool(true)),
                ("n".into(), Value::Object(vec![])),
            ]),
            Value::Array(vec![int("1"), text("two")]),
        ]),
        9 if r.one_in(3) => Value::Null,
        10 if r.one_in(3) => Value::Object(vec![]),
        11 if r.one_in(3) => int("99999999999999999999"),
        _ => text("new"),
    }
}

/// Changes at the leaves and objects of a tree, beside them and below them.
fn changes(r: &mut Random, tree: &Value) -> Vec<Change> {
    fn paths(value: &Value, at: &Path, out: &mut Vec<Path>) {
        let Value::Object(members) = value else { return };
        for (key, value) in members {
            let mut path = at.clone();
            path.0.push(key.clone());
            out.push(path.clone());
            paths(value, &path, out);
        }
    }
    let mut known = vec![Path::default()];
    paths(tree, &Path::default(), &mut known);
    let most = if r.one_in(2) { 1 } else { 5 };
    let count = 1 + r.below(most);
    (0..count)
        .map(|_| {
            let mut path = known[r.below(known.len())].clone();
            if r.one_in(3) || path.0.is_empty() && !r.one_in(30) {
                for _ in 0..=r.below(2) {
                    path.0.push(r.pick(&["new", "a", "b", "q k", "é", ""]).into());
                }
            }
            let value = (!r.one_in(3)).then(|| changed_value(r));
            Change { path, value }
        })
        .collect()
}

/// The files of the Go tests with their changes, and shapes that were wrong once.
fn known_files(r: &mut Random) -> Vec<File> {
    let mut out = Vec::new();
    for (format, name) in [(Format::Json, "json"), (Format::Toml, "toml")] {
        let folder = repo_root().join("internal/doc/testdata").join(name);
        for entry in std::fs::read_dir(folder).unwrap() {
            let path = entry.unwrap().path();
            let file = path.file_name().unwrap().to_str().unwrap();
            let Some(case) = file.strip_suffix(&format!(".in.{name}")) else { continue };
            let listed =
                std::fs::read(path.with_file_name(format!("{case}.changes.json"))).unwrap();
            let listed: Vec<KnownChange> = serde_json::from_slice(&listed).unwrap();
            let change = |c: KnownChange| Change {
                path: Path(c.path),
                value: c.value.map(|raw| from_json(raw.get().as_bytes()).unwrap()),
            };
            let data = std::fs::read(&path).unwrap();
            out.push(File { format, data, changes: listed.into_iter().map(change).collect() });
        }
    }
    let toml = [
        "[[rules]]\nname = \"a\"\n[rules.sub]\nk = 1\n[[rules]]\nname = \"b\"\n[other]\nx = 1\n",
        "x = 1\n[[a.b]]\nc = 1\n[a]\nd = 2\n",
        "a = 0x10 # hex\r\n[t]\r\nb = 1979-05-27\r\nc = { d = 1.5, e = true }\r\n",
        "top = 1\n\n[[rules]]\nname = \"a\" # first\n\n[rules.sub]\nk = 1\n\n# about b\n[[rules]]\nname = \"b\"\n\n# about other\n[other]\nx = 1\n",
        "a = 1\n[\"\"]\nb = 2\n",
        "[a.b.c]\nx = 1\n[z]\n[a]\ny = 1\n[a.d]\nq.r.s = 1\nq.t = 2\n",
        "# file\n\n# about t\n[t] # keep\n  k = 1\n# end\n",
        "[x.y.z]\nk = 1\n[x]\ny.q = 1\n",
        "[t]\na.b = 1\n[t.a.c]\nd = 1\n",
        "a.b = 1\n[a]\nc = 1\n",
        "a = { b = { c = 1 }, d.e = 2 }\n[t]\nk = 1",
        "[x] # keep  \r\n",
        "[t]\na = \"\"\"\n# x\"\"\"\n[u]\nb = 1\n",
        "a = 1\nt = { k =\n  1 }\n",
        "a = 1\nt = { k # c\n = 1 }\n",
        "a = 1\nt = [{ b.k = # c\n 1 }]\n",
        "t = { # c\n a.b = { c = 1 }, # c\n a.d = [\n1], }\n",
        "\u{feff}\u{feff}a = 1\n",
    ];
    for file in toml {
        for _ in 0..40 {
            let data = file.as_bytes().to_vec();
            let changes = parse(Format::Toml, &data).map_or(vec![], |tree| changes(r, &tree));
            out.push(File { format: Format::Toml, data, changes });
        }
    }
    for data in
        ["", " \r\n", "{\r\n\"a\": [1]\r\n}", "[1]", "3", "{} {}", "{\"a\":1,\"\\u0061\":2}"]
    {
        for _ in 0..5 {
            let data = data.as_bytes().to_vec();
            let tree = parse(Format::Json, &data).unwrap_or(Value::Object(vec![]));
            out.push(File { format: Format::Json, changes: changes(r, &tree), data });
        }
    }
    out
}

#[test]
fn an_edit_takes_one_byte_order_mark_and_leaves_a_second_to_the_parser() {
    for (format, text) in [(Format::Toml, "a = 1\n"), (Format::Json, "{\n  \"a\": 1\n}\n")] {
        let marked = |marks: usize| ("\u{feff}".repeat(marks) + text).into_bytes();
        assert_eq!(edit(format, &marked(1), &[]).unwrap(), marked(1));
        assert!(edit(format, &marked(2), &[]).is_err(), "{format}");
    }
}

/// Reads and edits files as Go does, down to each byte.
#[test]
fn files_match_go() {
    let mut r = Random(0x9e37_79b9_7f4a_7c15);
    let mut files = known_files(&mut r);
    for i in 0..9000 {
        let (format, data) = if i % 4 == 0 {
            let text = json_text(&mut r, 3, true) + r.pick(&["", "\n"]);
            (Format::Json, finish_file(&mut r, text))
        } else {
            (Format::Toml, toml_file(&mut r))
        };
        let changes = parse(format, &data).map_or(vec![], |tree| changes(&mut r, &tree));
        files.push(File { format, data, changes });
    }
    let questions: Vec<_> = files
        .iter()
        .map(|file| {
            let change = |c: &Change| {
                let value = c.value.as_ref().map(|v| RawValue::from_string(to_typed(v)).unwrap());
                json!({"path": c.path.0, "value": value})
            };
            let changes: Vec<_> = file.changes.iter().map(change).collect();
            json!({"format": file.format.to_string(), "data": hex(&file.data), "changes": changes})
        })
        .collect();
    let mut wrong = Vec::new();
    let (mut parsed, mut written) = (0, 0);
    for (file, go) in files.iter().zip(answers(&questions)) {
        parsed += usize::from(go.tree.is_some());
        written += usize::from(go.edited.as_ref().is_some_and(|out| *out != hex(&file.data)));
        if let Err(difference) = compare_file(file, &go) {
            wrong.push(format!(
                "{} {:?}\n  changes {:?}\n  {difference}",
                file.format,
                String::from_utf8_lossy(&file.data),
                file.changes
            ));
        }
    }
    assert!(
        wrong.is_empty(),
        "{} of {} differ:\n{}",
        wrong.len(),
        files.len(),
        wrong[..wrong.len().min(12)].join("\n")
    );
    println!("{} files, {parsed} parse, {written} changed", files.len());
    assert!(parsed > files.len() / 3 && written > files.len() / 5, "{parsed} {written}");
}

fn same<T: PartialEq + std::fmt::Debug>(what: &str, rust: T, go: T) -> Result<(), String> {
    if rust == go { Ok(()) } else { Err(format!("{what}\n    rust {rust:?}\n    go   {go:?}")) }
}

fn compare_file(file: &File, go: &Answer) -> Result<(), String> {
    let tree = match (parse(file.format, &file.data), &go.tree) {
        (Err(_), None) => return Ok(()),
        (Err(error), Some(_)) => return Err(format!("rust: {error}")),
        (Ok(_), None) => return Err(format!("go: {}", go.error)),
        (Ok(tree), Some(_)) => tree,
    };
    compare_tree(&tree, go)?;
    let mut applied = tree.clone();
    for (i, change) in file.changes.iter().enumerate() {
        let (value, blocked) = match look(&tree, &change.path) {
            Observation::Vacant => (None, false),
            Observation::Present(value) => (Some(value), false),
            Observation::Blocked(value) => (value, true),
        };
        let go_look = &go.looks.as_ref().unwrap()[i];
        same(
            "look",
            (typed(value.as_ref()), blocked),
            (raw(go_look.value.as_deref()), go_look.blocked),
        )?;
        change.apply(&mut applied);
        let go_applied = go.applied.as_ref().unwrap()[i].as_deref();
        same("apply", typed(Some(&applied)), raw(go_applied))?;
    }
    match (edit(file.format, &file.data, &file.changes), &go.edited) {
        (Err(_), None) => Ok(()),
        (Err(error), Some(_)) => Err(format!("edit, rust: {error}")),
        (Ok(_), None) => Err(format!("edit, go: {}", go.edit_error)),
        (Ok(rust), Some(go)) => {
            let show = |data: &[u8]| String::from_utf8_lossy(data).into_owned();
            same("edit", show(&rust), show(&unhex(go)))
        }
    }
}

fn compare_tree(tree: &Value, go: &Answer) -> Result<(), String> {
    same("tree", typed(Some(tree)), raw(go.tree.as_deref()))?;
    same("json", to_json(tree).ok(), go.json.clone())?;
    let mut numbers = Vec::new();
    offsets(tree, &mut numbers);
    same("numbers", numbers, go.numbers.clone().unwrap_or_default())?;
    let again = from_typed(to_typed(tree).as_bytes()).map_err(|e| e.to_string())?;
    same("typed again", to_typed(&again), to_typed(tree))
}

/// `text` with the members of each object in another order, and now and then a name changed.
fn other_order(r: &mut Random, text: &str) -> String {
    fn shuffle(r: &mut Random, value: &mut Value) {
        match value {
            Value::Object(members) => {
                for last in (1..members.len()).rev() {
                    members.swap(last, r.below(last + 1));
                }
                members.iter_mut().for_each(|(_, value)| shuffle(r, value));
            }
            Value::Array(items) => items.iter_mut().for_each(|item| shuffle(r, item)),
            Value::String(_)
            | Value::Bytes(_)
            | Value::Integer(_)
            | Value::Float(_)
            | Value::Bool(_)
            | Value::Null
            | Value::Datetime(_) => {}
        }
    }
    let Ok(mut tree) = from_json(text.as_bytes()) else { return text.into() };
    shuffle(r, &mut tree);
    let other = to_json(&tree).unwrap();
    if r.one_in(3) { other.replace("\"a\"", "\"b\"") } else { other }
}

/// Whether a file still holds what a record says is this equality.
#[test]
fn equality_matches_go() {
    let int = |text: &str| Value::Integer(text.into());
    let float = |text: &str| Value::Float(text.into());
    let object = |keys: [&str; 2]| {
        Value::Array(vec![Value::Object(keys.map(|key| (key.into(), text(key))).into())])
    };
    let pairs = [
        (object(["a", "b"]), object(["b", "a"])),
        (object(["a", "b"]), object(["a", "c"])),
        (float("1_0.5"), float("10.5")),
        (float("1.0"), float("1.00")),
        (int("0x10"), int("16")),
        (int("+1_6"), int("0b10000")),
        (int("1"), float("1")),
        (Value::Datetime("1979-05-27".into()), text("1979-05-27")),
    ];
    let typed: Vec<_> = pairs
        .iter()
        .map(|(a, b)| [a, b].map(|value| RawValue::from_string(to_typed(value)).unwrap()))
        .collect();
    let go = ask(PACKAGE, "TestOracleEqual", &serde_json::to_vec(&typed).unwrap());
    let rust: Vec<_> = pairs.iter().map(|(a, b)| a == b).collect();
    assert_eq!(rust, serde_json::from_slice::<Vec<bool>>(&go).unwrap());
    assert_eq!(rust, [true, false, true, false, true, true, false, false]);
}

/// Checks desired values and writes INI and gitconfig as Go does.
#[test]
fn desired_values_match_go() {
    let mut r = Random(0x2545_f491_4f6c_dd1d);
    let mut texts: Vec<String> = [
        r#"{"user":{"name":"Me \"Q\" N"},"core":{"autocrlf":false,"pager":" s ","empty":"","path":"C:\\a\tb\nc"},"credential":{"helper":["","gh auth"],"none":[],"one":[1],"nested":[[1]]},"url":{"git@E.com:":{"insteadOf":"https://e/"}}}"#,
        r#"{"a=b":{"k":"v"},"//r/:_authToken":"tok;en","fund":false,"[odd":"x","s":{"n":1,"padded":" p "},"bom":"\ufeffv"}"#,
        r#"{"a":[{"b":null}],"c":9223372036854775808}"#,
        r#"{"a":9223372036854775807,"b":-9223372036854775808}"#,
        "[1, 2]",
        "\"text\"",
        "{\"a\": 1} x",
        "",
    ]
    .map(String::from)
    .into();
    for _ in 0..2000 {
        texts.push(json_text(&mut r, 3, true));
        texts.push(git_text(&mut r));
    }
    let others: Vec<_> = texts.iter().map(|text| other_order(&mut r, text)).collect();
    let questions: Vec<_> = texts
        .iter()
        .zip(&others)
        .map(|(text, other)| json!({"data": hex(text.as_bytes()), "other": other}))
        .collect();
    let mut wrong = Vec::new();
    let (mut ini, mut git) = (0, 0);
    for ((text, other), go) in texts.iter().zip(&others).zip(answers(&questions)) {
        ini += usize::from(go.ini.as_ref().is_some_and(|out| !out.is_empty()));
        git += usize::from(go.gitconfig.as_ref().is_some_and(|out| !out.is_empty()));
        if let Err(difference) = compare_desired(text, other, &go) {
            wrong.push(format!("{text:?}\n  {difference}"));
        }
    }
    assert!(
        wrong.is_empty(),
        "{} of {} differ:\n{}",
        wrong.len(),
        texts.len(),
        wrong[..wrong.len().min(12)].join("\n")
    );
    println!("{} values, {ini} written as INI, {git} as gitconfig", texts.len());
    assert!(ini > 100 && git > 100, "{ini} {git}");
}

fn compare_desired(text: &str, other: &str, go: &Answer) -> Result<(), String> {
    let tree = match (from_json(text.as_bytes()), &go.tree) {
        (Err(_), None) => return Ok(()),
        (Err(error), Some(_)) => return Err(format!("rust: {error}")),
        (Ok(_), None) => return Err(format!("go: {}", go.error)),
        (Ok(tree), Some(_)) => tree,
    };
    compare_tree(&tree, go)?;
    same("equal", from_json(other.as_bytes()).is_ok_and(|other| tree == other), go.equal)?;
    for format in [Format::Json, Format::Toml, Format::Ini, Format::Gitconfig] {
        let go = go.checks.as_ref().unwrap().get(&format.to_string());
        match (check(format, &tree), go) {
            (Ok(()), None) => {}
            (Err(DocError::Leaf { path, problem }), Some(go))
                if go.starts_with(&path.to_string()) && go.ends_with(&problem.to_string()) => {}
            (Err(DocError::NotObject), Some(go)) if *go == DocError::NotObject.to_string() => {}
            (rust, go) => {
                return Err(format!("check {format}\n    rust {rust:?}\n    go   {go:?}"));
            }
        }
    }
    let leaves = leaves(&tree);
    same("ini", write_ini(&leaves).ok(), go.ini.clone())?;
    same("gitconfig", write_gitconfig(&leaves).ok(), go.gitconfig.clone())?;
    let go_leaves = go.leaves.as_deref().unwrap_or_default();
    same("leaves", leaves.len(), go_leaves.len())?;
    for (leaf, go) in leaves.iter().zip(go_leaves) {
        same("leaf", &leaf.path.0, &go.path)?;
        for format in [Format::Json, Format::Ini, Format::Gitconfig] {
            let name = format.to_string();
            let is = in_format(format, leaf.value.clone());
            same("in_format", typed(is.as_ref()), raw(go.is[&name].as_deref()))?;
            let each = |with: fn(Format, &Path, &Path) -> bool| {
                leaves.iter().map(|other| with(format, &leaf.path, &other.path)).collect::<Vec<_>>()
            };
            same("overlaps", each(overlaps), go.overlaps[&name].clone())?;
            same("same_leaf", each(same_leaf), go.same_leaf[&name].clone())?;
        }
    }
    Ok(())
}

/// A file kept whole can hold any bytes, and its record gives back each of them.
#[test]
fn typed_bytes_match_go() {
    let mut r = Random(7);
    let mut texts = vec![vec![], b"plain".to_vec(), vec![0xff], "<é&\u{2028}\u{7f}\u{8}>".into()];
    for _ in 0..300 {
        texts.push((0..r.below(9)).map(|_| u8::try_from(r.below(256)).unwrap()).collect());
    }
    let input: String = texts.iter().map(|text| hex(text) + "\n").collect();
    let out = String::from_utf8(ask(PACKAGE, "TestOracleBytes", input.as_bytes())).unwrap();
    let rust: String = texts.iter().map(|b| to_typed(&Value::text(b.clone())) + "\n").collect();
    assert_eq!(rust, out);
    for (text, line) in texts.iter().zip(out.lines()) {
        assert_eq!(from_typed(line.as_bytes()).unwrap(), Value::text(text.clone()));
    }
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
