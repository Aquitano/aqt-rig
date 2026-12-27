#[test]
fn a_job_cannot_skip_a_check_or_start_twice() {
    trybuild::TestCases::new().compile_fail("tests/ui/*.rs");
}
