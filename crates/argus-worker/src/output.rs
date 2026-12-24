//! The log of a job on its way to the Hub.

use std::collections::VecDeque;
use std::sync::{Mutex, MutexGuard, PoisonError};

use rig_tools::Interrupt;
use rig_worker::protocol::{OutputPart, OutputReply, ProtocolError};

use crate::hub::{Hub, HubError};

/// How much of a log waits while the Hub does not take it. Then the oldest goes.
const KEPT: usize = 512 << 10;
/// The Hub takes 65,536 UTF-16 code units, and no byte becomes more than one.
const PART: usize = 60_000;

#[derive(Debug, thiserror::Error)]
pub enum OutputError {
    #[error(transparent)]
    Hub(#[from] HubError),
    #[error(transparent)]
    Protocol(#[from] ProtocolError),
    #[error("encode a part of the log: {0}")]
    Encode(#[from] serde_json::Error),
}

/// The end of what a job wrote that no part has yet.
#[derive(Default)]
pub struct Tail(Mutex<VecDeque<u8>>);

impl Tail {
    pub fn write(&self, bytes: &[u8]) {
        let bytes = &bytes[bytes.len().saturating_sub(KEPT)..];
        let mut pending = self.pending();
        let excess = (pending.len() + bytes.len()).saturating_sub(KEPT);
        pending.drain(..excess);
        pending.extend(bytes);
    }

    fn pending(&self) -> MutexGuard<'_, VecDeque<u8>> {
        self.0.lock().unwrap_or_else(PoisonError::into_inner)
    }

    fn is_empty(&self) -> bool {
        self.pending().is_empty()
    }

    /// Takes the next part. A character whose end is still to come waits for it, unless this is the
    /// end of the log.
    fn take(&self, is_end: bool) -> String {
        let mut pending = self.pending();
        let mut length = pending.len().min(PART);
        if !is_end || length < pending.len() {
            length -= unfinished(pending.range(..length).copied().rev());
        }
        let bytes: Vec<u8> = pending.drain(..length).filter(|byte| *byte != 0).collect();
        String::from_utf8_lossy(&bytes).into_owned()
    }
}

/// How many bytes at the end start a character without finishing it.
fn unfinished(from_the_end: impl Iterator<Item = u8>) -> usize {
    for (behind, byte) in from_the_end.take(4).enumerate() {
        let needed = match byte {
            0x80..=0xbf => continue,
            0xc2..=0xdf => 2,
            0xe0..=0xef => 3,
            0xf0..=0xf4 => 4,
            _ => 1,
        };
        return if behind + 1 < needed { behind + 1 } else { 0 };
    }
    0
}

/// Sends a log in parts. A part that did not arrive is sent again as it was, with its number.
pub struct Sender<'a> {
    hub: &'a Hub,
    path: String,
    tail: &'a Tail,
    interrupt: Interrupt,
    part: OutputPart,
}

impl<'a> Sender<'a> {
    /// The Hub can end the job with an answer, which raises `interrupt`.
    pub fn new(hub: &'a Hub, job: &str, tail: &'a Tail, interrupt: Interrupt) -> Self {
        let part = OutputPart { log: String::new(), sequence: 1, publishing: false };
        Self { hub, path: format!("{job}/output"), tail, interrupt, part }
    }

    /// Sends one part, if there is anything to send.
    pub fn send_some(&mut self) -> Result<(), OutputError> {
        if self.part.log.is_empty() {
            self.part.log = self.tail.take(false);
        }
        if self.part.log.is_empty() { Ok(()) } else { self.send(0) }
    }

    /// Sends the rest once the job has ended, in at least one part that says so.
    pub fn send_rest(&mut self) -> Result<(), OutputError> {
        self.part.publishing = true;
        loop {
            if self.part.log.is_empty() {
                self.part.log = self.tail.take(true);
            }
            self.send(4)?;
            if self.tail.is_empty() {
                return Ok(());
            }
        }
    }

    fn send(&mut self, retries: u32) -> Result<(), OutputError> {
        let body = serde_json::to_vec(&self.part)?;
        let answer = OutputReply::decode(&self.hub.post_again(&self.path, &body, retries)?)?;
        if answer.cancel {
            self.interrupt.raise();
        }
        self.part.sequence += 1;
        self.part.log.clear();
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_part_ends_between_characters_and_a_long_log_keeps_its_end() {
        let tail = Tail::default();
        tail.write("a\0\u{20ac}".as_bytes());
        tail.write(&"\u{1f980}".as_bytes()[..3]);
        assert_eq!(tail.take(false), "a\u{20ac}");
        assert_eq!(tail.take(false), "");
        tail.write(&"\u{1f980}".as_bytes()[3..]);
        assert_eq!(tail.take(false), "\u{1f980}");
        tail.write(b"\xf0\x9f");
        assert_eq!(tail.take(true), "\u{fffd}");

        tail.write("\u{20ac}".repeat(KEPT).as_bytes());
        tail.write(b"end");
        let mut log = String::new();
        while !tail.is_empty() {
            let part = tail.take(true);
            assert!(part.encode_utf16().count() <= 65_536);
            log += &part;
        }
        assert!(log.ends_with("\u{20ac}end"));
        assert!(log.trim_start_matches('\u{fffd}').chars().all(|c| "\u{20ac}end".contains(c)));
    }
}
