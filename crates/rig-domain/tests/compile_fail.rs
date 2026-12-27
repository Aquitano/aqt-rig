#[test]
fn a_run_cannot_skip_or_repeat_a_step() {
    trybuild::TestCases::new().compile_fail("tests/ui/*.rs");
}
