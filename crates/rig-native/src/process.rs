//! Programs that are started, limited and ended with everything they started, and where they are
//! found.

use std::ffi::{OsStr, OsString};
use std::fmt;
use std::fs;
use std::io::{self, ErrorKind};
use std::path::{Path, PathBuf};
use std::process::{Child, Command, ExitStatus, Stdio};
use std::sync::mpsc::{Receiver, RecvTimeoutError, Sender, channel};
use std::sync::{Arc, Mutex, MutexGuard, PoisonError};
use std::thread::{self, JoinHandle};
use std::time::{Duration, Instant};

mod pipes;

use pipes::{Pipe, Raw, Stop, Stopped};

/// How long output may stay open after its program ended, since a child such as ssh can keep it.
pub const OUTPUT_WAIT: Duration = Duration::from_secs(5);

/// What becomes of the processes a program started when it exits on its own.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Containment {
    /// They go on, as a service does that an install step started.
    MayOutlive,
    /// They end with the program. On Windows they also end with this process.
    EndsWithProgram,
}

/// Where a program stands to the terminal of this process.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Terminal {
    /// It stays with this process: Ctrl-C reaches it and it may ask at the terminal. Only the
    /// program itself can be ended then, and what it started goes on.
    Shared,
    /// It gets a process group of its own, which Ctrl-C at the terminal does not reach. On Unix it
    /// stops when it reads from the terminal.
    OwnGroup(Containment),
    /// It gets a session of its own, so neither it nor what it starts can open the terminal. Windows
    /// has no such session: there this is [`Terminal::OwnGroup`], and the console stays in reach.
    Detached(Containment),
}

impl Terminal {
    fn containment(self) -> Containment {
        match self {
            Self::Shared => Containment::MayOutlive,
            Self::OwnGroup(containment) | Self::Detached(containment) => containment,
        }
    }
}

#[derive(Clone, Copy, Debug)]
pub struct Limits {
    /// How long the program may run. Then it ends with its process tree, or alone when it shares
    /// the terminal.
    pub deadline: Option<Duration>,
    pub terminal: Terminal,
    /// How many bytes of each output are kept.
    pub output: usize,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Stream {
    Stdout,
    Stderr,
}

/// Gets every piece of captured output, also what is over the limit, each pipe from a thread of its
/// own. The program waits while this is slow. It is never called once [`Running::wait`] returned.
pub type Watch = Arc<dyn Fn(Stream, &[u8]) + Send + Sync>;

/// What a program reads from its standard input.
#[derive(Clone, Default)]
pub enum Input {
    #[default]
    Nothing,
    /// The program need not read all of it.
    Bytes(Vec<u8>),
    /// The standard input of this process.
    Own,
}

/// Where a program's output goes.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub enum Sink {
    #[default]
    Captured,
    /// Captured through one pipe, so both outputs keep the order they were written in. All of it
    /// counts as [`Stream::Stdout`].
    Merged,
    /// Straight to the standard output and error of this process. Nothing is kept or watched, and
    /// the program is over when it exits, whoever still holds its output.
    Own,
}

/// What a program reads, where its output goes, and who sees it while the program runs.
#[derive(Clone, Default)]
pub struct Streams {
    pub input: Input,
    pub output: Sink,
    pub watch: Option<Watch>,
}

/// What a program wrote, up to the limit, and how many bytes more it wrote.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Captured {
    pub kept: Vec<u8>,
    pub dropped: u64,
}

#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Output {
    pub stdout: Captured,
    pub stderr: Captured,
}

