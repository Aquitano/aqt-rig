//! Which release of aqt-rig may apply a repo.

use std::fmt::{self, Display, Formatter};

use rig_yaml::ScalarStyle;

use crate::rig_file::RIG_FILE;
use crate::yaml::{Documents, Node, NodeData, Reader, SyntaxError, parse};

/// Where the releases of aqt-rig are published.
pub const RELEASES: &str = "https://github.com/Aquitano/aqt-rig/releases";

/// A release, as MAJOR.MINOR.PATCH.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Release(String);

impl Release {
    pub fn new(text: &str) -> Option<Self> {
        let parts: Vec<_> = text.split('.').collect();
        let number = |part: &&str| !part.is_empty() && part.bytes().all(|b| b.is_ascii_digit());
        (parts.len() == 3 && parts.iter().all(number)).then(|| Self(text.into()))
    }

    /// The release that prints this line for `--version`. A development build is none.
    pub fn of_version_line(line: &str) -> Option<Self> {
        Self::new(line.split(' ').next()?)
    }

    pub fn is_older_than(&self, other: &Self) -> bool {
        self.numbers() < other.numbers()
    }

    /// Each number by its length and digits, since it may have any size.
    fn numbers(&self) -> Vec<(usize, &str)> {
        let number = |part: &'_ str| part.len() - part.trim_start_matches('0').len();
        self.0.split('.').map(|part| &part[number(part)..]).map(|part| (part.len(), part)).collect()
    }
}

impl Display for Release {
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        f.write_str(&self.0)
    }
}

/// What `rig:` in `rig.yaml` says.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Pin {
    Exact(Release),
    /// This release and every later one.
    Minimum(Release),
    /// What this release cannot read, such as a pin that a newer one wrote. It holds every run back.
    Unreadable(String),
}

#[derive(Clone, Debug, PartialEq, Eq, thiserror::Error)]
pub enum PinError {
    #[error("needs a release, such as 0.6.1")]
    Empty,
    #[error(
        "{0} is no minimum release, such as >=0.6.1: >= and one release, with no v and no space"
    )]
    Minimum(String),
    #[error(
        "{0} is not one release, such as 0.6.1, or a minimum, such as >=0.6.1: no v, no other range and no latest"
    )]
    Release(String),
}

impl Pin {
    pub fn parse(text: &str) -> Result<Self, PinError> {
        if text.is_empty() {
            return Err(PinError::Empty);
        }
        match text.strip_prefix(">=") {
            Some(release) => Release::new(release)
                .map(Self::Minimum)
                .ok_or_else(|| PinError::Minimum(text.into())),
            None => {
                Release::new(text).map(Self::Exact).ok_or_else(|| PinError::Release(text.into()))
            }
        }
    }

    /// The release it names, which is the lowest one of a minimum.
    pub fn release(&self) -> Option<&Release> {
        match self {
            Self::Exact(release) | Self::Minimum(release) => Some(release),
            Self::Unreadable(_) => None,
        }
    }

    pub fn allows(&self, release: &Release) -> bool {
        !PinCheck::new(Some(self.clone()), Some(release.clone())).holds()
    }

    /// How to install a release that may apply the repo.
    pub fn how_to_install(&self) -> Option<String> {
        let (release, latest) = match self {
            Self::Exact(release) => (release, ""),
            Self::Minimum(release) => (release, ", or without a version for the latest one"),
            Self::Unreadable(_) => return None,
        };
        Some(format!(
            "run aqt-rig self-upgrade {release}{latest}, which installs it through mise and moves the timer to it; without mise, install it from {RELEASES}/tag/v{release}; then run aqt-rig sync, and aqt-rig timer on if status still says the timer is outdated"
        ))
    }
}

impl Display for Pin {
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        match self {
            Self::Exact(release) => release.fmt(f),
            Self::Minimum(release) => write!(f, ">={release}"),
            Self::Unreadable(text) => f.write_str(text),
        }
    }
}

