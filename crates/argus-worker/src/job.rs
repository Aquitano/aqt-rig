//! One job from its assignment to its last report.

use std::fmt::Display;
use std::num::NonZeroI64;
use std::path::Path;
use std::process::Command;
use std::sync::Arc;
use std::sync::mpsc::{RecvTimeoutError, channel};
use std::thread;
use std::time::Duration;

use rig_native::process::{Containment, Failure, Limits, RunError, Sink, Streams, Terminal};
use rig_tools::Interrupt;
use rig_worker::protocol::{Completion, Outcome};
use rig_worker::{Admitted, LaunchError, Refused};

use crate::checkout::{CheckoutError, JobFolder};
use crate::host::{Allowed, GitError, Host};
use crate::hub::Hub;
use crate::output::{Sender, Tail};
use crate::{Lasting, Log};

const SEND_OUTPUT: Duration = Duration::from_millis(400);

/// What the admission made of an assignment. The Hub hears of a refused job too.
pub enum Attempt {
    Admitted(Admitted),
    Refused { completion: Completion, id: String },
}

impl Attempt {
    pub fn of(admitted: Result<Admitted, Box<Refused>>) -> Result<Self, Box<Refused>> {
        match admitted {
            Ok(job) => Ok(Self::Admitted(job)),
            Err(refused) => match refused.completion() {
                Some(completion) => {
                    let id = refused.assignment.id().into();
                    Ok(Self::Refused { completion, id })
                }
                None => Err(refused),
            },
        }
    }

    pub fn id(&self) -> &str {
        match self {
            Self::Admitted(job) => job.job().assignment().id(),
            Self::Refused { id, .. } => id,
        }
    }
}

/// Runs a job and tells the Hub it was offered to how that went. `interrupt` ends the job, and what
/// is to be told of it is still told.
pub fn perform(attempt: Attempt, hub: &Hub, host: &Host, interrupt: &Interrupt, log: &Log) {
    let id = attempt.id().to_owned();
    let tail = Arc::new(Tail::default());
    let mut sender = Sender::new(hub, &id, &tail, interrupt.clone());
    let mut completion = match attempt {
        Attempt::Refused { completion, .. } => completion,
        Attempt::Admitted(job) => thread::scope(|scope| {
            let (running, ended) = channel::<()>();
            let sender = &mut sender;
            let sends =
                thread::Builder::new().name("output".into()).spawn_scoped(scope, move || {
                    let mut trouble = Lasting::default();
                    while ended.recv_timeout(SEND_OUTPUT) == Err(RecvTimeoutError::Timeout) {
                        let error = sender.send_some().err();
                        trouble.now(error.map(|error| error.to_string()), log);
                    }
                });
            if let Err(error) = sends {
                log(&format!("send the log of a job while it runs: {error}"));
            }
            let completion = execute(job, host, interrupt, &tail, log);
            drop(running);
            completion
        }),
    };
    if let Err(error) = sender.send_rest() {
        log(&error.to_string());
        let lost = "Output is incomplete: the worker could not deliver the end of the log.";
        let why = completion.error().map(|why| format!("{lost} {why}"));
        completion = completion.explained(why.as_deref().unwrap_or(lost));
    }
    let told =
        serde_json::to_vec(&completion).map_err(|error| error.to_string()).and_then(|body| {
            hub.post_again(&format!("{id}/finish"), &body, 4).map_err(|error| error.to_string())
        });
    if let Err(error) = told {
        log(&error);
    }
}

/// Why a job did not succeed.
enum Ended {
    Cancelled,
    TimedOut,
    Exited(Option<NonZeroI64>),
    Failed(String),
}

impl From<CheckoutError> for Ended {
    fn from(error: CheckoutError) -> Self {
        match error.git() {
            Some(GitError::Cancelled) => Self::Cancelled,
            Some(GitError::OutOfTime) => Self::TimedOut,
            Some(GitError::Failed { .. }) | None => Self::Failed(error.to_string()),
        }
    }
}

fn execute(
    job: Admitted,
    host: &Host,
    interrupt: &Interrupt,
    tail: &Arc<Tail>,
    log: &Log,
) -> Completion {
    let seconds = job.job().recipe().timeout_seconds;
    let folders = job.job().grant().policy().job_folders.clone();
    let allowed = Allowed::within(Duration::from_secs(seconds.into()), interrupt);
    let ended = JobFolder::new(&folders).map_err(Ended::from).and_then(|folder| {
        let assigned = job.job();
        let ran = match folder.check_out(host, assigned.project(), assigned.assignment(), &allowed)
        {
            Ok(work) => launch(job, host, &work, &allowed, tail),
            Err(error) => Err(Ended::from(error)),
        };
        folder.remove().map_err(|error| {
            let error = format!("remove the job folder: {error}");
            log(&error);
            Ended::Failed(error)
        })?;
        ran
    });
    match ended {
        Ok(()) => Completion::new(Outcome::Succeeded),
        Err(Ended::Exited(exit_code)) => Completion::new(Outcome::Failed { exit_code }),
        Err(Ended::Cancelled) => Completion::new(Outcome::Cancelled).explained("Cancelled"),
        Err(Ended::TimedOut) => {
            Completion::new(Outcome::TimedOut).explained(&format!("Timed out after {seconds} s"))
        }
        Err(Ended::Failed(why)) => {
            Completion::new(Outcome::Failed { exit_code: None }).explained(&why)
        }
    }
}

fn launch(
    job: Admitted,
    host: &Host,
    work: &Path,
    allowed: &Allowed,
    tail: &Arc<Tail>,
) -> Result<(), Ended> {
    let (assignment, recipe) = (job.job().assignment(), job.job().recipe());
    let commit = assignment.commit().get(..10).unwrap_or_default();
    let title = format!("{} \u{b7} {} \u{b7} {commit}\n", assignment.project(), assignment.task());
    tail.write(title.as_bytes());
    let name = recipe.program.clone();
    // The arguments stay out of it, since the Hub shows it.
    let not_started = |why: &dyn Display| Ended::Failed(format!("start {name}: {why}"));
    let program = host
        .find(&recipe.program, work)
        .ok_or_else(|| not_started(&"it is not on the worker's PATH"))?;
    let mut command = Command::new(program);
    command.args(&recipe.args).current_dir(work).env_clear().envs(host.job_environment());
    let limits = Limits {
        deadline: Some(allowed.left()),
        terminal: Terminal::OwnGroup(Containment::EndsWithProgram),
        output: 0,
    };
    let writes = Arc::clone(tail);
    let streams = Streams {
        output: Sink::Merged,
        watch: Some(Arc::new(move |_, bytes| writes.write(bytes))),
        ..Streams::default()
    };
    let started = job.launch(command, limits, streams).map_err(|error| match error {
        LaunchError::Refused(refused) => Ended::Failed(refused.reason.to_string()),
        LaunchError::Start { error, .. } => not_started(&error.failure),
    })?;
    let Err(RunError { failure, .. }) = allowed.interrupt.wait(started.process) else {
        return Ok(());
    };
    match failure {
        // What held its output has ended with it.
        Failure::OutputHeld => Ok(()),
        Failure::Cancelled => Err(Ended::Cancelled),
        Failure::Deadline(_) => Err(Ended::TimedOut),
        Failure::Exit(status) => {
            Err(Ended::Exited(status.code().and_then(|code| NonZeroI64::new(code.into()))))
        }
        failure @ (Failure::Start(_) | Failure::Contain(_) | Failure::Wait(_)) => {
            Err(Ended::Failed(failure.to_string()))
        }
    }
}