#[derive(Debug, thiserror::Error)]
pub enum Failure {
    /// It did not start, or it was ended at once because this process could not get a thread for it.
    #[error("start it: {0}")]
    Start(#[source] io::Error),
    /// The program was started where its children could not be held, and ended before it ran.
    #[error("hold its process tree: {0}")]
    Contain(#[source] io::Error),
    #[error("{0}")]
    Exit(ExitStatus),
    #[error("stopped after {0:?}")]
    Deadline(Duration),
    #[error("cancelled")]
    Cancelled,
    /// The program succeeded, but a process it started kept its output open.
    #[error("a process it started held its output for {OUTPUT_WAIT:?} after it ended")]
    OutputHeld,
    #[error("wait for it: {0}")]
    Wait(#[source] io::Error),
}

/// A program that did not start or did not succeed.
#[derive(Debug, thiserror::Error)]
#[error("{}: {failure}{}", shown(.program, .args), after_colon(.output))]
pub struct RunError {
    pub program: OsString,
    pub args: Vec<OsString>,
    #[source]
    pub failure: Failure,
    pub output: Box<Output>,
}

impl RunError {
    /// The exit code of a program that ran to its own end.
    pub fn code(&self) -> Option<i32> {
        match &self.failure {
            Failure::Exit(status) => status.code(),
            Failure::Start(_)
            | Failure::Contain(_)
            | Failure::Deadline(_)
            | Failure::Cancelled
            | Failure::OutputHeld
            | Failure::Wait(_) => None,
        }
    }
}

fn shown(program: &OsStr, args: &[OsString]) -> String {
    let args = args.iter().map(|arg| arg.to_string_lossy());
    std::iter::once(program.to_string_lossy()).chain(args).collect::<Vec<_>>().join(" ")
}

fn after_colon(output: &Output) -> String {
    let text = String::from_utf8_lossy(&output.stderr.kept);
    let text = text.trim();
    if text.is_empty() { String::new() } else { format!(": {text}") }
}

/// Runs a program without input to its end and captures its output. See [`start`].
pub fn run(command: Command, limits: Limits) -> Result<Output, RunError> {
    start(command, limits, Streams::default())?.wait()
}

/// Starts a program. When this returns, the system holds the program where its process tree can be
/// ended, unless it shares the terminal, and its limits hold whether or not someone waits for it. On
/// Unix a process that leaves the group on purpose, as setsid does, is not held.
pub fn start(mut command: Command, limits: Limits, streams: Streams) -> Result<Running, RunError> {
    let program = command.get_program().to_owned();
    let args: Vec<_> = command.get_args().map(OsStr::to_owned).collect();
    let fail = |failure| {
        let (program, args) = (program.clone(), args.clone());
        RunError { program, args, failure, output: Box::default() }
    };
    let connected = connect(&mut command, &streams).and_then(|merged| Ok((merged, pipes::stop()?)));
    let (merged, (stop, stopped)) = connected.map_err(|error| fail(Failure::Start(error)))?;
    let started = Instant::now();
    tree::prepare(&mut command, limits.terminal);
    let spawned = spawn(&mut command);
    // It has the program's end of a merged pipe, which stays open for as long as anyone has it.
    drop(command);
    let mut child = spawned.map_err(|error| fail(Failure::Start(error)))?;
    let held = tree::exit_of(&child)
        .and_then(|exit| Ok((exit, tree::Tree::hold(&child, limits.terminal)?)));
    let (exit, tree) = match held {
        Ok(held) => held,
        Err(error) => {
            // The failure to hold it is the one to report. A failed kill means it is gone.
            let _ = child.kill();
            let _ = child.wait();
            return Err(fail(Failure::Contain(error)));
        }
    };
    let (events, received) = channel();
    let cancel = Cancel { tree: Arc::new(Mutex::new(Some(tree))), events };
    let open = match streams.output {
        Sink::Captured => 2,
        Sink::Merged => 1,
        Sink::Own => 0,
    };
    let supervisor =
        Supervisor { limits, started, cancel: cancel.clone(), events: received, open, stop };
    let mut running = Running {
        program: program.clone(),
        args: args.clone(),
        child,
        cancel,
        supervisor: None,
        threads: Vec::new(),
        stdout: Arc::default(),
        stderr: Arc::default(),
        reaped: false,
    };
    let supervised = running.supervise(supervisor, exit, merged, streams, &stopped);
    // Dropping the program ends it.
    supervised.map(|()| running).map_err(|error| fail(Failure::Start(error)))
}

/// Gives the program its streams, and returns this process's end of a merged pipe.
fn connect(command: &mut Command, streams: &Streams) -> io::Result<Option<Raw>> {
    command.stdin(match streams.input {
        Input::Nothing => Stdio::null(),
        Input::Bytes(_) => Stdio::piped(),
        Input::Own => Stdio::inherit(),
    });
    match streams.output {
        Sink::Captured => {
            command.stdout(Stdio::piped()).stderr(Stdio::piped());
        }
        Sink::Merged => {
            let (ours, stdout, stderr) = pipes::merged()?;
            command.stdout(stdout).stderr(stderr);
            return Ok(Some(ours));
        }
        Sink::Own => {
            command.stdout(Stdio::inherit()).stderr(Stdio::inherit());
        }
    }
    Ok(None)
}

/// Linux does not start a program that is open for writing, which one just written still is for a
/// moment in any process forked meanwhile (<https://go.dev/issue/22315>).
fn spawn(command: &mut Command) -> io::Result<Child> {
    let mut pauses = (1..5).map(|n| Duration::from_millis(20 * n));
    loop {
        match command.spawn() {
            Err(error) if error.kind() == ErrorKind::ExecutableFileBusy => match pauses.next() {
                Some(pause) => thread::sleep(pause),
                None => return Err(error),
            },
            done => return done,
        }
    }
}

enum Event {
    Exited,
    Closed,
    Cancelled,
    /// Nobody wants to know how the program ends.
    Dropped,
}

/// Ends a [`Running`] program from anywhere. Its wait then gives [`Failure::Cancelled`].
#[derive(Clone)]
pub struct Cancel {
    /// `None` once the program is over. What it left running stays then, and its number may soon be
    /// another program's.
    tree: Arc<Mutex<Option<tree::Tree>>>,
    events: Sender<Event>,
}

impl Cancel {
    /// Ends the program as its deadline would. After its end this does nothing.
    pub fn cancel(&self) {
        if let Some(tree) = &*self.tree() {
            // Sent first, or the program's end could be seen before the reason for it.
            let _ = self.events.send(Event::Cancelled);
            tree.end();
        }
    }

    fn end(&self) {
        if let Some(tree) = &*self.tree() {
            tree.end();
        }
    }

    fn over(&self) {
        *self.tree() = None;
    }

    fn tree(&self) -> MutexGuard<'_, Option<tree::Tree>> {
        self.tree.lock().unwrap_or_else(PoisonError::into_inner)
    }
}

/// A started program. Dropping it ends a program that still runs, and its process tree when that is
/// held.
#[must_use]
pub struct Running {
    program: OsString,
    args: Vec<OsString>,
    child: Child,
    cancel: Cancel,
    supervisor: Option<JoinHandle<Ended>>,
    /// Those that wait for the exit and move the bytes of the pipes.
    threads: Vec<JoinHandle<()>>,
    stdout: Arc<Mutex<Captured>>,
    stderr: Arc<Mutex<Captured>>,
    reaped: bool,
}

impl fmt::Debug for Running {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.debug_struct("Running").field("program", &self.program).finish_non_exhaustive()
    }
}

impl Running {
    pub fn id(&self) -> u32 {
        self.child.id()
    }

