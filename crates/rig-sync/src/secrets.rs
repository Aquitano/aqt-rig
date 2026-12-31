//! Finds tokens and private keys by the shapes their makers gave them. It guesses at nothing else, so
//! a password in plain words is not found.

use std::borrow::Cow;

use crate::path::RepoPath;

/// What looks like a secret in a file that sync would commit. It never holds the text itself.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Secret {
    pub path: RepoPath,
    pub line: usize,
    /// Such as `a GitHub token`.
    pub kind: &'static str,
}

/// What a token is made of after its start.
#[derive(Clone, Copy)]
enum Body {
    /// Letters and digits only, so the name of a function is none.
    Plain,
    Dashed,
}

use Body::{Dashed, Plain};

/// How a token starts, the fewest characters after that, what they are, and what the token is. A longer
/// start comes before one it contains.
const TOKENS: [(&str, usize, Body, &str); 22] = [
    ("github_pat_", 50, Dashed, "a GitHub token"),
    ("ghp_", 36, Plain, "a GitHub token"),
    ("gho_", 36, Plain, "a GitHub token"),
    ("ghu_", 36, Plain, "a GitHub token"),
    ("ghs_", 36, Plain, "a GitHub token"),
    ("ghr_", 36, Plain, "a GitHub token"),
    ("glpat-", 20, Dashed, "a GitLab token"),
    ("sk-ant-", 40, Dashed, "an Anthropic key"),
    ("sk-proj-", 40, Dashed, "an OpenAI key"),
    ("sk-", 32, Dashed, "an API key"),
    ("sk_live_", 24, Plain, "a Stripe key"),
    ("rk_live_", 24, Plain, "a Stripe key"),
    ("AKIA", 16, Plain, "an AWS key"),
    ("AIza", 35, Dashed, "a Google key"),
    ("xoxb-", 30, Dashed, "a Slack token"),
    ("xoxp-", 30, Dashed, "a Slack token"),
    ("xapp-", 30, Dashed, "a Slack token"),
    ("npm_", 36, Plain, "an npm token"),
    ("pypi-", 80, Dashed, "a PyPI token"),
    ("hf_", 34, Plain, "a Hugging Face token"),
    ("ops_", 100, Dashed, "a 1Password token"),
    ("AGE-SECRET-KEY-1", 50, Plain, "an age key"),
];

const KEY_START: &[u8] = b"-----BEGIN ";
const KEY_NAME: &[u8] = b"PRIVATE KEY";
const KEY_END: &[u8] = b"-----END ";

/// The first thing in `data` that looks like a secret and is not in `known`, with its line.
pub(crate) fn find(data: &[u8], known: &[u8]) -> Option<(usize, &'static str)> {
    // Without its zero bytes, UTF-16 reads as the letters it holds.
    let [data, known] = [data, known].map(|text| {
        if text.contains(&0) {
            Cow::Owned(text.iter().copied().filter(|byte| *byte != 0).collect())
        } else {
            Cow::Borrowed(text)
        }
    });
    let is_known = |secret: &[u8]| known.windows(secret.len()).any(|part| part == secret);
    let mut line = 1;
    for (at, byte) in data.iter().enumerate() {
        line += usize::from(*byte == b'\n');
        let Some((before, rest)) = data.split_at_checked(at) else { continue };
        let found = match byte {
            b'-' => private_key(rest),
            b'g' | b's' | b'r' | b'A' | b'x' | b'n' | b'p' | b'h' | b'o' if starts_word(before) => {
                token(rest)
            }
            _ => None,
        };
        if let Some((secret, kind)) = found
            && !is_known(secret)
        {
            return Some((line, kind));
        }
    }
    None
}

/// Whether a word can start after `before`, also after a line break as JSON and shells write it.
fn starts_word(before: &[u8]) -> bool {
    match before {
        [.., b'\\', b'n' | b'r' | b't'] => true,
        [.., last] => !last.is_ascii_alphanumeric(),
        [] => true,
    }
}

fn token(text: &[u8]) -> Option<(&[u8], &'static str)> {
    TOKENS.iter().find_map(|(start, fewest, made_of, kind)| {
        const MOST: usize = 256;
        let rest = text.strip_prefix(start.as_bytes())?;
        let belongs = |byte: u8| match made_of {
            Plain => byte.is_ascii_alphanumeric(),
            Dashed => byte.is_ascii_alphanumeric() || b"_-".contains(&byte),
        };
        // The start tells what it is, and the whole of it whether it is another one.
        let body = leading(rest, MOST, belongs);
        if body.len() < *fewest || !is_random(body) {
            return None;
        }
        let whole = leading(rest, usize::MAX, belongs);
        Some((text.get(..start.len() + whole.len())?, *kind))
    })
}

