#![allow(clippy::unwrap_used)]
use rig_yaml::{EventData, SyntaxError, documents};
fn read(data: &[u8]) -> Result<Vec<EventData>, SyntaxError> {
    let mut list = Vec::new();
    for doc in documents(data) {
        list.extend(doc?.events.into_iter().map(|event| event.data));
    }
    Ok(list)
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
fn utf16_and_utf8_read_the_same_block_scalar() {
    let text = "\u{feff}a: |\r\n  \u{e9}\r\n  \u{1f600}\r\nb: 'x'";
    let little = text.encode_utf16().flat_map(u16::to_le_bytes).collect();
    let big = text.encode_utf16().flat_map(u16::to_be_bytes).collect();
    let files: [Vec<u8>; 3] = [text.into(), little, big];
    let expected = read(text.as_bytes()).unwrap();
    for file in files {
        assert_eq!(read(&file).unwrap(), expected);
    }
}
#[test]
fn bad_input_names_its_line() {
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
    for (file, line) in files {
        let error = documents(file).pop().unwrap().unwrap_err();
        assert_eq!(error.line, line, "{file:?}: {error}");
    }
}

#[test]
fn a_control_character_from_del_on_is_refused_at_its_line() {
    let controls = ('\u{7f}'..='\u{9f}').filter(|control| *control != '\u{85}');
    let files: Vec<_> = controls
        .flat_map(|control| {
            ["a: 1\n# it?s\n", "a: 1\nb: it?s\n", "a: |\n  it?s\n", "a: 1\n'it?s': 1\n"]
                .map(|file| file.replace('?', &control.to_string()).into_bytes())
        })
        .collect();
    for file in &files {
        assert_eq!(read(file).map_err(|error| error.line), Err(2), "{file:?}");
    }
}