    pub fn canceller(&self) -> Cancel {
        self.cancel.clone()
    }

    /// Waits until the program and its output end, or its deadline passes. A program that ended in
    /// time succeeds, however late this is called.
    pub fn wait(mut self) -> Result<Output, RunError> {
        let (ended, status) = self.finish();
        let output = Output { stdout: taken(&self.stdout), stderr: taken(&self.stderr) };
        let failure = match (ended, status) {
            (Some(Ended::Stopped(after)), _) => Failure::Deadline(after),
            (Some(Ended::Cancelled), _) => Failure::Cancelled,
            (None, _) => Failure::Wait(io::Error::other("the thread that watched it is gone")),
            (Some(Ended::Alone | Ended::OutputHeld), Err(error)) => Failure::Wait(error),
            (Some(Ended::Alone | Ended::OutputHeld), Ok(status)) if !status.success() => {
                Failure::Exit(status)
            }
            (Some(Ended::OutputHeld), Ok(_)) => Failure::OutputHeld,
            (Some(Ended::Alone), Ok(_)) => return Ok(output),
        };
        let (program, args) = (std::mem::take(&mut self.program), std::mem::take(&mut self.args));
        Err(RunError { program, args, failure, output: output.into() })
    }

    fn supervise(
        &mut self,
        supervisor: Supervisor,
        exit: tree::Exit,
        merged: Option<Raw>,
        streams: Streams,
        stopped: &Stopped,
    ) -> io::Result<()> {
        let kept = supervisor.limits.output;
        self.supervisor = Some(thread(move || supervisor.run())?);
        let events = &self.cancel.events;
        let exited = events.clone();
        self.threads.push(thread(move || {
            exit.wait();
            let _ = exited.send(Event::Exited);
        })?);
        let stdout = self.child.stdout.take().map(Raw::from).or(merged);
        let stderr = self.child.stderr.take().map(Raw::from);
        for (pipe, stream, into) in
            [(stdout, Stream::Stdout, &self.stdout), (stderr, Stream::Stderr, &self.stderr)]
        {
            let Some(pipe) = pipe else { continue };
            let pipe = Pipe::of(pipe)?;
            let (into, watch) = (Arc::clone(into), streams.watch.clone());
            let (stopped, closed) = (stopped.clone(), events.clone());
            self.threads.push(thread(move || {
                capture(&pipe, &stopped, kept, &into, |piece| {
                    if let Some(watch) = &watch {
                        watch(stream, piece);
                    }
                });
                let _ = closed.send(Event::Closed);
            })?);
        }
        if let (Some(stdin), Input::Bytes(bytes)) = (self.child.stdin.take(), streams.input) {
            let stopped = stopped.clone();
            let pipe = Pipe::of(stdin.into())?;
            self.threads.push(thread(move || {
                // A program that stops reading closes the pipe. Its exit code says whether that was
                // wrong.
                let mut left = &*bytes;
                while !left.is_empty()
                    && let Some(written) = pipe.write(left, &stopped)
                {
                    left = left.get(written..).unwrap_or_default();
                }
            })?);
        }
        Ok(())
    }

