#[test]
fn the_checkout_moves_only_to_an_admitted_revision() {
    trybuild::TestCases::new().compile_fail("tests/ui/*.rs");
}
