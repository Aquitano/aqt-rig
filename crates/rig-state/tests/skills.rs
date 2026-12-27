#![cfg(unix)]
#![allow(clippy::panic, clippy::unwrap_used)]

use std::collections::BTreeMap;

use rig_config::{Site, SkillFolder, Tree};
use rig_state::SkillPlan;

#[test]
fn skills_that_cannot_be_listed_are_an_error() {
    let root = tempfile::tempdir().unwrap();
    let folders = vec![SkillFolder {
        dir: "~/.agents/skills".into(),
        from: "nothing/here".into(),
        only: Vec::new(),
        exclude: Vec::new(),
        requires: BTreeMap::new(),
        at: Site::default(),
    }];
    let plan = SkillPlan::new(root.path(), &Tree::on_disk(root.path()), &folders, |_| true);
    let text = plan.unwrap_err().to_string();
    assert!(text.starts_with("skills: from: nothing/here is no folder of the repo"), "{text}");
}