    /// Collects the exit status once nothing of this process deals with the program any more. The
    /// program keeps its number until then, so ending the tree before this cannot reach another one.
    fn finish(&mut self) -> (Option<Ended>, io::Result<ExitStatus>) {
        let ended = self.supervisor.take().and_then(|supervisor| supervisor.join().ok());
        if ended.is_none() {
            self.cancel.end();
        }
        for thread in self.threads.drain(..) {
            let _ = thread.join();
        }
        self.cancel.over();
        self.reaped = true;
        (ended, self.child.wait())
    }
}

impl Drop for Running {
    fn drop(&mut self) {
        if !self.reaped {
            self.cancel.end();
            let _ = self.cancel.events.send(Event::Dropped);
            let _ = self.finish();
        }
    }
}

fn thread<T: Send + 'static>(
    work: impl FnOnce() -> T + Send + 'static,
) -> io::Result<JoinHandle<T>> {
    #[cfg(all(test, unix))]
    tests::may_start_a_thread()?;
    thread::Builder::new().spawn(work)
}

enum Ended {
    Alone,
    OutputHeld,
    Stopped(Duration),
    Cancelled,
}

/// Holds a program to its limits from its start until it and its output are over.
struct Supervisor {
    limits: Limits,
    started: Instant,
    cancel: Cancel,
    events: Receiver<Event>,
    /// How many pipes still bring output.
    open: usize,
    stop: Stop,
}

impl Supervisor {
    fn run(mut self) -> Ended {
        let ended = self.watch();
        self.cancel.over();
        drop(self.stop);
        ended
    }

    fn watch(&mut self) -> Ended {
        let contained = self.limits.terminal.containment() == Containment::EndsWithProgram;
        let mut deadline =
            self.limits.deadline.and_then(|after| Some((self.started.checked_add(after)?, after)));
        // At a terminal, output that goes on is someone's to watch and to stop.
        let patient = self.limits.deadline.is_none() && self.limits.terminal == Terminal::Shared;
        let mut forced = None;
        let mut let_go = None;
        let mut exited = false;
        while !exited || self.open > 0 {
            let next = [deadline.map(|(at, _)| at), let_go].into_iter().flatten().min();
            let event = match next {
                Some(at) => self.events.recv_timeout(at.saturating_duration_since(Instant::now())),
                None => self.events.recv().map_err(|_| RecvTimeoutError::Disconnected),
            };
            match event {
                Ok(Event::Closed) => self.open -= 1,
                Ok(Event::Exited) => {
                    exited = true;
                    if contained {
                        self.cancel.end();
                    }
                    if !patient || forced.is_some() {
                        let_go = Some(Instant::now() + OUTPUT_WAIT);
                    }
                }
                Ok(Event::Cancelled) => {
                    forced.get_or_insert(Ended::Cancelled);
                    let_go.get_or_insert(Instant::now() + OUTPUT_WAIT);
                }
                Ok(Event::Dropped) => return Ended::Cancelled,
                Err(RecvTimeoutError::Timeout) => match deadline {
                    Some((at, after)) if at <= Instant::now() => {
                        self.cancel.end();
                        deadline = None;
                        forced.get_or_insert(Ended::Stopped(after));
                    }
                    Some(_) | None => {
                        let held = if contained { Ended::Alone } else { Ended::OutputHeld };
                        return forced.unwrap_or(held);
                    }
                },
                Err(RecvTimeoutError::Disconnected) => break,
            }
        }
        forced.unwrap_or(Ended::Alone)
    }
}

