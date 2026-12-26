//! What a URL shows of its login. Whatever prints a URL, or a text that git wrote, asks here.

/// The starts of the URLs git takes and names.
const SCHEMES: [&str; 6] = ["https://", "http://", "ssh://", "git://", "ftps://", "ftp://"];

/// The text without the login of each http or https URL in it, where the name alone can be a token, and
/// without the password of every other. A URL is taken to end at a space or a quote.
pub fn without_logins(text: &str) -> String {
    let mut shown = String::with_capacity(text.len());
    let mut rest = text;
    while let Some(at) = rest.find("://") {
        let (scheme, url) = rest.split_at(at + 3);
        let end = url.find(|c: char| c.is_whitespace() || matches!(c, '\'' | '"'));
        let (url, after) = url.split_at(end.unwrap_or(url.len()));
        shown.push_str(scheme);
        push_url(&mut shown, scheme, url);
        rest = after;
    }
    shown + rest
}

/// One URL as output may show it, whatever characters it holds.
pub fn shown_url(url: &str) -> String {
    let Some(at) = url.find("://") else { return url.into() };
    let (scheme, url) = url.split_at(at + 3);
    let mut shown = scheme.to_owned();
    push_url(&mut shown, scheme, url);
    shown
}

fn push_url(shown: &mut String, scheme: &str, url: &str) {
    let host = url.split('/').next().unwrap_or_default();
    let login = url.rsplit_once('@').filter(|(login, _)| {
        // A password can hold a slash. A path without one before it can hold an @ too.
        !host.is_empty() && (host.contains([':', '@']) || !login.ends_with('/'))
    });
    let Some((login, rest)) = login else { return shown.push_str(url) };
    let scheme = scheme.to_ascii_lowercase();
    if !scheme.ends_with("http://") && !scheme.ends_with("https://") {
        shown.push_str(login.split([':', '/']).next().unwrap_or_default());
        shown.push('@');
    }
    shown.push_str(rest);
}

/// Whether the last word of a text that goes on can be a URL, or the start of one, whose login is not
/// all there yet.
pub fn may_go_on_as_url(word: &str) -> bool {
    let word = word.to_ascii_lowercase();
    let starts = |scheme: &str| (1..=scheme.len()).any(|end| word.ends_with(&scheme[..end]));
    word.contains("://") || SCHEMES.into_iter().any(starts)
}

#[cfg(test)]
mod tests {
    use super::{may_go_on_as_url, shown_url, without_logins};

    #[test]
    fn a_url_shows_no_login() {
        for (url, shown) in [
            ("https://me:s3cret@host/x.git", "https://host/x.git"),
            ("https://s3cret@host/x.git", "https://host/x.git"),
            ("HTTPS://me:s3/cret@host/x.git", "HTTPS://host/x.git"),
            ("https://me:12/s3cret@host/x.git", "https://host/x.git"),
            ("https://s3/cret@host/x.git", "https://host/x.git"),
            ("https://me:s3@cret/a@host/x.git", "https://host/x.git"),
            ("ssh://git:s3cret@host/x.git", "ssh://git@host/x.git"),
            ("ssh://git@host/x.git", "ssh://git@host/x.git"),
            ("socks5h://me:s3cret@host:1", "socks5h://me@host:1"),
            ("git@example.org:me/x.git", "git@example.org:me/x.git"),
            ("https://example.org/@me/x.git", "https://example.org/@me/x.git"),
            ("file:///srv/x@y", "file:///srv/x@y"),
            ("/srv/x@y", "/srv/x@y"),
        ] {
            assert_eq!(shown_url(url), shown);
            assert_eq!(without_logins(&format!("at '{url}': no")), format!("at '{shown}': no"));
        }
        assert_eq!(shown_url("https://me:s 3'cret@host/x"), "https://host/x");
    }

    #[test]
    fn only_a_word_that_can_become_a_url_is_held_back() {
        for word in ["h", "https:/", "'https://me:s3", "SSH:"] {
            assert!(may_go_on_as_url(word), "{word}");
        }
        for word in ["", "Trust this repo?[y/N]", "password:", "100%"] {
            assert!(!may_go_on_as_url(word), "{word}");
        }
    }
}
