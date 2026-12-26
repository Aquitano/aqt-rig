use std::collections::HashMap;
use std::fs;
use std::io::{self, ErrorKind};
use std::path::{Path, PathBuf};

use rig_native::atomic::write_private;
use rig_native::if_there;

use crate::problem::{ConfigError, Problem, Problems};
use crate::repo::expand_home;
use crate::text::{quote, reason};
use crate::url::check_report_url;
use crate::yaml::{self, Entry, Fields, Node, Reader, SyntaxError, write};

/// Assigns profiles to machines by id.
pub const MACHINES_FILE: &str = "machines.yaml";

/// What this machine's machine.yaml says.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Machine {
    pub repo: Option<PathBuf>,
    pub profile: Option<String>,
    /// Names it in machines.yaml and in its reports.
    pub id: Option<String>,
    /// Where it sends its status: https anywhere, or http on this machine.
    pub report_url: Option<String>,
    /// It neither installs nor runs the extensions of the repo.
    pub extensions_off: bool,
    /// The absolute path of an SSH allowed signers file. Sync then takes in a change to config only
    /// when a key in it signed the change.
    pub signers: Option<PathBuf>,
    /// The timer's sync may install the newer release a repo pins.
    pub self_upgrade: bool,
}

pub fn machine_file(home: &Path) -> PathBuf {
    home.join(".config").join("aqt-rig").join("machine.yaml")
}

/// Holds the token a report sends, which no output shows.
pub fn report_token_file(home: &Path) -> PathBuf {
    home.join(".config").join("aqt-rig").join("report.token")
}

pub fn save_report_token(home: &Path, token: &[u8]) -> io::Result<()> {
    write_settings(&report_token_file(home), token)
}

/// Only the user may read the file, also in a `~/.config` that others can look into. A link stays, and
/// the file it leads to is written.
fn write_settings(file: &Path, data: &[u8]) -> io::Result<()> {
    let mut folders = fs::DirBuilder::new();
    folders.recursive(true);
    #[cfg(unix)]
    std::os::unix::fs::DirBuilderExt::mode(&mut folders, 0o750);
    file.parent().map_or(Ok(()), |folder| folders.create(folder))?;
    write_private(&settings_target(file)?, data)
}

/// Follows the links at `file` to the file they lead to, which need not be there yet. Its folder has to
/// be: no one asked for one behind a link.
fn settings_target(file: &Path) -> io::Result<PathBuf> {
    const MOST_LINKS: usize = 40;
    let no_file = || io::Error::other("it is a link to something that is no file");
    let mut at = file.to_path_buf();
    for _ in 0..MOST_LINKS {
        match if_there(at.symlink_metadata())? {
            Some(info) if info.is_symlink() => {}
            Some(info) if at != file && !info.is_file() => return Err(no_file()),
            Some(_) | None => return Ok(at),
        }
        let to = fs::read_link(&at)?;
        // Path drops a dot at the end, and with it that the text names a folder.
        let text = to.as_os_str().to_string_lossy();
        if matches!(text.rsplit(std::path::is_separator).next(), None | Some("" | "." | "..")) {
            return Err(no_file());
        }
        let to = at.parent().unwrap_or(&at).join(&to);
        let (Some(folder), Some(name)) = (to.parent(), to.file_name()) else {
            return Err(no_file());
        };
        let folder = if_there(fs::canonicalize(folder))?.ok_or_else(|| {
            io::Error::other(
                "it is a link into a folder that does not exist; create that folder or remove the link",
            )
        })?;
        at = folder.join(name);
    }
    Err(io::Error::other("it is a link that leads back to itself"))
}

#[derive(Clone, Debug, PartialEq, Eq, thiserror::Error)]
#[error("{0} is not a machine id: 1 to 64 letters, digits, dots, dashes or underscores")]
pub struct BadId(String);

pub fn check_id(id: &str) -> Result<(), BadId> {
    let valid = |b: u8| b.is_ascii_alphanumeric() || b"._-".contains(&b);
    if (1..=64).contains(&id.len()) && id.bytes().all(valid) {
        Ok(())
    } else {
        Err(BadId(id.into()))
    }
}