fn taken(captured: &Mutex<Captured>) -> Captured {
    std::mem::take(&mut captured.lock().unwrap_or_else(PoisonError::into_inner))
}

/// Reads to the end of `pipe`, also what is over the limit, since a program stops at a full pipe.
fn capture(
    pipe: &Pipe,
    stopped: &Stopped,
    limit: usize,
    into: &Mutex<Captured>,
    watch: impl Fn(&[u8]),
) {
    let mut buffer = [0; 16 * 1024];
    while let Some(read) = pipe.read(&mut buffer, stopped) {
        let piece = buffer.get(..read).unwrap_or_default();
        let mut captured = into.lock().unwrap_or_else(PoisonError::into_inner);
        let room = limit.saturating_sub(captured.kept.len()).min(read);
        captured.kept.extend(piece.iter().take(room));
        captured.dropped += (read - room) as u64;
        drop(captured);
        watch(piece);
    }
}

/// `PATH` with the folders installers add to shell profiles in front, so a timer finds the tools a
/// terminal does.
pub fn tool_path(home: &Path, env: impl Fn(&str) -> Option<OsString>) -> OsString {
    let separator = if cfg!(windows) { ";" } else { ":" };
    let mut path = OsString::new();
    for folder in tool_dirs(home, &env) {
        path.push(folder);
        path.push(separator);
    }
    path.push(env("PATH").unwrap_or_default());
    path
}

/// The folders installers add to shell profiles that exist here. A folder of another system is never
/// one: on Windows `/opt/homebrew/bin` is on the current drive, where any account may create it.
pub fn tool_dirs(home: &Path, env: impl Fn(&str) -> Option<OsString>) -> Vec<PathBuf> {
    let mut folders = vec![
        home.join(".local").join("bin"),
        home.join(".local").join("share").join("mise").join("shims"),
    ];
    if cfg!(windows) {
        let local = env("LOCALAPPDATA").filter(|local| !local.is_empty());
        let local = local.map_or_else(|| home.to_path_buf(), PathBuf::from);
        folders.push(local.join("mise").join("shims"));
        folders.push(local.join("Microsoft").join("WinGet").join("Links"));
        folders.push(r"C:\Program Files\PowerShell\7".into());
    } else if cfg!(target_os = "macos") {
        folders.insert(0, "/opt/homebrew/bin".into());
        folders.push("/usr/local/bin".into());
    } else {
        folders.push("/usr/local/bin".into());
        folders.push("/home/linuxbrew/.linuxbrew/bin".into());
    }
    folders.retain(|folder| folder.is_absolute() && folder.is_dir());
    folders
}

/// Finds a program in the absolute folders of `path`. A relative one would run a program from
/// whatever folder aqt-rig was started in. A program given by its absolute path is used as it is.
pub fn find(
    program: &OsStr,
    path: &OsStr,
    env: impl Fn(&str) -> Option<OsString>,
) -> Option<PathBuf> {
    if Path::new(program).is_absolute() {
        return Some(program.into());
    }
    let mut endings = vec![OsString::new()];
    if cfg!(windows) {
        // Windows runs no file without an extension, so a bare pwsh must not hide a later pwsh.exe.
        if Path::new(program).extension().is_none() {
            endings.clear();
        }
        let known = env("PATHEXT").filter(|known| !known.is_empty());
        let known = known.unwrap_or_else(|| ".com;.exe;.bat;.cmd".into()).to_ascii_lowercase();
        endings.extend(known.to_string_lossy().split(';').map(OsString::from));
    }
    std::env::split_paths(path).filter(|folder| folder.is_absolute()).find_map(|folder| {
        endings.iter().find_map(|ending| {
            let mut name = program.to_owned();
            name.push(ending);
            let candidate = folder.join(name);
            runs(&candidate).then_some(candidate)
        })
    })
}

fn runs(path: &Path) -> bool {
    let Ok(info) = fs::metadata(path) else { return false };
    #[cfg(unix)]
    let may_run = std::os::unix::fs::PermissionsExt::mode(&info.permissions()) & 0o111 != 0;
    #[cfg(windows)]
    let may_run = true;
    info.is_file() && may_run
}

