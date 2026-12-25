use std::io::{self, ErrorKind, Write};
use std::sync::mpsc::{self, RecvTimeoutError};
use std::time::Duration;

use dialoguer::console::Term;
use dialoguer::{Error, MultiSelect, Select};
use rig_apply::Questions;
use rig_config::Secret;
use rig_tools::{Interrupt, Prompter};

/// How soon a question notices an interrupt.
const NOTICE: Duration = Duration::from_millis(50);

/// Someone at a terminal, who can also pick from a list. An error is a question they cancelled.
pub trait Person: Questions {
    /// Gives the place of the answer they pick.
    fn pick(&mut self, title: &str, answers: &[String]) -> io::Result<usize>;
    /// Gives the places of all the answers they mark. Those of `marked` are to begin with.
    fn mark(&mut self, title: &str, answers: &[String], marked: &[bool]) -> io::Result<Vec<usize>>;
}

/// Someone at the terminal of this process.
pub struct Console {
    interrupt: Interrupt,
}

impl Console {
    pub fn new(interrupt: Interrupt) -> Self {
        Self { interrupt }
    }

    /// Prints a prompt and gives what `read` reads. Nothing can stop a read from a terminal, so after an
    /// interrupt it is left to end with the process.
    fn ask<T: Send + 'static>(
        &self,
        prompt: &str,
        read: impl FnOnce() -> io::Result<T> + Send + 'static,
    ) -> io::Result<T> {
        let interrupted = || io::Error::new(ErrorKind::Interrupted, "interrupted");
        if self.interrupt.is_raised() {
            return Err(interrupted());
        }
        let mut out = io::stdout();
        out.write_all(prompt.as_bytes())?;
        out.flush()?;
        let (send, answered) = mpsc::channel();
        std::thread::Builder::new().spawn(move || send.send(read()))?;
        loop {
            match answered.recv_timeout(NOTICE) {
                Ok(answer) => return answer,
                Err(RecvTimeoutError::Timeout) if !self.interrupt.is_raised() => {}
                Err(RecvTimeoutError::Timeout | RecvTimeoutError::Disconnected) => {
                    return Err(interrupted());
                }
            }
        }
    }
}

impl Prompter for Console {
    fn line(&mut self, prompt: &str) -> io::Result<String> {
        self.ask(prompt, || {
            let mut line = String::new();
            match io::stdin().read_line(&mut line)? {
                0 => Err(ErrorKind::UnexpectedEof.into()),
                _ => Ok(line.trim_end_matches(['\r', '\n']).to_owned()),
            }
        })
    }

    fn secret(&mut self, prompt: &str) -> io::Result<Secret<String>> {
        let _echo = Echo::now();
        let secret = self.ask(prompt, rpassword::read_password);
        println!();
        secret.map(|secret| Secret::new(Vec::new(), secret))
    }
}

impl Questions for Console {
    fn confirm(&mut self, question: &str) -> io::Result<bool> {
        let answer = self.line(question)?;
        Ok(matches!(answer.trim().to_lowercase().as_str(), "y" | "yes"))
    }
}

impl Person for Console {
    fn pick(&mut self, title: &str, answers: &[String]) -> io::Result<usize> {
        let _echo = Echo::now();
        let (title, answers) = (title.to_owned(), answers.to_vec());
        let picked = self.ask("", move || {
            let menu = Select::new().with_prompt(title).items(answers).default(0);
            menu.interact_on_opt(&Term::stdout()).map_err(|Error::IO(error)| error)
        });
        // A menu that ended early leaves it hidden.
        let _ = Term::stdout().show_cursor();
        picked?.ok_or_else(|| ErrorKind::Interrupted.into())
    }

    fn mark(&mut self, title: &str, answers: &[String], marked: &[bool]) -> io::Result<Vec<usize>> {
        let _echo = Echo::now();
        let title = format!("{title} (space marks one, enter goes on)");
        let answers: Vec<_> = answers.iter().cloned().zip(marked.iter().copied()).collect();
        let picked = self.ask("", move || {
            let menu = MultiSelect::new().with_prompt(title).items_checked(answers);
            menu.interact_on_opt(&Term::stdout()).map_err(|Error::IO(error)| error)
        });
        let _ = Term::stdout().show_cursor();
        picked?.ok_or_else(|| ErrorKind::Interrupted.into())
    }
}

/// Shows again what is typed when it goes, since a read that an interrupt left behind hides it.
#[cfg(unix)]
struct Echo(Option<rustix::termios::Termios>);

#[cfg(unix)]
impl Echo {
    fn now() -> Self {
        Self(rustix::termios::tcgetattr(io::stdin()).ok())
    }
}

#[cfg(unix)]
impl Drop for Echo {
    fn drop(&mut self) {
        if let Some(before) = &self.0 {
            let now = rustix::termios::OptionalActions::Now;
            let _ = rustix::termios::tcsetattr(io::stdin(), now, before);
        }
    }
}

/// On Windows Ctrl-C ends the read itself, which then shows again what is typed.
#[cfg(not(unix))]
struct Echo;

#[cfg(not(unix))]
impl Echo {
    fn now() -> Self {
        Self
    }
}

#[cfg(not(windows))]
pub fn has_window() -> bool {
    true
}

/// Whether the console has a window that a person could type into. The one that
/// `conhost.exe --headless` gives a scheduled task has none, although it looks like a terminal.
#[cfg(windows)]
#[allow(unsafe_code, reason = "only the Windows API tells")]
pub fn has_window() -> bool {
    // SAFETY: the call takes nothing and only reads what the process has.
    !unsafe { windows_sys::Win32::System::Console::GetConsoleWindow() }.is_null()
}
