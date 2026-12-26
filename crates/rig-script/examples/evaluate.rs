//! Prints what the `rig.ts` of a folder builds and how long that took: evaluate <repo> [home]

use std::path::Path;
use std::process::ExitCode;
use std::time::Instant;

fn main() -> ExitCode {
    let mut arguments = std::env::args_os().skip(1);
    let Some(repo) = arguments.next() else {
        eprintln!("evaluate <repo> [home]");
        return ExitCode::from(2);
    };
    let home = arguments.next();
    let started = Instant::now();
    let built = rig_script::evaluate(
        Path::new(&repo),
        home.as_deref().map(Path::new),
        &rig_script::Limits::default(),
        &mut |line| eprintln!("{line}"),
    );
    let took = started.elapsed();
    match built {
        Ok(built) => {
            println!("{}", built.plan);
            eprintln!("{} files in {took:?}", built.files.len());
            ExitCode::SUCCESS
        }
        Err(error) => {
            eprintln!("{:?} {:?}\n{error}", error.reason, error.problem);
            ExitCode::FAILURE
        }
    }
}