impl Machine {
    /// Reads machine.yaml. A missing file says nothing. Any problem is an error, so that no command
    /// runs on a machine whose settings it could not read.
    pub fn load(home: &Path) -> Result<Self, ConfigError> {
        let file = machine_file(home);
        if fs::metadata(&file).is_err_and(|error| error.kind() == ErrorKind::NotFound) {
            return Ok(Self::default());
        }
        let mut found = Problems::default();
        let path = file.to_string_lossy();
        let mut reader = Reader::new(&path, &mut found);
        let data = reader.read(&file);
        // aqt-rig never writes an empty one, so a write that was cut off left it, and the settings it held
        // are gone.
        if data.as_ref().is_some_and(|data| data.trim_ascii().is_empty()) {
            reader.add(0, "is empty, so the settings of this machine are lost; write them again, signers and id included, or remove the file and run aqt-rig init");
        }
        let documents = data.and_then(|data| reader.parse(&data));
        let top = reader.settings(documents);
        let keys = ["repo", "profile", "id", "report", "extensions", "signers", "self_upgrade"];
        let fields = reader.mapping(top.as_ref(), &keys);
        let repo = reader.within("repo").bytes(fields.get("repo").copied());
        let profile = reader.within("profile").text(fields.get("profile").copied());
        let machine = Self {
            repo: repo
                .filter(|repo| !repo.is_empty())
                .map(|repo| expand_home(&path_of(repo), home)),
            profile: profile.filter(|profile| !profile.is_empty()),
            id: read_id(&fields, &mut reader),
            report_url: read_report(&fields, &mut reader),
            extensions_off: read_switch("extensions", &fields, &mut reader) == Some(false),
            self_upgrade: read_switch("self_upgrade", &fields, &mut reader) == Some(true),
            signers: read_signers(&fields, home, &mut reader),
        };
        Ok(found.or(machine)?)
    }

    /// Writes machine.yaml and says whether that changed it.
    pub fn save(&self, home: &Path) -> io::Result<bool> {
        let text = |text: &str| Entry::Text(text.into());
        let mut fields = Vec::new();
        if self.extensions_off {
            fields.push(("extensions", text("off")));
        }
        fields.extend(self.id.as_deref().map(|id| ("id", text(id))));
        fields.push(("profile", text(self.profile.as_deref().unwrap_or_default())));
        fields.push(("repo", Entry::Text(self.repo.as_deref().map_or_else(Vec::new, bytes_of))));
        fields.extend(
            self.report_url
                .as_deref()
                .map(|url| ("report", Entry::Mapping(vec![("url", text(url))]))),
        );
        if self.self_upgrade {
            fields.push(("self_upgrade", text("on")));
        }
        fields.extend(self.signers.as_deref().map(|path| ("signers", Entry::Text(bytes_of(path)))));
        let data = write(Entry::Mapping(fields)).map_err(io::Error::other)?;
        let file = machine_file(home);
        if fs::read(&file).is_ok_and(|old| old == data) {
            return Ok(false);
        }
        write_settings(&file, &data)?;
        Ok(true)
    }
}

#[cfg(unix)]
fn path_of(bytes: Vec<u8>) -> PathBuf {
    <std::ffi::OsString as std::os::unix::ffi::OsStringExt>::from_vec(bytes).into()
}

#[cfg(unix)]
fn bytes_of(path: &Path) -> Vec<u8> {
    std::os::unix::ffi::OsStrExt::as_bytes(path.as_os_str()).into()
}

#[cfg(not(unix))]
fn path_of(bytes: Vec<u8>) -> PathBuf {
    String::from_utf8_lossy(&bytes).into_owned().into()
}

#[cfg(not(unix))]
fn bytes_of(path: &Path) -> Vec<u8> {
    path.to_string_lossy().into_owned().into_bytes()
}

fn read_id(fields: &Fields<'_>, reader: &mut Reader<'_>) -> Option<String> {
    let node = fields.get("id")?;
    let mut reader = reader.within("id");
    if node.is_null() {
        reader.add(node.line, "has no value; write this machine's id or remove the line");
    }
    let id = reader.text(Some(node))?;
    if let Err(error) = check_id(&id) {
        reader.add(node.line, error);
    }
    Some(id)
}

fn read_report(fields: &Fields<'_>, reader: &mut Reader<'_>) -> Option<String> {
    let node = fields.get("report").filter(|node| !node.is_null())?;
    let mut reader = reader.within("report");
    let report = reader.mapping(Some(node), &["url"]);
    let written = report.get("url").copied();
    let url = reader.within("url").text(written);
    match &url {
        None => reader.add(node.line, "url is missing"),
        Some(url) => {
            if let Err(error) = check_report_url(url) {
                reader.within("url").add(written.map_or(0, |node| node.line), error);
            }
        }
    }
    url
}

