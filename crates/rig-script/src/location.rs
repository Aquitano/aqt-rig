//! File URLs as Go's net/url reads, resolves and writes them, which decides what an import may name.

use std::path::{Path, PathBuf};

/// A folder's file URL, with a slash at the end.
pub fn folder_url(folder: &Path) -> String {
    let mut path = path_bytes(folder);
    while path.last() == Some(&b'/') {
        path.pop();
    }
    path.push(b'/');
    format!("file://{}", escape(&path))
}

pub fn file_url(file: &Path) -> String {
    format!("file://{}", escape(&path_bytes(file)))
}

/// The path a file URL names, or an empty one when it names none.
pub fn file_path(url: &str) -> PathBuf {
    let path = match url.strip_prefix("file://") {
        Some(rest) => rest.find('/').map_or("", |start| &rest[start..]),
        None => url.strip_prefix("file:").filter(|path| path.starts_with('/')).unwrap_or(""),
    };
    let bytes = unescape(path).unwrap_or_default();
    #[cfg(unix)]
    {
        use std::os::unix::ffi::OsStringExt;
        std::ffi::OsString::from_vec(bytes).into()
    }
    #[cfg(not(unix))]
    {
        let text = String::from_utf8_lossy(&bytes);
        text.strip_prefix('/').unwrap_or(&text).replace('/', "\\").into()
    }
}

/// The text a part of a URL stands for.
pub fn decoded(part: &str) -> String {
    unescape(part)
        .map_or_else(|_| part.into(), |bytes| String::from_utf8_lossy(&bytes).into_owned())
}

/// The URL `reference` names as seen from the file URL `base`, or why it is none.
pub fn resolve(base: &str, reference: &str) -> Result<String, String> {
    let refused = |why: String| format!("parse {}: {why}", quoted(reference));
    if reference.bytes().any(|byte| byte < 0x20 || byte == 0x7f) {
        return Err(refused("net/url: invalid control character in URL".into()));
    }
    let (prefix, path) = match reference.strip_prefix("file:") {
        Some(rest) if rest.starts_with("//") => split_host("file:", rest),
        Some(rest) if rest.starts_with('/') => ("file:".into(), rest),
        Some(opaque) => return Ok(format!("file:{opaque}")),
        None if reference.starts_with("//") => split_host("file:", reference),
        None => (String::new(), reference),
    };
    let escaped =
        escaped(path).map_err(|bad| refused(format!("invalid URL escape {}", quoted(&bad))))?;
    if !prefix.is_empty() {
        return Ok(prefix + &without_dots(&escaped));
    }
    let base_path = base.strip_prefix("file://").unwrap_or(base);
    let folder = if escaped.starts_with('/') {
        ""
    } else {
        &base_path[..=base_path.rfind('/').unwrap_or(0)]
    };
    Ok(format!("file://{}", without_dots(&format!("{folder}{escaped}"))))
}

fn split_host<'a>(scheme: &str, rest: &'a str) -> (String, &'a str) {
    let path = rest[2..].find('/').map_or(rest.len(), |start| start + 2);
    (format!("{scheme}{}", &rest[..path]), &rest[path..])
}

fn without_dots(path: &str) -> String {
    let mut kept: Vec<&str> = Vec::new();
    let parts: Vec<&str> = path.strip_prefix('/').unwrap_or(path).split('/').collect();
    for part in &parts {
        match *part {
            "." => {}
            ".." => {
                kept.pop();
            }
            name => kept.push(name),
        }
    }
    let folder = matches!(parts.last(), Some(&("." | "..")));
    let slash = if folder && !kept.is_empty() { "/" } else { "" };
    format!("/{}{slash}", kept.join("/"))
}

/// A path as a URL holds it: as written when that is allowed, otherwise escaped anew.
fn escaped(path: &str) -> Result<String, String> {
    let bytes = unescape(path)?;
    let as_written =
        path.bytes().all(|byte| byte == b'%' || b"!'()*[]".contains(&byte) || plain(byte));
    Ok(if as_written { path.into() } else { escape(&bytes) })
}

fn plain(byte: u8) -> bool {
    byte.is_ascii_alphanumeric() || b"-_.~$&+,/:;=@".contains(&byte)
}

fn escape(path: &[u8]) -> String {
    let mut out = String::with_capacity(path.len());
    for &byte in path {
        if plain(byte) {
            out.push(char::from(byte));
        } else {
            out.push_str(&format!("%{byte:02X}"));
        }
    }
    out
}

fn unescape(text: &str) -> Result<Vec<u8>, String> {
    let bytes = text.as_bytes();
    let mut out = Vec::with_capacity(bytes.len());
    let mut at = 0;
    while at < bytes.len() {
        if bytes[at] != b'%' {
            out.push(bytes[at]);
            at += 1;
            continue;
        }
        let digits = &bytes[at..bytes.len().min(at + 3)];
        let digit =
            |index: usize| digits.get(index).and_then(|&byte| char::from(byte).to_digit(16));
        match (digit(1), digit(2)) {
            (Some(high), Some(low)) => out.push((high * 16 + low) as u8),
            _ => return Err(String::from_utf8_lossy(digits).into_owned()),
        }
        at += 3;
    }
    Ok(out)
}

fn path_bytes(path: &Path) -> Vec<u8> {
    #[cfg(unix)]
    {
        use std::os::unix::ffi::OsStrExt;
        path.as_os_str().as_bytes().to_vec()
    }
    #[cfg(not(unix))]
    {
        format!("/{}", path.to_string_lossy().replace('\\', "/")).into_bytes()
    }
}

/// Text in quotes, with what a terminal cannot show escaped as Go's %q does.
pub fn quoted(text: &str) -> String {
    let mut out = String::from("\"");
    for char in text.chars() {
        match char {
            '"' => out.push_str("\\\""),
            '\\' => out.push_str("\\\\"),
            '\n' => out.push_str("\\n"),
            '\r' => out.push_str("\\r"),
            '\t' => out.push_str("\\t"),
            char if char.is_ascii_control() => out.push_str(&format!("\\x{:02x}", char as u32)),
            char => out.push(char),
        }
    }
    out.push('"');
    out
}

/// The path without links in it. One without a link stays as written, so an import is behind a link when
/// this differs from it.
pub fn real_path(path: &Path) -> std::io::Result<PathBuf> {
    #[cfg(unix)]
    {
        // canonicalize also corrects the case of a name on macOS, which would make it look like a link.
        let mut link = false;
        for part in path.ancestors() {
            link |= !part.as_os_str().is_empty() && part.symlink_metadata()?.is_symlink();
        }
        if !link && path.is_absolute() {
            return Ok(path.into());
        }
        canonical(path)
    }
    #[cfg(not(unix))]
    canonical(path)
}

/// The path without links, `..` and a slash at its end, as every import of a folder spells it.
pub fn canonical(path: &Path) -> std::io::Result<PathBuf> {
    let real = path.canonicalize()?;
    #[cfg(windows)]
    {
        let text = real.to_string_lossy();
        let plain = match (text.strip_prefix(r"\\?\UNC\"), text.strip_prefix(r"\\?\")) {
            (Some(share), _) => format!(r"\\{share}"),
            (None, Some(plain)) => plain.into(),
            (None, None) => return Ok(real),
        };
        Ok(plain.into())
    }
    #[cfg(not(windows))]
    Ok(real)
}

/// Whether following a path failed since nothing is there, or a folder on its way is a file.
pub fn absent(error: &std::io::Error) -> bool {
    matches!(error.kind(), std::io::ErrorKind::NotFound | std::io::ErrorKind::NotADirectory)
}
