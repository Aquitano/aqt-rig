//! What Go's YAML library accepts has the same values here, and no file ends the process.
#![allow(clippy::unwrap_used, clippy::panic, reason = "a test")]

use base64::Engine;
use base64::prelude::BASE64_STANDARD;
use rig_yaml::{EventData, ScalarStyle, SyntaxError, documents};
use serde::Deserialize;

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
struct Node {
    kind: String,
    line: usize,
    column: usize,
    anchor: String,
    tag: String,
    text: String,
}

#[derive(Deserialize)]
struct Answer {
    nodes: Option<Vec<Node>>,
    error: String,
    line: u32,
}

fn ask(files: &[Vec<u8>]) -> Vec<Answer> {
    let files: Vec<_> = files.iter().map(|file| BASE64_STANDARD.encode(file)).collect();
    let input = serde_json::to_vec(&files).unwrap();
    let answers = rig_oracle::ask("./internal/rigdata", "TestOracleYAML", &input);
    let answers: Vec<Answer> = serde_json::from_slice(&answers).unwrap();
    assert_eq!(answers.len(), files.len());
    answers
}

/// The nodes of every document, or what does not parse.
fn read(file: &[u8]) -> Result<Vec<Node>, SyntaxError> {
    let lines = file.iter().filter(|byte| b"\r\n".contains(byte)).count() + 1;
    let mut nodes = Vec::new();
    for document in documents(file) {
        let document = document.inspect_err(|error| {
            assert!((1..=lines + 1).contains(&(error.line as usize)), "{error}: {file:?}");
        })?;
        nodes.push(Node { kind: "document".into(), ..Node::default() });
        nodes.extend(document.events.into_iter().map(|event| {
            let (kind, text) = match event.data {
                EventData::Alias(name) => ("alias", name),
                EventData::Scalar { text, style } => match style {
                    ScalarStyle::Plain => ("plain", text),
                    ScalarStyle::SingleQuoted => ("single", text),
                    ScalarStyle::DoubleQuoted => ("double", text),
                    ScalarStyle::Literal => ("literal", text),
                    ScalarStyle::Folded => ("folded", text),
                },
                EventData::ListStart { flow: true } => ("flow list", String::new()),
                EventData::ListStart { flow: false } => ("block list", String::new()),
                EventData::MappingStart { flow: true } => ("flow mapping", String::new()),
                EventData::MappingStart { flow: false } => ("block mapping", String::new()),
                EventData::ListEnd | EventData::MappingEnd => {
                    return Node { kind: "end".into(), ..Node::default() };
                }
            };
            Node {
                kind: kind.into(),
                line: event.line as usize,
                column: event.column + 1,
                anchor: event.anchor.unwrap_or_default(),
                tag: event.tag.unwrap_or_default().replace("tag:yaml.org,2002:", "!!"),
                text,
            }
        }));
    }
    Ok(nodes)
}

/// Leaves out the places nobody uses, where the libraries differ: those of a document, of the start of a
/// list and of a value that is left out.
fn settled(mut nodes: Vec<Node>) -> Vec<Node> {
    for node in &mut nodes {
        if node.kind == "document" || node.kind == "plain" && node.text.is_empty() {
            (node.line, node.column) = (0, 0);
        }
        if node.kind == "block list" {
            node.column = 0;
        }
    }
    nodes
}

/// A tab after a dash or around a block text, and a `#` in a tag.
fn known_to_be_read_only_here(file: &str) -> bool {
    file.contains('\t') || file.contains("!t#")
}

/// A comment too far left in a block text or behind a longer blank line, and a block text whose `|` is
/// on a line of its own at the edge.
fn known_to_be_refused_only_here(file: &str, message: &str) -> bool {
    message == "wrongly indented line in block scalar" || file.contains("\n|\n")
}

/// Go finds these later than where they are, such as a quote that nothing closes at the end of the file.
fn known_to_name_another_line(message: &str) -> bool {
    [
        "comment intercepting the multiline text",
        "simple key expected ",
        "unclosed bracket ",
        "unclosed quote",
        "while scanning a plain scalar, found a tab",
        "while scanning a quoted scalar, found unexpected document indicator",
    ]
    .iter()
    .any(|start| message.starts_with(start))
}

/// `SplitMix64`.
struct Random(u64);

impl Random {
    fn next(&mut self) -> u64 {
        self.0 = self.0.wrapping_add(0x9e37_79b9_7f4a_7c15);
        let mixed = (self.0 ^ (self.0 >> 30)).wrapping_mul(0xbf58_476d_1ce4_e5b9);
        let mixed = (mixed ^ (mixed >> 27)).wrapping_mul(0x94d0_49bb_1331_11eb);
        mixed ^ (mixed >> 31)
    }