/// Reads `rig:`. A value this release cannot read is kept beside its problem.
pub(crate) fn read_pin(node: &Node, reader: &mut Reader<'_>) -> Option<Pin> {
    if node.is_null() {
        reader.add(node.line, PinError::Empty);
        return None;
    }
    if !node.is_scalar() {
        reader.add(node.line, "needs one release, such as 0.6.1");
        return Some(Pin::Unreadable(node.written()));
    }
    let text = reader.text(Some(node))?;
    match Pin::parse(&text) {
        Ok(pin) => Some(pin),
        Err(error) => {
            reader.add(node.line, &error);
            (error != PinError::Empty).then_some(Pin::Unreadable(text))
        }
    }
}

/// What the pin of a repo means for the running program.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct PinCheck {
    pub verdict: PinVerdict,
    pub want: Option<Pin>,
    /// `None` for a development build.
    pub have: Option<Release>,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, serde::Serialize)]
#[serde(rename_all = "kebab-case")]
pub enum PinVerdict {
    Unpinned,
    Matches,
    Mismatch,
    /// At or above the minimum.
    Satisfied,
    TooOld,
    /// A development build applies with a warning.
    Dev,
}

impl PinCheck {
    pub fn new(want: Option<Pin>, have: Option<Release>) -> Self {
        let verdict = match (&want, &have) {
            (None, _) => PinVerdict::Unpinned,
            (Some(_), None) => PinVerdict::Dev,
            (Some(Pin::Exact(want)), Some(have)) if want == have => PinVerdict::Matches,
            (Some(Pin::Minimum(want)), Some(have)) if have.is_older_than(want) => {
                PinVerdict::TooOld
            }
            (Some(Pin::Minimum(_)), Some(_)) => PinVerdict::Satisfied,
            (Some(Pin::Exact(_) | Pin::Unreadable(_)), Some(_)) => PinVerdict::Mismatch,
        };
        Self { verdict, want, have }
    }

    /// Whether the pin holds a run back.
    pub fn holds(&self) -> bool {
        match self.verdict {
            PinVerdict::Mismatch | PinVerdict::TooOld => true,
            PinVerdict::Unpinned
            | PinVerdict::Matches
            | PinVerdict::Satisfied
            | PinVerdict::Dev => false,
        }
    }

    /// Whether this is a release the pin asks for, and not one that gets by without a pin.
    pub fn is_met(&self) -> bool {
        match self.verdict {
            PinVerdict::Matches | PinVerdict::Satisfied => true,
            PinVerdict::Unpinned | PinVerdict::Mismatch | PinVerdict::TooOld | PinVerdict::Dev => {
                false
            }
        }
    }

    /// The release to install when this one is too old for the repo.
    pub fn newer(&self) -> Option<&Release> {
        let want = self.want.as_ref()?.release()?;
        let have = self.have.as_ref()?;
        (self.holds() && have.is_older_than(want)).then_some(want)
    }

    /// Why the pin holds a run back. It names no command, since `status --json` carries it.
    pub fn why_held(&self) -> Option<String> {
        const THEN: &str = "a sync you then start by hand can move the timer to it, and if status still says the timer is outdated, turn it on again";
        let (want, have) = (self.want.as_ref()?, self.have.as_ref()?);
        self.holds().then(|| match want {
            Pin::Minimum(want) => format!("the repo needs release {want} or later and this is release {have}; install {want} or a later release; {THEN}"),
            Pin::Exact(want) => format!("the repo pins release {want} and this is release {have}; install {want}; {THEN}"),
            Pin::Unreadable(want) => format!("the repo pins {want}, which release {have} cannot read; fix rig: in rig.yaml, or install the release that wrote it"),
        })
    }

