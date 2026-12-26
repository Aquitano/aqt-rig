//! Reads the command line of the worker and ends the process. The library does the rest.

use std::error::Error;
use std::fs;
use std::io::Write;
use std::path::{PathBuf, absolute};
use std::process::ExitCode;
use std::sync::Arc;
use std::thread;

use argus_worker::{Host, Manager, Registration, Service, ServiceError, Setup, Timing, Worker};
use clap::{Parser, Subcommand};
use rig_system::SystemPrograms;
use rig_tools::{Environment, Http, Interrupt};
use rig_worker::{Authority, Digest, Gate, ManagedWorker, Policy, Standalone};
use sysinfo::{Pid, ProcessRefreshKind, ProcessesToUpdate, System};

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
    Service { task: ServiceTask },
}

#[derive(Clone, Copy, clap::ValueEnum)]
enum ServiceTask {
    Install,
    Status,
    Uninstall,
    /// Like `run`, and ends with the program that started it. The Task Scheduler can stop conhost
    /// without the worker below it
    #[value(hide = true)]
    Run,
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
            say(&error.to_string());
            ExitCode::FAILURE
        }
    }
}

/// `eprintln!` would end the worker, and leave its jobs running, once the disk of its log is full.
fn say(line: &str) {
    let _ = writeln!(std::io::stderr(), "{line}");
}

/// The program that started this one.
struct Parent {
    system: System,
    id: Pid,
}

impl Parent {
    fn find() -> Option<Self> {
        let mut system = System::new().ok()?;
        let mut look_up = |id| {
            let only = ProcessesToUpdate::Some(&[id]);
            system.refresh_processes_specifics(only, false, ProcessRefreshKind::nothing());
            system.process(id).map(|found| found.parent())
        };
        let id = look_up(sysinfo::get_current_pid().ok()?)??;
        look_up(id)?;
        Some(Self { system, id })
    }

    fn wait(&self) {
        if let Some(parent) = self.system.process(self.id) {
            parent.wait();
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
    let parent = match args.task {
        Task::Service { task: ServiceTask::Run } => {
            Some(Parent::find().ok_or("the program that started the worker is gone")?)
        }
        Task::Run | Task::Check | Task::Service { .. } => None,
    };
    let done = |what| Ok(format!("argus-worker {VERSION}: {what} OK ({})\n", config.display()));
    let (registration, what) = match args.task {
        Task::Run | Task::Service { task: ServiceTask::Run } => {
            let start = if parent.is_some() { Worker::scheduled } else { Worker::new };
            let (worker, stop) = start(Setup {
                authority: authority()?,
                host: Host::new(home, environment.clone()),
                http: Http::new(&environment),
                programs: Box::new(programs),
                version: VERSION.into(),
                timing: Timing::default(),
                config,
                binary,
                log: Arc::new(say),
                interrupt,
            })?;
            if let Some(parent) = parent {
                let stop = stop.clone();
                thread::Builder::new().name("parent".into()).spawn(move || {
                    parent.wait();
                    stop.stop();
                })?;
            }
            ctrlc::set_handler(move || stop.stop())?;
            worker.run();
            return Ok(String::new());
        }
        Task::Check => {
            if args.managed {
                Gate::new(authority()?, home).grant()?;
            } else {
                Standalone::new(config.clone()).check()?;
                Policy::parse(&fs::read(&config)?, &config, &home)?.read_token()?;
            }
            return done("check");
        }
        Task::Service { task: ServiceTask::Install } => (Registration::Install, "install"),
        Task::Service { task: ServiceTask::Status } => (Registration::Status, "status"),
        Task::Service { task: ServiceTask::Uninstall } => (Registration::Uninstall, "uninstall"),
    };
    let manager = Manager::current().ok_or(
        "the Rust worker has no service manager for this operating system; start it with `run`, or use the released worker",
    )?;
    let expected_policy = match std::env::var_os("ARGUS_POLICY") {
        None => None,
        Some(value) => {
            Some(value.into_string().map_err(|_| ServiceError::PolicyEnvironment)?.into_bytes())
        }
    };
    let service = Service {
        home: &home,
        config: &config,
        binary: &binary,
        is_managed: args.managed,
        manager,
        programs: &programs,
        expected_policy: expected_policy.as_deref(),
    };
    service.manage(registration)?;
    done(what)
}
