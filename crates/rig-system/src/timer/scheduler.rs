//! What each scheduler reads and is told. Nothing here depends on the system this runs on.

use std::path::{Path, PathBuf};

use super::Job;
use crate::programs::Call;
use crate::report::COLLECT_LIMIT;

/// One file of a job's definition.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct JobFile {
    pub path: PathBuf,
    pub data: Vec<u8>,
}

/// The scheduler of one operating system.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Scheduler {
    /// Runs the job as a oneshot service that a timer of the user's systemd starts. The timer fires a
    /// minute after it starts, so also a minute after each login or boot, and a machine that was off
    /// catches up.
    Systemd { units: PathBuf },
    /// Loads the job as an agent in the user's GUI domain. It also runs when it loads, at login.
    Launchd { agents: PathBuf, domain: String },
    /// Registers a task of the current user with an interactive logon, so git reaches the remote with
    /// the ssh-agent and credential manager of a terminal. `conhost.exe --headless` gives aqt-rig a
    /// console without a window. A console program started directly opens one on every run.
    WindowsTasks { folder: PathBuf, conhost: String },
}

/// The exit codes that say a scheduler has no such job. Any other one means it could not be asked.
pub enum NoSuchJob {
    Codes(&'static [i32]),
    AnyCode,
}

impl NoSuchJob {
    pub fn is(&self, code: i32) -> bool {
        match self {
            Self::Codes(codes) => codes.contains(&code),
            Self::AnyCode => code > 0,
        }
    }
}

/// Stands for the binary in a definition. No encoding changes it.
const BINARY: &str = "aqt-rig-binary";

impl Scheduler {
    pub fn files(&self, name: &str, job: &Job) -> Vec<JobFile> {
        let file = |folder: &Path, end: &str, data: Vec<u8>| JobFile {
            path: folder.join(format!("{name}.{end}")),
            data,
        };
        match self {
            Self::Systemd { units } => vec![
                file(units, "service", service(job).into()),
                file(units, "timer", timer(job).into()),
            ],
            Self::Launchd { agents, .. } => vec![file(agents, "plist", plist(name, job).into())],
            Self::WindowsTasks { folder, conhost } => {
                vec![file(folder, "xml", utf16(&task(conhost, job)))]
            }
        }
    }

    /// The binary that `found`, the files on disk, run, when they are the files of `job` in all but
    /// that.
    pub fn binary(&self, name: &str, job: &Job, found: &[JobFile]) -> Option<String> {
        let marked = self.files(name, &Job { binary: BINARY.into(), ..job.clone() });
        let binary = marked.iter().zip(found).find_map(|(marked, found)| {
            let (marked, found) = (self.text(&marked.data)?, self.text(&found.data)?);
            let (before, after) = marked.split_once(BINARY)?;
            let written = found.strip_prefix(before)?.strip_suffix(after)?;
            Some(match self {
                Self::Systemd { .. } => from_systemd(written),
                Self::Launchd { .. } => unescaped(written),
                Self::WindowsTasks { .. } => from_windows(&unescaped(written)),
            })
        })?;
        let named = Job { binary: binary.clone(), ..job.clone() };
        (self.files(name, &named) == found).then_some(binary)
    }

    fn text(&self, data: &[u8]) -> Option<String> {
        match self {
            Self::Systemd { .. } | Self::Launchd { .. } => String::from_utf8(data.into()).ok(),
            Self::WindowsTasks { .. } => {
                let units = data.as_chunks().0.iter().map(|pair| u16::from_le_bytes(*pair));
                String::from_utf16(&units.collect::<Vec<_>>()).ok()
            }
        }
    }

    pub fn ask(&self, name: &str) -> (Call<'static>, NoSuchJob) {
        match self {
            // 3 is a unit that is not active, and 4 is no such unit.
            Self::Systemd { .. } => {
                let args = ["is-active", "--quiet", &format!("{name}.timer")];
                (systemctl(&args), NoSuchJob::Codes(&[3, 4]))
            }
            // launchctl documents no exit code for a service it cannot find.
            Self::Launchd { domain, .. } => {
                (launchctl(&["print", &format!("{domain}/{name}")]), NoSuchJob::AnyCode)
            }
            // schtasks says 1 for most other failures too. Its message is translated, so the code is
            // all there is to go on.
            Self::WindowsTasks { .. } => {
                (schtasks(&["/Query", "/TN", name]), NoSuchJob::Codes(&[1]))
            }
        }
    }