/// Reads a setting that is on or off.
fn read_switch(key: &str, fields: &Fields<'_>, reader: &mut Reader<'_>) -> Option<bool> {
    let node = fields.get(key)?;
    let mut reader = reader.within(key);
    let value = if node.is_null() { String::new() } else { reader.text(Some(node))? };
    match value.as_str() {
        "on" => Some(true),
        "off" => Some(false),
        _ => {
            reader.add(node.line, format_args!("{} is neither on nor off", quote(&value)));
            None
        }
    }
}

/// Reads the path of the signers file, which no command may take from the folder it starts in.
fn read_signers(fields: &Fields<'_>, home: &Path, reader: &mut Reader<'_>) -> Option<PathBuf> {
    let node = fields.get("signers")?;
    let mut reader = reader.within("signers");
    let written = if node.is_null() { Vec::new() } else { reader.bytes(Some(node))? };
    let path = expand_home(&path_of(written.clone()), home);
    if !path.is_absolute() {
        let written = quote(&String::from_utf8_lossy(&written));
        reader.add(
            node.line,
            format_args!("{written} is not an absolute path or one that starts with ~/"),
        );
    }
    Some(path)
}

/// One entry of machines.yaml. Its problems stop only the machine it names.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Assignment {
    /// Empty when the entry names no machine as it should.
    pub id: String,
    pub profile: String,
    pub line: u32,
    pub problems: Problems,
}

/// What machines.yaml holds, or why it cannot be read. `None` is no such file.
pub(crate) type MachinesData = Option<Result<Vec<u8>, String>>;

pub(crate) fn read_machines(repo: &Path) -> MachinesData {
    let file = repo.join(MACHINES_FILE);
    file.is_file().then(|| fs::read(&file).map_err(|error| reason(&error)))
}

/// Reads machines.yaml entry by entry. A file that does not parse is a problem in `found`, which
/// stops every machine.
pub(crate) fn read_assignments(data: &MachinesData, found: &mut Problems) -> Vec<Assignment> {
    let mut reader = Reader::new(MACHINES_FILE, found);
    let documents = match data {
        None => return Vec::new(),
        Some(Ok(data)) => reader.parse(data),
        Some(Err(why)) => {
            reader.add(0, format_args!("cannot be read: {why}"));
            None
        }
    };
    assignments(documents.and_then(|documents| documents.first).as_ref(), found)
}

/// The line and the profile of every entry without a problem in what machines.yaml holds. `None` is a
/// file with no entries at all, such as one with only comments.
pub fn assigned_profiles(data: &[u8]) -> Result<Option<Vec<(u32, String)>>, SyntaxError> {
    let top = yaml::parse(data)?.first;
    let entries = assignments(top.as_ref(), &mut Problems::default()).into_iter();
    let entries = entries.filter(|entry| entry.problems.is_empty());
    Ok(top.is_some().then(|| entries.map(|entry| (entry.line, entry.profile)).collect()))
}

fn assignments(top: Option<&Node>, found: &mut Problems) -> Vec<Assignment> {
    const ONE_PROFILE: &str = "an entry is a machine id and a profile, with no anchor or alias";
    let mut reader = Reader::new(MACHINES_FILE, found);
    let mut seen: HashMap<&str, usize> = HashMap::new();
    let mut assignments: Vec<Assignment> = Vec::new();
    for (key, value) in reader.members(top) {
        let (mut id, line) = (key.name(), key.line);
        let mut problems = Problems::default();
        let mut add = |message: String| problems.0.push(Problem::new(MACHINES_FILE, line, message));
        let mut profile = None;
        if !key.is_scalar() || key.is_anchored() {
            add(format!("{id}: {ONE_PROFILE}"));
            id = "";
        } else if let Some(first) = seen.get(id).and_then(|first| assignments.get_mut(*first)) {
            let message = format!("{id} is assigned again; line {} assigns it too", first.line);
            first.problems.0.push(Problem::new(MACHINES_FILE, line, message));
            continue;
        } else {
            seen.insert(id, assignments.len());
            if let Err(error) = check_id(id) {
                add(error.to_string());
            }
            if value.is_anchored() {
                add(format!("{id}: {ONE_PROFILE}"));
            } else {
                let mut reader = Reader::new(MACHINES_FILE, &mut problems);
                let mut reader = reader.within(id);
                profile = reader.text(Some(value)).filter(|profile| !profile.is_empty());
                if profile.is_none() && problems.is_empty() {
                    let message = format!("{id}: names no profile");
                    problems.0.push(Problem::new(MACHINES_FILE, line, message));
                }
            }
        }
        let profile = profile.unwrap_or_default();
        assignments.push(Assignment { id: id.into(), profile, line, problems });
    }
    assignments
}
