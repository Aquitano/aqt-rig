use std::fmt::Display;
use std::sync::atomic::{AtomicBool, Ordering};

use crate::engine::{Host, Step};
use crate::report::{Code, State, Stopped};

/// The only way of a run to its source and its host, so none of its steps starts once someone has
/// stopped it.
pub(crate) struct Steps<'a, S, H> {
    source: &'a S,
    host: &'a mut H,
    stop: &'a AtomicBool,
    must_finish: bool,
}

impl<'a, S, H> Steps<'a, S, H> {
    pub fn new(source: &'a S, host: &'a mut H, stop: &'a AtomicBool) -> Self {
        Self { source, host, stop, must_finish: false }
    }

    pub fn source<T, E: Display>(
        &self,
        step: impl FnOnce(&S) -> Result<T, E>,
    ) -> Result<T, Stopped> {
        self.may_start()?;
        step(self.source).map_err(Stopped::unexpected)
    }

    pub fn host<T>(
        &mut self,
        step: impl FnOnce(&mut H) -> Result<T, Stopped>,
    ) -> Result<T, Stopped> {
        self.may_start()?;
        step(self.host)
    }

    pub fn tell(&mut self, step: Step<'_>)
    where
        H: Host,
    {
        self.host.passed(step);
    }

    /// Lets the rest of the run go on after a stop. A shared value that is out has to reach the
    /// checkout and the records, or the app's next change would read as a conflict.
    pub fn must_finish(&mut self) {
        self.must_finish = true;
    }

    /// How the run ended, given how its last step did. A stop does not hide what that step says,
    /// which can name something the owner had staged.
    pub fn end(&self, ended: Result<(), Stopped>) -> Result<(), Stopped> {
        match ended {
            Ok(()) => self.go_on(),
            Err(step) if step.code == Code::Unfinished => Err(step),
            Err(step) => Err(match self.go_on() {
                Ok(()) => step,
                Err(stop) => Stopped {
                    message: format!("{}: {}", stop.message, step.message),
                    files: step.files,
                    ..stop
                },
            }),
        }
    }

    fn may_start(&self) -> Result<(), Stopped> {
        if self.must_finish { Ok(()) } else { self.go_on() }
    }

    fn go_on(&self) -> Result<(), Stopped> {
        if self.stop.load(Ordering::Relaxed) {
            return Err(Stopped::new(State::Error, Code::Unfinished, "interrupted"));
        }
        Ok(())
    }
}
