#![allow(clippy::unwrap_used)]
mod repos;

use repos::{Repo, module_repo, small_repos};
use rig_script::{Limits, evaluate};

#[test]
fn plans_and_diagnostics_are_repeatable() {
    let area = tempfile::tempdir().unwrap();
    let home = area.path().canonicalize().unwrap().join("home folder");
    let modules = home.join("modules");
    module_repo(&modules);
    let build = |root: &std::path::Path| {
        let mut printed = Vec::new();
        let built = evaluate(root, Some(&home), &Limits::default(), &mut |line| {
            printed.push(line.to_string())
        });
        let result = built.map(|b| (b.plan.get().to_owned(), b.files)).map_err(|e| e.to_string());
        (result, printed)
    };
    let example = build(&modules);
    assert!(example.0.is_ok(), "{example:?}");
    assert_eq!(example, build(&modules));
    std::fs::write(home.join("outside.ts"), "export const outside = 1;\n").unwrap();
    for (n, Repo { name, files, links }) in small_repos().into_iter().enumerate() {
        let root = home.join(format!("repo {n}"));
        for (file, text) in files {
            let path = root.join(file);
            std::fs::create_dir_all(path.parent().unwrap()).unwrap();
            std::fs::write(path, text).unwrap();
        }
        #[cfg(unix)]
        for (link, target) in links {
            std::os::unix::fs::symlink(target, root.join(link)).unwrap();
        }
        #[cfg(not(unix))]
        if !links.is_empty() {
            continue;
        }
        assert_eq!(build(&root), build(&root), "{name}");
    }
}