    /// Loads a job whose files are written, in place of the version that `is_loaded`.
    pub fn load(&self, name: &str, files: &[JobFile], is_loaded: bool) -> Vec<Call<'static>> {
        let definition = files.first().map(|file| file.path.as_os_str()).unwrap_or_default();
        match self {
            Self::Systemd { .. } => {
                let timer = format!("{name}.timer");
                vec![
                    systemctl(&["daemon-reload"]),
                    systemctl(&["enable", &timer]),
                    systemctl(&["restart", &timer]),
                ]
            }
            Self::Launchd { domain, .. } => {
                // bootstrap refuses an agent that is loaded.
                let mut calls = self.unload(name, is_loaded);
                let mut bootstrap = launchctl(&["bootstrap", domain]);
                bootstrap.args.push(definition.into());
                calls.push(bootstrap);
                calls
            }
            Self::WindowsTasks { .. } => {
                let mut create = schtasks(&["/Create", "/TN", name, "/XML"]);
                create.args.extend([definition.into(), "/F".into()]);
                vec![create]
            }
        }
    }

    /// Unloads a job that is loaded or still has files.
    pub fn unload(&self, name: &str, is_loaded: bool) -> Vec<Call<'static>> {
        match self {
            // A timer that is enabled but stopped would leave its link in timers.target.wants.
            Self::Systemd { .. } => {
                vec![systemctl(&["disable", "--now", &format!("{name}.timer")])]
            }
            Self::Launchd { domain, .. } if is_loaded => {
                vec![launchctl(&["bootout", &format!("{domain}/{name}")])]
            }
            Self::WindowsTasks { .. } if is_loaded => {
                vec![schtasks(&["/Delete", "/TN", name, "/F"])]
            }
            Self::Launchd { .. } | Self::WindowsTasks { .. } => Vec::new(),
        }
    }

    /// Runs once the files of a job are gone.
    pub fn forget(&self) -> Vec<Call<'static>> {
        match self {
            Self::Systemd { .. } => vec![systemctl(&["daemon-reload"])],
            Self::Launchd { .. } | Self::WindowsTasks { .. } => Vec::new(),
        }
    }
}

/// Asks for the command that systemd loaded, with every drop-in applied.
pub fn show_command(name: &str) -> Call<'static> {
    systemctl(&["show", &format!("{name}.service"), "--property=ExecStart"])
}

/// Whether systemd shows another command than that of `job`. It joins the arguments with spaces and
/// leaves `$$` as the unit file has it.
pub fn is_other_command(shown: &str, job: &Job) -> bool {
    let own = format!("argv[]={} ;", job.args().join(" ").replace('$', "$$"));
    shown.contains("argv[]=") && !shown.contains(&own)
}

fn systemctl(args: &[&str]) -> Call<'static> {
    scheduler("systemctl", ["--user"].iter().chain(args))
}

fn launchctl(args: &[&str]) -> Call<'static> {
    scheduler("launchctl", args)
}

fn schtasks(args: &[&str]) -> Call<'static> {
    scheduler("schtasks", args)
}

/// Every call of a scheduler starts here, so none can hold up a run for longer than its limit.
fn scheduler<'a>(program: &str, args: impl IntoIterator<Item = &'a &'a str>) -> Call<'static> {
    Call::new(program, args).within(Some(COLLECT_LIMIT))
}

fn service(job: &Job) -> String {
    let command = job.args().map(for_systemd).join(" ");
    format!("[Unit]\nDescription=aqt-rig sync\n\n[Service]\nType=oneshot\nExecStart={command}\n")
}

fn timer(job: &Job) -> String {
    let seconds = job.every.as_secs();
    format!(
        "[Unit]\nDescription=Run aqt-rig sync\n\n[Timer]\nOnActiveSec=1min\nOnUnitActiveSec={seconds}s\n\n[Install]\nWantedBy=timers.target\n"
    )
}

/// Quotes an argument of ExecStart, where `%` and `$` are expanded.
fn for_systemd(arg: &str) -> String {
    let arg = arg.replace('%', "%%").replace('$', "$$");
    if arg.is_empty() || arg.contains([' ', '\t', '"', '\'', '\\', ';']) {
        format!("\"{}\"", arg.replace('\\', "\\\\").replace('"', "\\\""))
    } else {
        arg
    }
}

fn from_systemd(written: &str) -> String {
    let inner = written.strip_prefix('"').and_then(|rest| rest.strip_suffix('"'));
    let arg = match inner {
        Some(inner) => inner.replace("\\\"", "\"").replace("\\\\", "\\"),
        None => written.into(),
    };
    arg.replace("%%", "%").replace("$$", "$")
}