    fn below(&mut self, limit: usize) -> usize {
        usize::try_from(self.next() % limit as u64).unwrap()
    }

    fn pick<'a>(&mut self, from: &[&'a str]) -> &'a str {
        from[self.below(from.len())]
    }
}

/// Writes a list or a mapping, mostly right, with every kind of value.
fn write_block(random: &mut Random, out: &mut String, indent: usize, depth: usize) {
    let pad = " ".repeat(indent);
    let is_list = random.below(3) == 0;
    for at in 0..=random.below(3) {
        if random.below(8) == 0 {
            out.push_str(random.pick(&["\n", "\t\n", "  \t\n", "# c\n", "\t# c\n", "   # c\n"]));
        }
        out.push_str(&pad);
        if is_list {
            out.push_str(random.pick(&["- ", "- ", "-  ", "-\t"]));
        } else {
            let (before, after) =
                [("k", ""), ("'k", "'"), ("\"k", "\""), ("&a k", ""), ("!t k", "")]
                    [random.below(5)];
            out.push_str(&format!("{before}{at}{after}"));
            out.push_str(random.pick(&[": ", ": ", ":\t", ":  ", " : "]));
        }
        let properties = random.pick(&["", "", "", "&a ", "!t ", "!!str ", "&b !t ", "!e!x "]);
        match random.below(if depth > 3 { 8 } else { 11 }) {
            0..=2 => {
                out.push_str(properties);
                out.push_str(random.pick(&[
                    "v",
                    "1",
                    "~",
                    "v w",
                    "x#y",
                    "x: y",
                    "a:b",
                    "'s'",
                    "'it''s'",
                    "\"\\x41\\u00e4\\n\"",
                    "",
                    "*a",
                    "v # c",
                    "v\t# c",
                    "[a, b]",
                    "{a: 1, b: [c]}",
                    "[]",
                    "{}",
                    "[a: 1, ? b]",
                    "{a, b: }",
                    "[a,\n  b]",
                    "{a: 1,\n    b: 2\n  }",
                    " -",
                    "- a",
                    "-1",
                    ":x",
                    "a, b",
                    "a]",
                    "%x",
                    "!",
                    "\"\\q\"",
                    "<<",
                    "{<<: *a}",
                    "\u{e9} \u{1f600}",
                    "[!t,b]",
                ]));
                out.push('\n');
            }
            3 => {
                let quote = random.pick(&["", "'", "\""]);
                out.push_str(&format!("{properties}{quote}v"));
                for _ in 0..=random.below(3) {
                    out.push_str(random.pick(&["\n", "\n\n", "\n\t", "\r\n"]));
                    out.push_str(&format!("{pad}  "));
                    out.push_str(random.pick(&["w", "w # c", "w\t", "x: y", "\\"]));
                }
                out.push_str(&format!("{quote}\n"));
            }
            4..=7 => {
                out.push_str(properties);
                out.push_str(random.pick(&["|", ">"]));
                out.push_str(random.pick(&["", "", "-", "+", "2", "1-", "-2", "3"]));
                out.push_str(random.pick(&["\n", "\n", " # c\n", " \n", "\t\n", "\r\n"]));
                for _ in 0..random.below(5) {
                    out.push_str(random.pick(&["", "  ", "   ", "  ", "\t"]));
                    out.push_str(&pad);
                    out.push_str(random.pick(&["t", "", "t u", "\t", "# n", "- x", " t", "t "]));
                    out.push_str(random.pick(&["\n", "\n", "\r\n", "\n\n"]));
                }
            }
            8..=9 => {
                out.push_str(&format!("{}\n", properties.trim_end()));
                let deeper = if random.below(6) == 0 { 0 } else { 1 + random.below(4) };
                write_block(random, out, indent + deeper, depth + 1);
            }
            _ => {
                let mut inner = String::new();
                write_block(random, &mut inner, indent + 2, depth + 1);
                out.push_str(inner.trim_start_matches(' '));
            }
        }
    }
}

fn built(random: &mut Random) -> String {
    let mut out = String::from(random.pick(&[
        "",
        "",
        "",
        "---\n",
        "\u{feff}",
        "# c\n",
        "\n",
        "...\n",
        "%YAML 1.1\n---\n",
        "%YAML 1.2\n---\n",
        "%TAG !e! tag:e,2000:\n---\n",
    ]));
    write_block(random, &mut out, 0, 0);
    out.push_str(random.pick(&["", "", "", "", "---\nx: 1\n", "...\n", "...\n---\ny", "--- z\n"]));
    if random.below(3) == 0 { out.trim_end_matches('\n').into() } else { out }
}