/// The variables of a program aqt-rig starts: `from` without the service tokens of 1Password, with
/// `set` replacing or adding some. Only `set` brings a token back.
pub fn environment(
    from: impl IntoIterator<Item = (OsString, OsString)>,
    set: &[(&str, &OsStr)],
) -> Vec<(OsString, OsString)> {
    const SERVICE_TOKENS: [&str; 2] = ["OP_SERVICE_ACCOUNT_TOKEN", "OP_TOKEN"];
    let same = |name: &OsStr, other: &str| {
        name == other || cfg!(windows) && name.eq_ignore_ascii_case(other)
    };
    let kept = from.into_iter().filter(|(name, _)| {
        !SERVICE_TOKENS.iter().any(|token| name.eq_ignore_ascii_case(token))
            && !set.iter().any(|(other, _)| same(name, other))
    });
    kept.chain(set.iter().map(|(name, value)| (name.into(), value.into()))).collect()
}

#[cfg(unix)]
mod tree {
    use std::io;
    use std::os::unix::process::CommandExt;
    use std::process::{Child, Command};

    use rustix::io::Errno;
    use rustix::process::{
        Pid, Signal, WaitId, WaitIdOptions, kill_process, kill_process_group, setsid, waitid,
    };

    use super::Terminal;

    pub enum Tree {
        /// The process group the program leads, in this session or its own. The system makes it
        /// before the program runs, and a start that could not make it fails.
        Group(Pid),
        Program(Pid),
    }

    pub fn prepare(command: &mut Command, terminal: Terminal) {
        match terminal {
            Terminal::Shared => {}
            Terminal::OwnGroup(_) => {
                command.process_group(0);
            }
            Terminal::Detached(_) => own_session(command),
        }
    }

    #[allow(unsafe_code)]
    fn own_session(command: &mut Command) {
        // SAFETY: between fork and exec this makes one system call and takes no memory or lock.
        unsafe { command.pre_exec(|| Ok(setsid().map(drop)?)) };
    }

    impl Tree {
        pub fn hold(child: &Child, terminal: Terminal) -> io::Result<Self> {
            let program = Pid::from_child(child);
            Ok(match terminal {
                Terminal::Shared => Self::Program(program),
                Terminal::OwnGroup(_) | Terminal::Detached(_) => Self::Group(program),
            })
        }

        pub fn end(&self) {
            // It fails only when nothing is left to end. macOS says so with EPERM while the program
            // itself is not reaped.
            let _ = match self {
                Self::Group(leader) => kill_process_group(*leader, Signal::KILL),
                Self::Program(program) => kill_process(*program, Signal::KILL),
            };
        }
    }

    pub struct Exit(Pid);

    #[allow(clippy::unnecessary_wraps, reason = "Windows needs a handle, and that can fail")]
    pub fn exit_of(child: &Child) -> io::Result<Exit> {
        Ok(Exit(Pid::from_child(child)))
    }

    impl Exit {
        /// Leaves the program unreaped, so its number stays taken.
        pub fn wait(self) {
            let options = WaitIdOptions::EXITED | WaitIdOptions::NOWAIT;
            while matches!(waitid(WaitId::Pid(self.0), options), Err(Errno::INTR)) {}
        }
    }
}

#[cfg(windows)]
mod tree {
    #![allow(unsafe_code)]

    use std::io;
    use std::os::windows::io::{AsHandle, AsRawHandle, FromRawHandle, OwnedHandle};
    use std::os::windows::process::CommandExt;
    use std::process::{Child, Command};
    use std::ptr::{from_ref, null};

    use windows_sys::Win32::Foundation::{HANDLE, NTSTATUS};
    use windows_sys::Win32::System::JobObjects::{
        AssignProcessToJobObject, CreateJobObjectW, JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
        JOBOBJECT_EXTENDED_LIMIT_INFORMATION, JobObjectExtendedLimitInformation,
        SetInformationJobObject, TerminateJobObject,
    };
    use windows_sys::Win32::System::Threading::{
        CREATE_NEW_PROCESS_GROUP, CREATE_SUSPENDED, INFINITE, TerminateProcess, WaitForSingleObject,
    };

    use super::{Containment, Terminal};

    #[link(name = "ntdll", kind = "raw-dylib")]
    unsafe extern "system" {
        fn NtResumeProcess(process: HANDLE) -> NTSTATUS;
    }

