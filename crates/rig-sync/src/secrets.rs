//! Finds tokens and private keys by the shapes their makers gave them. It guesses at nothing else, so
//! a password in plain words is not found.

use crate::path::RepoPath;

/// What looks like a secret in a file that sync would commit. It never holds the text itself.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Secret {
    pub path: RepoPath,
    pub line: usize,
    /// Such as `a GitHub token`.
    pub kind: &'static str,
}

/// How a token starts, the fewest characters after that, and what it is. A longer start comes before
/// one it contains.
const TOKENS: [(&str, usize, &str); 21] = [
    ("github_pat_", 50, "a GitHub token"),
    ("ghp_", 36, "a GitHub token"),
    ("gho_", 36, "a GitHub token"),
    ("ghu_", 36, "a GitHub token"),
    ("ghs_", 36, "a GitHub token"),
    ("ghr_", 36, "a GitHub token"),
    ("glpat-", 20, "a GitLab token"),
    ("sk-ant-", 40, "an Anthropic key"),
    ("sk-proj-", 40, "an OpenAI key"),
    ("sk-", 32, "an API key"),
    ("sk_live_", 24, "a Stripe key"),
    ("rk_live_", 24, "a Stripe key"),
    ("AKIA", 16, "an AWS key"),
    ("AIza", 35, "a Google key"),
    ("xoxb-", 30, "a Slack token"),
    ("xoxp-", 30, "a Slack token"),
    ("npm_", 36, "an npm token"),
    ("pypi-", 80, "a PyPI token"),
    ("hf_", 34, "a Hugging Face token"),
    ("ops_", 100, "a 1Password token"),
    ("AGE-SECRET-KEY-1", 50, "an age key"),
];

const KEY_START: &[u8] = b"-----BEGIN ";
const KEY_END: &[u8] = b"PRIVATE KEY-----";

/// The first thing in `data` that looks like a secret and is not in `known`, with its line.
pub(crate) fn find(data: &[u8], known: &[u8]) -> Option<(usize, &'static str)> {
    let is_known = |secret: &[u8]| known.windows(secret.len()).any(|part| part == secret);
    let mut line = 1;
    let mut before = b'\n';
    for (at, byte) in data.iter().enumerate() {
        let rest = data.get(at..).unwrap_or_default();
        if !before.is_ascii_alphanumeric()
            && let Some((secret, kind)) = token(rest).or_else(|| private_key(rest))
            && !is_known(secret)
        {
            return Some((line, kind));
        }
        line += usize::from(*byte == b'\n');
        before = *byte;
    }
    None
}

fn token(text: &[u8]) -> Option<(&[u8], &'static str)> {
    TOKENS.iter().find_map(|(start, fewest, kind)| {
        let rest = text.strip_prefix(start.as_bytes())?;
        let body = leading(rest, |byte| byte.is_ascii_alphanumeric() || b"_-".contains(&byte));
        let secret = text.get(..start.len() + body.len())?;
        (body.len() >= *fewest && is_random(body)).then_some((secret, *kind))
    })
}

/// The first long line of a private key, also in JSON, where `\n` stands for a line break.
fn private_key(text: &[u8]) -> Option<(&[u8], &'static str)> {
    const FEWEST: usize = 40;
    const HEADERS: usize = 300;
    let rest = text.strip_prefix(KEY_START)?;
    let named = rest.windows(KEY_END.len()).take(20).position(|part| part == KEY_END)?;
    let rest = rest.get(named + KEY_END.len()..)?;
    let is_body = |byte: u8| byte.is_ascii_alphanumeric() || b"+/=".contains(&byte);
    let starts = 0..rest.len().min(HEADERS);
    let body = starts.map(|at| leading(rest.get(at..).unwrap_or_default(), is_body));
    let body = body.into_iter().find(|body| body.len() >= FEWEST && is_random(body))?;
    Some((body, "a private key"))
}

fn leading(text: &[u8], belongs: impl Fn(u8) -> bool) -> &[u8] {
    let end = text.iter().position(|byte| !belongs(*byte)).unwrap_or(text.len());
    text.get(..end).unwrap_or_default()
}

/// Whether text could come from a generator. Documents show tokens such as `ghp_xxxx` and
/// `sk-your-key-goes-here`.
fn is_random(body: &[u8]) -> bool {
    const LONG: usize = 30;
    let mut seen = body.to_vec();
    seen.sort_unstable();
    seen.dedup();
    seen.len() >= 8
        && (body.len() < LONG || body.iter().any(u8::is_ascii_digit))
        && !body.windows(7).any(|part| part.eq_ignore_ascii_case(b"example"))
}

#[cfg(test)]
mod tests {
    use super::find;

    // In two parts, so no scanner takes this file for a leak.
    const BODY: &str = "aB3dE5fG7hJ9kL1mN2pQ4rS6tU8vW0xYzAbC";

    #[test]
    fn finds_tokens_and_keys_with_their_line() {
        let token = format!("a = 1\nb = \"{}{BODY}\"\n", "ghp_");
        assert_eq!(find(token.as_bytes(), b""), Some((2, "a GitHub token")));
        let begin = format!("-----BEGIN {} KEY-----", "OPENSSH PRIVATE");
        for line_break in ["\n", "\r\n", "\\n"] {
            let key = format!("{begin}{line_break}{BODY}{BODY}{line_break}");
            assert_eq!(find(key.as_bytes(), b""), Some((1, "a private key")), "{line_break:?}");
        }
    }

    #[test]
    fn passes_over_examples_and_what_the_repo_has() {
        let shown = format!(
            "{}{} AKIAIOSFODNN7EXAMPLE sk-your-long-key-goes-here-in-this-file-please",
            "ghp_",
            "x".repeat(36)
        );
        assert_eq!(find(shown.as_bytes(), b""), None);
        assert_eq!(
            find(
                b"see -----BEGIN PRIVATE KEY----- and a flask-restful-api-server-2-with-long-name",
                b""
            ),
            None
        );
        let token = format!("{}{BODY}", "ghp_");
        assert_eq!(find(format!("new\n{token}").as_bytes(), token.as_bytes()), None);
    }
}
