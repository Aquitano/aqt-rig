use rig_domain::{Intent, Mode};

fn main() {
    let _: Intent<u8, u8> = Intent::Release(Mode::Enforce);
}