    pub enum Tree {
        /// The job object the program and all it starts are in.
        Job(OwnedHandle),
        Program(OwnedHandle),
    }

    /// The program runs only once it is in the job, so nothing it starts can miss the job.
    pub fn prepare(command: &mut Command, terminal: Terminal) {
        match terminal {
            Terminal::Shared => {}
            Terminal::OwnGroup(_) | Terminal::Detached(_) => {
                command.creation_flags(CREATE_SUSPENDED | CREATE_NEW_PROCESS_GROUP);
            }
        }
    }

    fn done(result: i32) -> io::Result<()> {
        if result == 0 { Err(io::Error::last_os_error()) } else { Ok(()) }
    }

    impl Tree {
        pub fn hold(child: &Child, terminal: Terminal) -> io::Result<Self> {
            if terminal == Terminal::Shared {
                return Ok(Self::Program(child.as_handle().try_clone_to_owned()?));
            }
            // SAFETY: both arguments may be null.
            let job = unsafe { CreateJobObjectW(null(), null()) };
            if job.is_null() {
                return Err(io::Error::last_os_error());
            }
            // SAFETY: the handle is new and nothing else owns it.
            let job = unsafe { OwnedHandle::from_raw_handle(job) };
            if terminal.containment() == Containment::EndsWithProgram {
                let mut limits = JOBOBJECT_EXTENDED_LIMIT_INFORMATION::default();
                limits.BasicLimitInformation.LimitFlags = JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE;
                // SAFETY: the job is open, and limits is of the kind and size given.
                done(unsafe {
                    SetInformationJobObject(
                        job.as_raw_handle(),
                        JobObjectExtendedLimitInformation,
                        from_ref(&limits).cast(),
                        size_of_val(&limits) as u32,
                    )
                })?;
            }
            // SAFETY: the job and the process are open.
            done(unsafe { AssignProcessToJobObject(job.as_raw_handle(), child.as_raw_handle()) })?;
            // SAFETY: the process is open.
            let status = unsafe { NtResumeProcess(child.as_raw_handle()) };
            if status != 0 {
                return Err(io::Error::other(format!("resume it: NTSTATUS {status:#x}")));
            }
            Ok(Self::Job(job))
        }

        pub fn end(&self) {
            // It fails only without the right to end it, and both are our own, or when it is over.
            // SAFETY: the job or the process is open.
            unsafe {
                match self {
                    Self::Job(job) => TerminateJobObject(job.as_raw_handle(), 1),
                    Self::Program(program) => TerminateProcess(program.as_raw_handle(), 1),
                }
            };
        }
    }

    pub struct Exit(OwnedHandle);

    pub fn exit_of(child: &Child) -> io::Result<Exit> {
        child.as_handle().try_clone_to_owned().map(Exit)
    }

    impl Exit {
        pub fn wait(self) {
            // SAFETY: the handle is open until this returns.
            unsafe { WaitForSingleObject(self.0.as_raw_handle(), INFINITE) };
        }
    }
}

#[cfg(all(test, unix))]
mod tests {
    #![allow(clippy::unwrap_used)]

    use std::cell::Cell;

    use super::*;

    thread_local! {
        /// How many threads this one may still start.
        static THREADS: Cell<usize> = const { Cell::new(usize::MAX) };
    }

    pub fn may_start_a_thread() -> io::Result<()> {
        let left = THREADS.get().checked_sub(1).ok_or(ErrorKind::WouldBlock)?;
        THREADS.set(left);
        Ok(())
    }

    #[test]
    fn a_program_ends_when_a_thread_for_it_cannot_start() {
        let folder = tempfile::tempdir().unwrap();
        for threads in 0..5 {
            let mut command = Command::new("sh");
            command.args(["-c", "sleep 1; echo > late"]).current_dir(folder.path());
            let terminal = Terminal::OwnGroup(Containment::MayOutlive);
            let limits = Limits { deadline: None, terminal, output: 0 };
            let input = Input::Bytes(b"unread".to_vec());
            THREADS.set(threads);
            let error =
                start(command, limits, Streams { input, ..Streams::default() }).unwrap_err();
            assert!(matches!(error.failure, Failure::Start(_)), "{error}");
        }
        thread::sleep(Duration::from_millis(1500));
        assert!(!folder.path().join("late").exists(), "a program went on");
    }
}