fn plist(name: &str, job: &Job) -> String {
    let args: String = job
        .args()
        .iter()
        .map(|arg| format!("\t\t<string>{}</string>\n", escape_xml(arg)))
        .collect();
    let (name, seconds) = (escape_xml(name), job.every.as_secs());
    format!(
        r#"<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>{name}</string>
	<key>ProgramArguments</key>
	<array>
{args}	</array>
	<key>ProcessType</key>
	<string>Background</string>
	<key>StartInterval</key>
	<integer>{seconds}</integer>
	<key>RunAtLoad</key>
	<true/>
</dict>
</plist>
"#
    )
}

/// StartWhenAvailable runs a start the machine missed while it was off.
fn task(conhost: &str, job: &Job) -> String {
    let arguments = escape_xml(&format!("--headless {}", job.args().map(for_windows).join(" ")));
    let (conhost, minutes) = (escape_xml(conhost), job.every.as_secs() / 60);
    format!(
        r#"<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.4" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>aqt-rig sync</Description>
  </RegistrationInfo>
  <Triggers>
    <TimeTrigger>
      <StartBoundary>2026-01-01T00:00:00</StartBoundary>
      <Repetition>
        <Interval>PT{minutes}M</Interval>
      </Repetition>
    </TimeTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author">
      <LogonType>InteractiveToken</LogonType>
      <RunLevel>LeastPrivilege</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <StartWhenAvailable>true</StartWhenAvailable>
    <ExecutionTimeLimit>PT2H</ExecutionTimeLimit>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>{conhost}</Command>
      <Arguments>{arguments}</Arguments>
    </Exec>
  </Actions>
</Task>
"#
    )
}

/// The only encoding schtasks reads, with Windows line ends.
fn utf16(text: &str) -> Vec<u8> {
    let text = format!("\u{feff}{}", text.replace('\n', "\r\n"));
    text.encode_utf16().flat_map(u16::to_le_bytes).collect()
}

/// Quotes an argument the way Windows programs split their command line.
fn for_windows(arg: &str) -> String {
    if !arg.is_empty() && !arg.contains([' ', '\t', '"']) {
        return arg.into();
    }
    let mut out = String::from("\"");
    let mut backslashes = 0;
    for letter in arg.chars() {
        match letter {
            '\\' => backslashes += 1,
            '"' => {
                out.extend(std::iter::repeat_n('\\', backslashes + 1));
                backslashes = 0;
            }
            _ => backslashes = 0,
        }
        out.push(letter);
    }
    out.extend(std::iter::repeat_n('\\', backslashes));
    out.push('"');
    out
}

fn from_windows(written: &str) -> String {
    let inner = written.strip_prefix('"').and_then(|rest| rest.strip_suffix('"'));
    let Some(inner) = inner else { return written.into() };
    let mut out = String::new();
    let mut backslashes = 0;
    for letter in inner.chars() {
        if letter == '\\' {
            backslashes += 1;
            continue;
        }
        let kept = if letter == '"' { backslashes / 2 } else { backslashes };
        out.extend(std::iter::repeat_n('\\', kept));
        out.push(letter);
        backslashes = 0;
    }
    out.extend(std::iter::repeat_n('\\', backslashes / 2));
    out
}

const ESCAPES: [(char, &str); 7] = [
    ('"', "&#34;"),
    ('\'', "&#39;"),
    ('&', "&amp;"),
    ('<', "&lt;"),
    ('>', "&gt;"),
    ('\t', "&#x9;"),
    ('\r', "&#xD;"),
];

/// Text as it stands inside an XML element.
pub fn escape_xml(text: &str) -> String {
    let mut out = String::with_capacity(text.len());
    for letter in text.chars() {
        match ESCAPES.iter().find(|(special, _)| *special == letter) {
            Some((_, escape)) => out.push_str(escape),
            // XML has no way to write these.
            None if matches!(letter, '\0'..='\u{1f}' | '\u{fffe}' | '\u{ffff}') => {
                out.push('\u{fffd}');
            }
            None => out.push(letter),
        }
    }
    out
}

fn unescaped(text: &str) -> String {
    let specials = ESCAPES.iter().filter(|(special, _)| *special != '&');
    specials
        .fold(text.to_owned(), |text, (special, escape)| text.replace(escape, &special.to_string()))
        .replace("&amp;", "&")
}