/// The parser here ignores a directive it does not know, so the test changes no letter of these.
const DIRECTIVES: &str = "%YAML 1.1\n%TAG !e! tag:e,2000:\n---\n";

/// Files of this repo, and one with everything they lack.
fn real() -> Vec<String> {
    let root = rig_oracle::repo_root();
    let mut files: Vec<_> = [
        ".github/workflows/check.yml",
        ".github/workflows/release.yml",
        "examples/config-repo/rig.yaml",
        ".golangci.yml",
        "hub/compose.yaml",
    ]
    .map(|file| std::fs::read_to_string(root.join(file)).unwrap())
    .into();
    files.push(DIRECTIVES.to_owned() + "- !e!x a\n- &x |\n  b\n\n  c\n- >-\n  d\n  e\n- \"x\\ty\\u00e4\\\n  z\"\n- {<<: *x, e: [1, !t 2]}\n...\n---\n? k\n: 'it''s'\n");
    files
}

#[test]
fn a_file_go_accepts_has_the_values_go_gives() {
    let mut random = Random(1);
    let real = real();
    let mut files: Vec<String> = (0..20_000).map(|_| built(&mut random)).collect();
    for _ in 0..5_000 {
        let file = &real[random.below(real.len())];
        let text = file.trim_start_matches(DIRECTIVES);
        let mut letters: Vec<_> = text.chars().take(600).collect();
        let at = random.below(letters.len());
        if random.below(2) == 0 {
            letters.remove(at);
        } else {
            let added =
                random.pick(&[" ", "\n", "\t", "\"", "'", ":", "#", "- ", "[", "}", "\\", "\r"]);
            letters.splice(at..at, added.chars());
        }
        files.push(file[..file.len() - text.len()].chars().chain(letters).collect());
    }
    // Borrow every prefix. Holding all their parsed trees at once used gigabytes on CI.
    let prefixes = real
        .iter()
        .flat_map(|file| file.char_indices().map(|(at, _)| &file[..at]).chain([file.as_str()]));
    let cases: Vec<_> = files.iter().map(String::as_str).chain(prefixes).collect();
    let (mut accepted, mut refused) = (0, 0);
    let (mut same_line, mut lines) = (0, 0);
    let (mut only_here, mut only_go, mut differ) = (0, 0, Vec::new());
    for batch in cases.chunks(1024) {
        let bytes: Vec<_> = batch.iter().map(|file| file.as_bytes().to_vec()).collect();
        for (&file, go) in batch.iter().zip(ask(&bytes)) {
            let nodes = go.nodes.unwrap_or_default();
            match (go.error.is_empty(), read(file.as_bytes())) {
                (true, Ok(here)) if settled(here.clone()) == settled(nodes.clone()) => {
                    accepted += 1
                }
                (false, Err(error)) => {
                    refused += 1;
                    if !known_to_name_another_line(&error.message) {
                        same_line += usize::from(error.line == go.line);
                        lines += 1;
                    }
                }
                (false, Ok(_)) if known_to_be_read_only_here(file) => only_here += 1,
                (false, Ok(_)) => differ.push(format!("{file:?}\n  go   {}", go.error)),
                (true, Err(error)) if known_to_be_refused_only_here(file, &error.message) => {
                    only_go += 1;
                }
                (true, here) => differ.push(format!("{file:?}\n  go   {nodes:?}\n  here {here:?}")),
            }
        }
    }
    println!(
        "{accepted} files with the same values, {refused} refused by both, {only_here} only by Go, {only_go} only here"
    );
    println!("{same_line} of {lines} errors name the same line");
    assert!(
        differ.is_empty(),
        "{} differ:\n{}",
        differ.len(),
        differ[..differ.len().min(20)].join("\n")
    );
    assert!(same_line * 100 > lines * 85, "{same_line} of {lines} errors name the line Go names");
    assert!(accepted > 15_000 && refused > 10_000, "{accepted} accepted, {refused} refused");
}