    pub fn dev_warning(&self) -> Option<String> {
        let applies = "and this is a dev build, which applies anyway";
        match (self.verdict, self.want.as_ref()?) {
            (PinVerdict::Dev, Pin::Minimum(want)) => {
                Some(format!("the repo needs release {want} or later {applies}"))
            }
            (PinVerdict::Dev, want @ (Pin::Exact(_) | Pin::Unreadable(_))) => {
                Some(format!("the repo pins release {want} {applies}"))
            }
            (
                PinVerdict::Unpinned
                | PinVerdict::Matches
                | PinVerdict::Mismatch
                | PinVerdict::Satisfied
                | PinVerdict::TooOld,
                _,
            ) => None,
        }
    }
}

#[derive(Clone, Debug, PartialEq, Eq, thiserror::Error)]
pub enum SetPinError {
    #[error("{RIG_FILE}: yaml: {0}")]
    Syntax(#[from] SyntaxError),
    #[error("{RIG_FILE} holds no mapping to add rig: to")]
    NoMapping,
    #[error("{RIG_FILE} is written in a way this edit cannot keep; write {0} there yourself")]
    CannotKeep(String),
}

/// Sets `rig:` in the content of `rig.yaml` and keeps every other line and the comment of its own. It
/// refuses a layout where that would change anything else.
pub fn with_pin(data: &[u8], pin: &Pin) -> Result<Vec<u8>, SetPinError> {
    let mut entry = format!("rig: \"{pin}\"");
    let cannot = SetPinError::CannotKeep(entry.clone());
    let Documents { first: top, .. } = parse(data)?;
    if top.as_ref().is_some_and(|top| top.members().is_none()) {
        return Err(SetPinError::NoMapping);
    }
    let written =
        top.as_ref().and_then(|top| top.members()?.iter().find(|(key, _)| key.name() == "rig"));
    let mut lines: Vec<&[u8]> = data.split_inclusive(|b| *b == b'\n').collect();
    let newline: &[u8] = if data.windows(2).any(|pair| pair == b"\r\n") { b"\r\n" } else { b"\n" };
    let ending = |line: &[u8]| line.iter().rev().take_while(|b| b"\r\n".contains(b)).count();
    let replaced;
    match written {
        None => {
            if lines.last().is_some_and(|last| !last.ends_with(b"\n")) {
                lines.push(newline);
            }
            replaced = [entry.as_bytes(), newline].concat();
            lines.push(&replaced);
        }
        Some((key, value)) => {
            let one_line = key.column == 0 && value.line == key.line && value.is_scalar();
            let line = lines.get_mut(key.line as usize - 1).filter(|_| one_line);
            let Some(line) = line else { return Err(cannot) };
            entry += &comment_after(line, value);
            let (_, end) = line.split_at(line.len() - ending(line));
            replaced = [entry.as_bytes(), end].concat();
            *line = &replaced;
        }
    }
    let out = lines.concat();
    if only_pin_changed(top.as_ref(), &out, pin) { Ok(out) } else { Err(cannot) }
}

/// The comment behind a value on its line, with a space before it.
fn comment_after(line: &[u8], value: &Node) -> String {
    let line = String::from_utf8_lossy(line);
    let line = line.strip_prefix('\u{feff}').unwrap_or(&line);
    let after: String = line.chars().skip(value.end).collect();
    let comment = after.trim();
    if comment.starts_with('#') { format!(" {comment}") } else { String::new() }
}

fn only_pin_changed(before: Option<&Node>, after: &[u8], pin: &Pin) -> bool {
    let Ok(Documents { first: Some(after), .. }) = parse(after) else { return false };
    let others = |node: &Node| -> Vec<(Node, Node)> {
        node.members()
            .unwrap_or_default()
            .iter()
            .filter(|(key, _)| key.name() != "rig")
            .cloned()
            .collect()
    };
    let pinned = matches!(
        after.get("rig").map(|node| &node.data),
        Some(NodeData::Scalar { text, style: ScalarStyle::DoubleQuoted }) if *text == pin.to_string()
    );
    pinned && after.is_settled() && before.map(&others).unwrap_or_default() == others(&after)
}
