//! Keeps source that is nested without end from overflowing the stack of the parser and of what walks
//! the tree after it, none of which look at their stack.

use std::{io, thread};

use oxc::ast::AstKind;
use oxc::ast::ast::Program;
use oxc::ast_visit::Visit;
use oxc::diagnostics::OxcDiagnostic;
use oxc::span::{GetSpan, Span};

/// The most parts of a program inside each other. A level of brackets is one to four parts.
pub const DEEPEST: usize = 2_000;

/// The stack one token can take, four times what every construct in tests/limits.rs gets by with.
const TOKEN_STACK: usize = if cfg!(debug_assertions) { 16 << 10 } else { 4 << 10 };

/// The stack that reads any source of this size and walks a tree of `DEEPEST` parts: no part is inside
/// another without a token of its own.
pub fn stack_for(source: &str) -> usize {
    let word = |byte: u8| byte.is_ascii_alphanumeric() || b"_$".contains(&byte);
    let mut before = b' ';
    let mut tokens = DEEPEST;
    for byte in source.bytes() {
        let inside = word(byte) && word(before);
        tokens += usize::from(!inside && !byte.is_ascii_whitespace());
        before = byte;
    }
    tokens.saturating_mul(TOKEN_STACK)
}

/// Runs `read` on a thread with a stack of `size` bytes, or says why it did not end.
pub fn on_stack<T: Send>(size: usize, read: impl FnOnce() -> T + Send) -> io::Result<T> {
    thread::scope(|scope| {
        let reader = thread::Builder::new().stack_size(size).spawn_scoped(scope, read)?;
        reader.join().map_err(|_| io::Error::other("its thread ended"))
    })
}

/// The first place that is nested too deeply.
pub fn too_deep(program: &Program<'_>) -> Option<OxcDiagnostic> {
    let mut depth = Depth { now: 0, found: None };
    depth.visit_program(program);
    let message = format!("this is nested more than {DEEPEST} levels deep; split it into parts");
    depth.found.map(|span| OxcDiagnostic::error(message).with_label(span))
}

struct Depth {
    now: usize,
    found: Option<Span>,
}

impl<'a> Visit<'a> for Depth {
    fn enter_node(&mut self, kind: AstKind<'a>) {
        self.now += 1;
        if self.now > DEEPEST && self.found.is_none() {
            self.found = Some(kind.span());
        }
    }

    fn leave_node(&mut self, _: AstKind<'a>) {
        self.now -= 1;
    }
}
