use rig_sync::{Revision, SyncSource};

fn advance<S: SyncSource>(source: &S, from: &Revision, incoming: &Revision) {
    let _ = source.advance(from, incoming);
}

fn main() {}
