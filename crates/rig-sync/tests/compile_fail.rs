// What does not compile is the same on every system, and each run builds the crates once more.
#![cfg(target_os = "linux")]

#[test]
fn the_checkout_moves_only_to_an_admitted_revision() {
    trybuild::TestCases::new().compile_fail("tests/ui/*.rs");
}
