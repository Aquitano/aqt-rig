#![allow(clippy::unwrap_used)]
mod fixtures;

use fixtures::random::{Random, changed, plan};
use rig_config::{Config, SkillNames, Tree, compare_plans};
use rig_script::{Limits, evaluate};
use serde_json::value::to_raw_value;

#[test]
fn a_validated_profile_can_be_planned_and_described() {
    for fixture in fixtures::all() {
        if cfg!(windows) && !fixture.links.is_empty() {
            continue;
        }
        let dir = tempfile::tempdir().unwrap();
        let root = dir.path();
        fixture.write(root);
        let config = Config::read(Tree::on_disk(root), || {
            let mut built = evaluate(root, None, &Limits::default(), &mut |_| {})?;
            if let Some(patch) = fixture.patch {
                let mut value = serde_json::from_str(built.plan.get()).unwrap();
                patch(&mut value);
                built.plan = to_raw_value(&value).unwrap();
            }
            Ok(built)
        });
        if !config.check(SkillNames::Check).problems.to_string().is_empty() {
            continue;
        }
        for (profile, os) in config.profiles().unwrap() {
            let plan = config.plan(profile, os);
            assert!(plan.is_ok(), "{}: {:?}", fixture.name, plan.err());
            let described = config.describe(profile).unwrap();
            assert_eq!(described.profile, profile, "{}", fixture.name);
            assert_eq!(described.os, os);
        }
    }
}

#[test]
fn reversing_a_plan_comparison_names_the_same_changed_profiles() {
    let mut random = Random(11);
    for _ in 0..1500 {
        let first = plan(&mut random);
        let second = changed(&mut random, &first);
        let a = to_raw_value(&first).unwrap();
        let b = to_raw_value(&second).unwrap();
        let names = |from, to| {
            compare_plans(from, to).unwrap().into_iter().map(|p| p.profile).collect::<Vec<_>>()
        };
        assert_eq!(names(&a, &b), names(&b, &a), "{first} -> {second}");
        assert!(compare_plans(&a, &a).unwrap().is_empty());
    }
}