#[test]
fn no_file_ends_the_process() {
    let mut random = Random(2);
    let pieces = [
        "a",
        "1",
        "'q'",
        "\"d\"",
        "\"\\",
        "\"\\x4",
        "\"\\u00e4\"",
        "\\",
        "'",
        "\"",
        ": ",
        ":",
        "- ",
        "-",
        "? ",
        "?",
        ",",
        "[",
        "]",
        "{",
        "}",
        "\n",
        "\n",
        "\n  ",
        "\n    ",
        "\t",
        " ",
        "#",
        "# c\n",
        "|",
        ">",
        "|\n  t",
        ">-\n  f\n\n  g\n",
        "|2\n",
        "|+",
        "|0",
        "|-9\n",
        "&x ",
        "&",
        "*x",
        "*",
        "!",
        "!!str ",
        "!!",
        "!e!t ",
        "!<tag:x> ",
        "!<",
        "!%41 ",
        "!%zz",
        "!a,",
        "<<: ",
        "---",
        "---\n",
        "...",
        "...\n",
        "%",
        "%YAML 1.1\n",
        "%YAML 9",
        "%TAG !e! tag:e,2000:\n",
        "%TAG",
        "\r",
        "\r\n",
        "\u{85}",
        "\u{2028}",
        "\u{feff}",
        "\0",
        "\u{7f}",
        "\u{e9}",
        "\u{1f600}",
        "@",
        "`",
    ];
    let mut accepted = 0;
    for _ in 0..200_000 {
        let mut file: Vec<u8> =
            (0..=random.below(12)).flat_map(|_| random.pick(&pieces).bytes()).collect();
        if random.below(10) == 0 {
            let at = random.below(file.len());
            file[at] = random.next().to_le_bytes()[0];
        }
        accepted += usize::from(read(&file).is_ok());
    }
    assert!(accepted > 20_000, "{accepted} files parse");
}

#[test]
fn a_file_that_nests_deep_is_read_or_refused() {
    let nested = |depth: usize| {
        [
            "[".repeat(depth) + &"]".repeat(depth),
            "- ".repeat(depth) + "a",
            "? ".repeat(depth) + "a",
            "{a: ".repeat(depth) + &"}".repeat(depth),
        ]
    };
    for file in nested(5_000) {
        assert!(read(file.as_bytes()).is_ok(), "{}", &file[..10]);
    }
    for file in nested(100_000) {
        assert!(read(file.as_bytes()).is_err(), "{}", &file[..10]);
    }
}

#[test]
fn a_file_of_windows_has_the_values_go_gives() {
    let text = "\u{feff}a: |\r\n  \u{e9}\r\n  \u{1f600}\r\nb: 'x'";
    let little = text.encode_utf16().flat_map(u16::to_le_bytes).collect();
    let big = text.encode_utf16().flat_map(u16::to_be_bytes).collect();
    let files = [text.into(), little, big];
    for (file, go) in files.iter().zip(ask(&files)) {
        assert_eq!(read(file).map(settled), Ok(settled(go.nodes.unwrap())), "{file:?}");
    }
}

#[test]
fn what_is_no_text_is_refused_as_go_refuses_it() {
    let files: [(&[u8], u32); 9] = [
        (b"a: 1\nb: \xff\n", 2),
        (b"a: 1\n\nb: \0\nc: 1\n", 3),
        (b"a: 1\rb: \0\n", 2),
        (b"a: 1\r\n\rb: \xff\n", 3),
        (b"a: \x1b[31m\n", 1),
        (b"\xff\xfea\0\n\0\0\xd8", 2),
        (b"\xff\xfea\0\n", 1),
        (b"# c\n%YAML 1.2\n---\na: 1\n", 2),
        (b"a: 1\nb: *x\nc: 2\n", 2),
    ];
    let answers = ask(&files.map(|(file, _)| file.to_vec()));
    for ((file, line), go) in files.into_iter().zip(answers) {
        assert_ne!(go.error, "", "{file:?}");
        let is_told = !go.error.contains("<unknown position>");
        assert!(go.line == line || !is_told, "{file:?}: line {} of {}", go.line, go.error);
        let error = documents(file).pop().unwrap().unwrap_err();
        assert_eq!(error.line, line, "{file:?}: {error}");
    }
}

/// Text of Windows that was read in a wrong encoding has such characters. Go accepts them.
#[test]
fn a_control_character_from_del_on_is_refused_at_its_line() {
    let controls = ('\u{7f}'..='\u{9f}').filter(|control| *control != '\u{85}');
    let files: Vec<_> = controls
        .flat_map(|control| {
            ["a: 1\n# it?s\n", "a: 1\nb: it?s\n", "a: |\n  it?s\n", "a: 1\n'it?s': 1\n"]
                .map(|file| file.replace('?', &control.to_string()).into_bytes())
        })
        .collect();
    for (file, go) in files.iter().zip(ask(&files)) {
        assert_eq!(go.error, "", "Go refuses {file:?} too");
        assert_eq!(read(file).map_err(|error| error.line), Err(2), "{file:?}");
    }
}