/// A private key up to its end, since keys of one kind start with the same letters. In JSON `\n`
/// stands for a line break.
fn private_key(text: &[u8]) -> Option<(&[u8], &'static str)> {
    const FEWEST: usize = 40;
    const HEADERS: usize = 300;
    let rest = text.strip_prefix(KEY_START)?;
    rest.windows(KEY_NAME.len()).take(20).position(|part| part == KEY_NAME)?;
    let is_body = |byte: u8| byte.is_ascii_alphanumeric() || b"+/=".contains(&byte);
    let lines = (0..rest.len().min(HEADERS)).filter_map(|at| rest.get(at..));
    let mut lines = lines.map(|line| leading(line, FEWEST, is_body));
    lines.find(|line| line.len() == FEWEST && is_random(line))?;
    let end = text.windows(KEY_END.len()).position(|part| part == KEY_END).unwrap_or(text.len());
    Some((text.get(..end)?, "a private key"))
}

fn leading(text: &[u8], most: usize, belongs: impl Fn(u8) -> bool) -> &[u8] {
    let length = text.iter().take(most).take_while(|byte| belongs(**byte)).count();
    text.get(..length).unwrap_or_default()
}

/// Whether text could come from a generator. Documents show tokens such as `ghp_xxxx` and
/// `sk-your-key-goes-here`.
fn is_random(body: &[u8]) -> bool {
    const LONG: usize = 30;
    const SHOWN: [&[u8]; 4] = [b"example", b"1234567890", b"0123456789", b"abcdefghij"];
    let mut seen = body.to_vec();
    seen.sort_unstable();
    seen.dedup();
    let text = body.to_ascii_lowercase();
    let is_shown = SHOWN.iter().any(|shown| text.windows(shown.len()).any(|part| part == *shown));
    let mut words = body.split(|byte| !byte.is_ascii_alphanumeric());
    let is_generated =
        body.iter().any(u8::is_ascii_digit) && words.any(|word| word.len() >= LONG / 2);
    seen.len() >= 8 && !is_shown && (body.len() < LONG || is_generated)
}

#[cfg(test)]
mod tests {
    use super::find;

    // Without its start, so no scanner takes this file for a leak.
    const BODY: &str = "aB3dE5fG7hJ9kL1mN2pQ4rS6tU8vW0xYzAbC";

    fn key(kind: &str, body: &str, line_break: &str) -> String {
        format!("-----BEGIN {kind}-----{line_break}{body}{line_break}-----END {kind}-----")
    }

    #[test]
    fn finds_tokens_and_keys_with_their_line() {
        let token = format!("{}{BODY}", "ghp_");
        for (text, line) in [
            (format!("a = 1\nb = \"{token}\"\n"), 2),
            (format!(r#"{{"env": "A=1\n{token}"}}"#), 1),
            (token.chars().flat_map(|letter| [letter, '\0']).collect(), 1),
        ] {
            assert_eq!(find(text.as_bytes(), b""), Some((line, "a GitHub token")), "{text:?}");
        }
        for kind in ["PRIVATE KEY", "OPENSSH PRIVATE KEY", "PGP PRIVATE KEY BLOCK"] {
            for line_break in ["\n", "\r\n", "\\n"] {
                let text = format!("CERTIFICATE-----\\n{}", key(kind, &BODY.repeat(2), line_break));
                assert_eq!(find(text.as_bytes(), b""), Some((1, "a private key")), "{text}");
            }
        }
    }

    #[test]
    fn a_key_is_known_only_as_a_whole() {
        let [one, two] =
            ["one", "two"].map(|end| key("PRIVATE KEY", &format!("{BODY}{BODY}\n{end}"), "\n"));
        assert_eq!(find(one.as_bytes(), one.as_bytes()), None);
        let both = format!("{one}\n{two}");
        assert_eq!(find(both.as_bytes(), one.as_bytes()), Some((5, "a private key")));
        let [one, two] = ["one", "two"].map(|end| format!("ops_{}{end}", BODY.repeat(9)));
        assert_eq!(find(two.as_bytes(), one.as_bytes()), Some((1, "a 1Password token")));
        let token = format!("{}{BODY}", "ghp_");
        assert_eq!(find(format!("new\n{token}").as_bytes(), token.as_bytes()), None);
    }

    #[test]
    fn passes_over_examples_and_names() {
        for text in [
            format!("{}{}", "ghp_", "x".repeat(36)),
            format!("{}1234567890abcdefghijklmnopqrstuvwxyz", "ghp_"),
            "sk-1234567890abcdef1234567890abcdef".into(),
            "sk-your-long-key-goes-here-in-this-file-2-please".into(),
            "AKIAIOSFODNN7EXAMPLE".into(),
            "from x import hf_convert_llama_2_checkpoint_to_safetensors".into(),
            "a line with -----BEGIN PRIVATE KEY----- starts a key".into(),
            "flask-restful-api-server-2-with-a-long-name-in-it".into(),
        ] {
            assert_eq!(find(text.as_bytes(), b""), None, "{text}");
        }
    }
}
