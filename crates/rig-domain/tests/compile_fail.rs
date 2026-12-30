// What does not compile is the same on every system, and each run builds the crates once more.
#![cfg(target_os = "linux")]

#[test]
fn a_run_cannot_skip_or_repeat_a_step() {
    trybuild::TestCases::new().compile_fail("tests/ui/*.rs");
}
