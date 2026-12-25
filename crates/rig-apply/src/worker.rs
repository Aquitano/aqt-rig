//! Close admission before changing the worker, even when sync leaves the uninstall for later.

use std::fs;

use rig_config::{CallKind, ConfigError, Decision, Problem, Withheld};
use rig_native::atomic::with_suffix;
use rig_native::links;
use rig_tools::Step;
use rig_worker::{ManagedWorker, Policy};

use crate::run::{Calls, Extent, Run, Stopped};

const POLICY: &str = "~/.config/argus/rig-worker.json";
const SERVICE: &str = "argus-service";
const MANAGED: &str = "ARGUS_MANAGED";

impl Run<'_> {
    pub fn prepare_worker(&self, calls: Option<&Calls<'_>>) -> Result<(), Stopped> {
        if self.is_preview || self.extent != Extent::Everything {
            return Ok(());
        }
        let home = &self.place.home;
        let path = home.join(".config/argus/rig-worker.json");
        let service = calls.and_then(|calls| {
            calls.plan.calls.iter().zip(&calls.verdicts).find_map(|(call, verdict)| {
                let CallKind::Step(step) = &call.kind else { return None };
                (step.name == SERVICE
                    && step.env.contains_key(MANAGED)
                    && matches!(verdict, Decision::Holds))
                .then(|| Step::fill(step, &calls.values.known, None))
            })
        });
        let installed =
            self.steps.installed.iter().find(|step| {
                step.name == SERVICE && step.env.contains_key(MANAGED) && !step.released
            });
        // A crash after service installation can leave the file claim without a step record.
        if service.is_none()
            && installed.is_none()
            && (fs::symlink_metadata(with_suffix(&path, ".activation"))
                .is_err_and(|error| error.kind() == std::io::ErrorKind::NotFound)
                || self.state.records(POLICY).map_err(Stopped::State)?.is_none())
        {
            return Ok(());
        }
        links::reach(&path, home, home, &self.place.repo.path)?;
        let worker = ManagedWorker::new(path.clone());
        let invalid = |message| ConfigError::from(Problem::new(SERVICE, 0, message));
        match service {
            Some(Ok(step)) => {
                if let Some(text) = step.env.get("ARGUS_POLICY") {
                    if let Err(error) = Policy::parse(text.as_bytes(), &path, home) {
                        worker.suspend()?;
                        return Err(invalid(error.to_string()).into());
                    }
                    if installed.is_some_and(|old| old.env == step.env)
                        && fs::symlink_metadata(&path).is_ok_and(|info| info.is_file())
                        && fs::read(&path).is_ok_and(|live| live == text.as_bytes())
                    {
                        return Ok(());
                    }
                }
            }
            Some(Err(Withheld::Exposes(error))) => {
                worker.suspend()?;
                return Err(invalid(error.to_string()).into());
            }
            Some(Err(Withheld::Waits(_))) | None => {}
        }
        worker.suspend()?;
        Ok(())
    }
}
