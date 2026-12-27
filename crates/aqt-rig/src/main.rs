use std::process::ExitCode;
use std::sync::atomic::{AtomicBool, Ordering};

use aqt_rig::Machine;

#[cfg(target_env = "musl")]
#[global_allocator]
static ALLOCATOR: mimalloc::MiMalloc = mimalloc::MiMalloc;

/// What a shell reports for a program that Ctrl-C ended.
const INTERRUPTED: i32 = 130;

fn main() -> ExitCode {
    let mut machine = Machine::of_this_process();
    if let Some(ended) = aqt_rig::answer_typescript(&machine) {
        return ended;
    }
    let (interrupt, asked) = (machine.interrupt.clone(), AtomicBool::new(false));
    let handled = ctrlc::set_handler(move || {
        if asked.swap(true, Ordering::Relaxed) {
            std::process::exit(INTERRUPTED);
        }
        interrupt.raise();
    });
    if let Err(error) = handled {
        eprintln!("aqt-rig: cannot handle Ctrl-C, so it does not start: {error}");
        return ExitCode::FAILURE;
    }
    let args = std::env::args_os().skip(1).collect();
    ExitCode::from(aqt_rig::run(args, &mut machine))
}
