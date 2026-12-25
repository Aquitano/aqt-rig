//! The worker as a service of the current user, which the system starts at login and starts again.

use std::fs;
use std::io;
use std::path::{Path, PathBuf};
use std::thread;
use std::time::{Duration, Instant};

use rig_native::atomic::{with_suffix, write_private};
use rig_native::if_there;
use rig_native::lock::{Lock, LockError};
use rig_system::{Call, CallError, Programs, Why};
use rig_worker::{ActivationError, Digest, ManagedWorker, Policy, PolicyError};

const NAME: &str = "argus-worker";
const LIMIT: Duration = Duration::from_secs(30);
/// How long a stopped worker has to report the jobs that ended with it.
const EXIT_LIMIT: Duration = Duration::from_mins(2);

/// Runs before every script for the Task Scheduler. A lookup that fails is an error and does not count
/// as a missing task.
const TASK: &str = r"$ErrorActionPreference = 'Stop'
$conhost = Join-Path $env:SystemRoot 'System32\conhost.exe'
$task = Get-ScheduledTask -TaskPath '\' -TaskName $name -ErrorAction SilentlyContinue -ErrorVariable lookup
if ($lookup -and $lookup[0].CategoryInfo.Category -ne 'ObjectNotFound') { throw $lookup[0] }";

/// What to do with the registration.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Registration {
    Install,
    Status,
    Uninstall,
}

/// Who runs the service.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Manager {
    Systemd,
    /// launchd, for the user with this number.
    Launchd(u32),
    /// The current user's Windows Task Scheduler registration.
    TaskScheduler,
}

impl Manager {
    pub fn current() -> Option<Self> {
        #[cfg(target_os = "macos")]
        return Some(Self::Launchd(rustix::process::getuid().as_raw()));
        #[cfg(target_os = "linux")]
        return Some(Self::Systemd);
        #[cfg(windows)]
        return Some(Self::TaskScheduler);
    }
}

