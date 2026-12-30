// What does not compile is the same on every system, and each run builds the crates once more.
#![cfg(target_os = "linux")]

#[test]
fn a_job_cannot_skip_a_check_or_start_twice() {
    trybuild::TestCases::new().compile_fail("tests/ui/*.rs");
}
