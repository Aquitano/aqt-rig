mod documents;
mod program;

use std::{fs::File, io::BufReader, path::PathBuf};
fn main() {
    let dir = PathBuf::from(std::env::args_os().nth(1).unwrap());
    rig_design_probe::compare(BufReader::new(File::open(dir.join("cases.jsonl")).unwrap()));
    for sample in ["example", "argus"] {
        program::compare(&dir, sample);
    }
    documents::compare(&dir);
}
