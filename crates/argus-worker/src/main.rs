//! Reads the command line of the worker and ends the process. The library does the rest.

use std::error::Error;
use std::fs;
use std::io::Write;
use std::path::{PathBuf, absolute};
use std::process::ExitCode;
use std::sync::Arc;

use argus_worker::{Host, Log, Manager, Registration, Service, Setup, Timing, Worker};
use clap::{Parser, Subcommand};
use rig_system::SystemPrograms;
use rig_tools::{Environment, Http, Interrupt};
use rig_worker::{Authority, Digest, Gate, ManagedWorker, Policy, Standalone};

/// The release that was built.
const VERSION: &str = match option_env!("ARGUS_WORKER_VERSION") {
    Some(version) => version,
    None => "dev",
};

/// Reports this machine to an Argus Hub and runs the jobs its owner allows.
#[derive(Parser)]
#[command(name = "argus-worker", version = VERSION, arg_required_else_help = true)]
struct Args {
    /// Path to worker.json [default: ~/.config/argus/worker.json]
    #[arg(long, global = true)]
    config: Option<PathBuf>,
    /// Start jobs only while aqt-rig's activation beside the config allows this config and program
    #[arg(long, global = true)]
    managed: bool,
    #[command(subcommand)]
    task: Task,
}

#[derive(Clone, Copy, Subcommand)]
enum Task {
    /// Report to the Hub and run jobs until stopped
    Run,
    /// Check the config and the token without contacting the Hub
    Check,
    /// Register the worker as a service of the current user
    Service { registration: Registration },
}

fn main() -> ExitCode {
    let args = Args::parse();
    match run(&args) {
        Ok(done) => {
            // Whoever closed the pipe does not want to know.
            let _ = std::io::stdout().write_all(done.as_bytes());
            ExitCode::SUCCESS
        }
        Err(error) => {
            eprintln!("{error}");
            ExitCode::FAILURE
        }
    }
}

fn run(args: &Args) -> Result<String, Box<dyn Error>> {
    let home = std::env::home_dir().ok_or("the home folder is not known")?;
    let config = args.config.clone().unwrap_or_else(|| home.join(".config/argus/worker.json"));
    let config = absolute(config)?;
    let binary = std::env::current_exe()?;
    let environment = Environment::current();
    let interrupt = Interrupt::default();
    let programs = SystemPrograms::new(home.clone(), environment.clone(), interrupt.clone());
    let authority = || -> Result<Authority, std::io::Error> {
        if !args.managed {
            return Ok(Authority::Standalone(Standalone::new(config.clone())));
        }
        let worker = ManagedWorker::new(config.clone());
        Ok(Authority::Managed { worker, binary: Digest::of(&fs::read(&binary)?) })
    };
    let what = match args.task {
        Task::Run => {
            let log: Log = Arc::new(|line| eprintln!("{line}"));
            let (worker, stop) = Worker::new(Setup {
                authority: authority()?,
                host: Host::new(home, environment.clone()),
                http: Http::new(&environment),
                programs: Box::new(programs),
                version: VERSION.into(),
                timing: Timing::default(),
                config,
                binary,
                log,
                interrupt,
            })?;
            ctrlc::set_handler(move || stop.stop())?;
            worker.run();
            return Ok(String::new());
        }
        Task::Check => {
            if args.managed {
                Gate::new(authority()?, home).grant()?;
            } else {
                Policy::parse(&fs::read(&config)?, &config, &home)?.read_token()?;
            }
            "check"
        }
        Task::Service { registration } => {
            let manager = Manager::current().ok_or(
                "the Rust worker has no service manager for this operating system; start it with `run`, or use the released worker",
            )?;
            let service = Service {
                home: &home,
                config: &config,
                binary: &binary,
                is_managed: args.managed,
                manager,
                programs: &programs,
            };
            service.manage(registration)?;
            match registration {
                Registration::Install => "install",
                Registration::Status => "status",
                Registration::Uninstall => "uninstall",
            }
        }
    };
    Ok(format!("argus-worker {VERSION}: {what} OK ({})\n", config.display()))
}