#[derive(Debug, thiserror::Error)]
pub enum ServiceError {
    #[error("service paths cannot contain line breaks")]
    LineBreak,
    #[error("a service path is not UTF-8: {0}")]
    NotText(PathBuf),
    #[error("ARGUS_POLICY is not valid UTF-8")]
    PolicyEnvironment,
    #[error("Argus policy differs from the profile")]
    PolicyMismatch,
    #[error("{what} {path}: {source}")]
    Disk { what: &'static str, path: PathBuf, source: io::Error },
    #[error(transparent)]
    Policy(#[from] PolicyError),
    #[error(transparent)]
    Activation(#[from] ActivationError),
    #[error(transparent)]
    Inactive(#[from] rig_worker::Inactive),
    #[error("{installed} differs from the running worker {running}")]
    OtherWorker { installed: PathBuf, running: PathBuf },
    #[error("service missing or out of date: {0}")]
    OtherDefinition(PathBuf),
    #[error("the worker is not running")]
    NotRunning,
    #[error("{what}: {source}")]
    Waited { what: &'static str, source: Box<ServiceError> },
    #[error(transparent)]
    Lock(#[from] LockError),
    #[error(transparent)]
    Call(#[from] CallError),
}

fn disk(what: &'static str, path: &Path) -> impl FnOnce(io::Error) -> ServiceError {
    move |source| ServiceError::Disk { what, path: path.into(), source }
}

/// The registration of one config. Installing copies `binary`, the running program, to a place of
/// its own.
pub struct Service<'a> {
    pub home: &'a Path,
    pub config: &'a Path,
    pub binary: &'a Path,
    pub is_managed: bool,
    pub manager: Manager,
    pub programs: &'a dyn Programs,
    /// Exact policy bytes Rig used to create the service step, when it supplied them.
    pub expected_policy: Option<&'a [u8]>,
}

impl Service<'_> {
    pub fn manage(&self, registration: Registration) -> Result<(), ServiceError> {
        for path in [self.config, &self.installed()] {
            let text = path.to_str().ok_or_else(|| ServiceError::NotText(path.into()))?;
            if text.contains(['\n', '\r']) {
                return Err(ServiceError::LineBreak);
            }
        }
        if !self.is_managed && registration != Registration::Uninstall {
            rig_worker::Standalone::new(self.config.into()).check()?;
        }
        match registration {
            Registration::Install => {
                let policy = self.policy()?;
                let withdrawn = self.withdraw()?;
                self.install()?;
                if let Some(withdrawn) = withdrawn {
                    let binary = self.installed_source()?;
                    withdrawn.publish(&policy, &Digest::of(&binary))?;
                }
                Ok(())
            }
            Registration::Status => self.status(),
            Registration::Uninstall => {
                self.withdraw()?;
                self.uninstall()
            }
        }
    }

    /// Closes admission before a service or its installed executable changes. A managed worker is
    /// published again only after installation succeeds. Leaving it withdrawn on an error keeps an
    /// old process from accepting work while its registration is being repaired.
    fn withdraw(&self) -> Result<Option<rig_worker::Withdrawn>, ServiceError> {
        self.is_managed
            .then(|| ManagedWorker::new(self.config.to_owned()).withdraw())
            .transpose()
            .map_err(ServiceError::from)
    }

    pub fn installed(&self) -> PathBuf {
        let name = if cfg!(windows) { format!("{NAME}.exe") } else { NAME.into() };
        self.home.join(".local/share/argus").join(name)
    }

    /// The file that registers the service, and what it says.
    pub fn definition(&self) -> (PathBuf, String) {
        let (installed, config) = (self.installed(), self.config.to_string_lossy());
        let installed = installed.to_string_lossy();
        let managed = if self.is_managed { Some("--managed") } else { None };
        match self.manager {
            Manager::Systemd => {
                let managed = managed.map(|flag| format!(" {flag}")).unwrap_or_default();
                let (installed, config) = (for_systemd(&installed), for_systemd(&config));
                let unit = format!(
                    "[Unit]\nDescription=Argus worker\n\n[Service]\nExecStart={installed} --config {config}{managed} run\nRestart=always\nRestartSec=5s\n\n[Install]\nWantedBy=default.target\n"
                );
                (self.home.join(".config/systemd/user").join(format!("{NAME}.service")), unit)
            }
            Manager::Launchd(_) => {
                let args = [&*installed, "--config", &*config].into_iter().chain(managed);
                let args: String = args
                    .chain(["run"])
                    .map(|arg| format!("<string>{}</string>", rig_system::escape_xml(arg)))
                    .collect();
                (self.home.join("Library/LaunchAgents").join(format!("{NAME}.plist")), plist(&args))
            }
            Manager::TaskScheduler => (
                self.home.join(".config/argus").join(format!("{NAME}.task")),
                self.task_arguments(),
            ),
        }
    }

    /// Whether the installed file is the running program, or a copy of it.
    fn matching_source(&self) -> Result<Option<Vec<u8>>, ServiceError> {
        let installed = self.installed();
        let running =
            fs::read(self.binary).map_err(disk("read the running worker", self.binary))?;
        let placed = if_there(fs::read(&installed))
            .map_err(disk("read the installed worker", &installed))?;
        Ok(placed.is_some_and(|placed| placed == running).then_some(running))
    }

    fn status(&self) -> Result<(), ServiceError> {
        let binary = self.installed_source()?;
        if self.is_managed || self.expected_policy.is_some() {
            let policy = self.policy()?;
            if self.is_managed {
                ManagedWorker::new(self.config.to_owned()).active(&policy, &Digest::of(&binary))?;
            }
        }
        if matches!(self.manager, Manager::TaskScheduler) {
            return self.task_status();
        }
        let (path, definition) = self.definition();
        if !self.found(&path)?.is_some_and(|found| found == definition.as_bytes()) {
            return Err(ServiceError::OtherDefinition(path));
        }
        match self.manager {
            Manager::Systemd => {
                self.systemctl(&["is-enabled", "--quiet", NAME])?;
                self.systemctl(&["is-active", "--quiet", NAME])
            }
            Manager::Launchd(uid) => self.call("launchctl", &["print", &target(uid)]),
            Manager::TaskScheduler => self.task_status(),
        }
    }

    fn policy(&self) -> Result<Policy, ServiceError> {
        let config = fs::read(self.config).map_err(disk("read", self.config))?;
        if self.expected_policy.is_some_and(|expected| expected != config) {
            return Err(ServiceError::PolicyMismatch);
        }
        Ok(Policy::parse(&config, self.config, self.home)?)
    }

    /// Reads the running source and verifies the installed copy is exactly the same before a
    /// managed activation is published.
    fn installed_source(&self) -> Result<Vec<u8>, ServiceError> {
        self.matching_source()?.ok_or_else(|| ServiceError::OtherWorker {
            installed: self.installed(),
            running: self.binary.into(),
        })
    }

    fn install(&self) -> Result<(), ServiceError> {
        if matches!(self.manager, Manager::TaskScheduler) {
            return self.install_task();
        }
        if self.matching_source()?.is_none() {
            self.place()?;
        }
        let (path, definition) = self.definition();
        let found = self.found(&path)?;
        let is_changed = found.as_deref() != Some(definition.as_bytes());
        if is_changed {
            write_private(&path, definition.as_bytes()).map_err(disk("write", &path))?;
        }
        let started = match self.manager {
            Manager::Systemd => self.enable(is_changed),
            Manager::Launchd(uid) => self.bootstrap(uid, &path, is_changed),
            Manager::TaskScheduler => Err(ServiceError::OtherDefinition(path.clone())),
        };
        if started.is_err() && found.is_none() {
            // A definition left behind would start a worker at the next login. The first error is the
            // one to report.
            let _ = self.uninstall();
            let _ = fs::remove_file(&path);
        }
        started
    }

    /// Renames a copy of the program into place. A worker that runs the old file goes on with it, and
    /// sees that another one took its place.
    fn place(&self) -> Result<(), ServiceError> {
        self.put(&self.stage()?)
    }

    fn put(&self, staged: &Path) -> Result<(), ServiceError> {
        let installed = self.installed();
        fs::rename(staged, &installed).map_err(disk("install", &installed))
    }

    fn stage(&self) -> Result<PathBuf, ServiceError> {
        let staged = with_suffix(&self.installed(), ".new");
        let program =
            fs::read(self.binary).map_err(disk("read the running worker", self.binary))?;
        write_private(&staged, &program).map_err(disk("write", &staged))?;
        #[cfg(unix)]
        fs::set_permissions(&staged, std::os::unix::fs::PermissionsExt::from_mode(0o700))
            .map_err(disk("make executable", &staged))?;
        Ok(staged)
    }

    fn uninstall(&self) -> Result<(), ServiceError> {
        if matches!(self.manager, Manager::TaskScheduler) {
            return self.uninstall_task();
        }
        let (path, _) = self.definition();
        if self.found(&path)?.is_none() {
            return Ok(());
        }
        match self.manager {
            Manager::Systemd => self.systemctl(&["disable", "--now", NAME])?,
            Manager::Launchd(uid) if self.is_loaded(uid)? => {
                self.call("launchctl", &["bootout", &target(uid)])?;
            }
            Manager::Launchd(_) => {}
            Manager::TaskScheduler => {}
        }
        fs::remove_file(&path).map_err(disk("remove", &path))?;
        match self.manager {
            Manager::Systemd => self.systemctl(&["daemon-reload"]),
            Manager::Launchd(_) => Ok(()),
            Manager::TaskScheduler => Ok(()),
        }
    }

    fn found(&self, path: &Path) -> Result<Option<Vec<u8>>, ServiceError> {
        if_there(fs::read(path)).map_err(disk("read", path))
    }

    /// Leaves an active service with an unchanged unit alone: its worker starts again by itself once
    /// the installed file was replaced.
    fn enable(&self, is_changed: bool) -> Result<(), ServiceError> {
        if !is_changed {
            return self.systemctl(&["enable", "--now", NAME]);
        }
        self.systemctl(&["daemon-reload"])?;
        self.systemctl(&["enable", NAME])?;
        self.systemctl(&["restart", NAME])
    }

    fn bootstrap(&self, uid: u32, path: &Path, is_changed: bool) -> Result<(), ServiceError> {
        let is_loaded = self.is_loaded(uid)?;
        if is_loaded && !is_changed {
            return Ok(());
        }
        if is_loaded {
            self.call("launchctl", &["bootout", &target(uid)])?;
        }
        self.call("launchctl", &["bootstrap", &domain(uid), &path.to_string_lossy()])
    }

    /// launchctl documents no exit code for a service it does not know.
    fn is_loaded(&self, uid: u32) -> Result<bool, ServiceError> {
        match self.call("launchctl", &["print", &target(uid)]) {
            Ok(()) => Ok(true),
            Err(ServiceError::Call(CallError { why: Why::Exit(_), .. })) => Ok(false),
            Err(error) => Err(error),
        }
    }

    fn systemctl(&self, args: &[&str]) -> Result<(), ServiceError> {
        self.call("systemctl", &[&["--user"], args].concat())
    }

    fn call(&self, program: &str, args: &[&str]) -> Result<(), ServiceError> {
        self.programs.run(&Call::new(program, args).within(Some(LIMIT)))?;
        Ok(())
    }

    fn install_task(&self) -> Result<(), ServiceError> {
        let is_placed = self.matching_source()?.is_some();
        if is_placed && self.task_status().is_ok() {
            return Ok(());
        }
        let was_registered = self.task_exists()?;
        let result = self.replace_task(is_placed);
        if result.is_err() && !was_registered {
            // A task left behind would start a worker at the next login. The first error is the one to
            // report.
            let _ = self.uninstall_task();
        }
        result
    }

    /// Stops a running worker first, because Windows replaces no program that runs. Its jobs end with
    /// it.
    fn replace_task(&self, is_placed: bool) -> Result<(), ServiceError> {
        // A disk without room for the new program must not cost the machine its worker.
        let staged = if is_placed { None } else { Some(self.stage()?) };
        self.task_call("if ($task) { Stop-ScheduledTask -InputObject $task }")?;
        let lock = with_suffix(self.config, ".lock");
        poll(EXIT_LIMIT, "wait for the previous worker to exit", || {
            Ok(Lock::take(&lock).map(drop)?)
        })?;
        if let Some(staged) = staged {
            poll(LIMIT, "replace the installed worker", || self.put(&staged))?;
        }
        self.task_call(
            r"$user = [System.Security.Principal.WindowsIdentity]::GetCurrent().Name
$trigger = New-ScheduledTaskTrigger -AtLogOn -User $user
$principal = New-ScheduledTaskPrincipal -UserId $user -LogonType Interactive -RunLevel Limited
$settings = New-ScheduledTaskSettingsSet -ExecutionTimeLimit ([TimeSpan]::Zero) -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1)
$start = New-ScheduledTaskAction -Execute $conhost -Argument $arguments
Register-ScheduledTask -TaskName $name -Principal $principal -Trigger $trigger -Settings $settings -Action $start -Force:([bool]$task) | Out-Null
Start-ScheduledTask -TaskPath '\' -TaskName $name",
        )?;
        poll(LIMIT, "wait for the scheduled worker to start", || match Lock::take(&lock) {
            Err(LockError::Held(_)) => Ok(()),
            Err(error) => Err(error.into()),
            Ok(_) => Err(ServiceError::NotRunning),
        })
    }

    /// conhost gives the task of a user who is logged in a console without opening a window.
    fn task_arguments(&self) -> String {
        let (installed, config) = (self.installed(), self.config.to_string_lossy());
        let managed = if self.is_managed { " --managed" } else { "" };
        format!(
            "--headless \"{}\" --config \"{config}\"{managed} service run",
            installed.to_string_lossy()
        )
    }

    fn task_status(&self) -> Result<(), ServiceError> {
        self.task_call("if (!$task -or $task.State -ne 'Running' -or $task.Actions.Execute -ne $conhost -or $task.Actions.Arguments -cne $arguments) { exit 1 }")
    }

    fn task_exists(&self) -> Result<bool, ServiceError> {
        match self.task_call("if (!$task) { exit 2 }") {
            Ok(()) => Ok(true),
            Err(ServiceError::Call(CallError { why: Why::Exit(2), .. })) => Ok(false),
            Err(error) => Err(error),
        }
    }

    fn uninstall_task(&self) -> Result<(), ServiceError> {
        self.task_call(
            "if ($task) {
  Stop-ScheduledTask -InputObject $task
  Unregister-ScheduledTask -InputObject $task -Confirm:$false
}",
        )
    }

    fn task_call(&self, script: &str) -> Result<(), ServiceError> {
        let (name, arguments) = (ps_literal(NAME), ps_literal(&self.task_arguments()));
        let script = format!("$name={name}\n$arguments={arguments}\n{TASK}\n{script}\n");
        self.call("powershell.exe", &["-NoProfile", "-NonInteractive", "-Command", &script])
    }
}

fn poll(
    limit: Duration,
    what: &'static str,
    mut attempt: impl FnMut() -> Result<(), ServiceError>,
) -> Result<(), ServiceError> {
    let end = Instant::now() + limit;
    loop {
        match attempt() {
            Ok(()) => return Ok(()),
            Err(source) if Instant::now() >= end => {
                return Err(ServiceError::Waited { what, source: Box::new(source) });
            }
            Err(_) => thread::sleep(Duration::from_millis(100)),
        }
    }
}

/// PowerShell takes each of these for a single quote, and two in a row for one that is meant.
const PS_QUOTES: [char; 5] = ['\'', '\u{2018}', '\u{2019}', '\u{201a}', '\u{201b}'];

fn ps_literal(text: &str) -> String {
    let twice = |c| std::iter::repeat_n(c, if PS_QUOTES.contains(&c) { 2 } else { 1 });
    format!("'{}'", text.chars().flat_map(twice).collect::<String>())
}

fn domain(uid: u32) -> String {
    format!("gui/{uid}")
}

fn target(uid: u32) -> String {
    format!("{}/{NAME}", domain(uid))
}

/// Quotes a path in ExecStart, where `%` and `$` are expanded.
fn for_systemd(path: &str) -> String {
    let path = path.replace('%', "%%").replace('$', "$$");
    format!("\"{}\"", path.replace('\\', "\\\\").replace('"', "\\\"").replace('\t', "\\t"))
}

fn plist(args: &str) -> String {
    format!(
        r#"<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>Label</key><string>{NAME}</string>
  <key>ProgramArguments</key><array>{args}</array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>ThrottleInterval</key><integer>10</integer>
</dict></plist>
"#
    )
}

#[cfg(test)]
mod tests {
    use super::ps_literal;

    #[test]
    fn a_path_with_any_apostrophe_stays_one_argument() {
        assert_eq!(ps_literal("C:\\O'Neil\\D\u{2019}Arc"), "'C:\\O''Neil\\D\u{2019}\u{2019}Arc'");
    }
}
