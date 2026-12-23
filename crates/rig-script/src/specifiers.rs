//! Where a file of the repo names the modules it imports, for an edit that points them elsewhere.

use std::ops::Range;

use oxc::allocator::Allocator;
use oxc::ast::ast::{
    CallExpression, ExportAllDeclaration, ExportFromDeclaration, Expression, ImportDeclaration,
    ImportExpression, StringLiteral, TSImportEqualsDeclaration, TSModuleReference,
};
use oxc::ast_visit::{Visit, walk};
use oxc::parser::Parser;
use oxc::semantic::{IsGlobalReference, Scoping, SemanticBuilder};
use oxc::span::Span;

use crate::nesting;
use crate::typescript::{STACK, language_of};

/// A module that a file imports, re-exports or requires, also for its types alone.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Specifier {
    pub module: String,
    /// The bytes of the source between its quotes.
    pub text: Range<usize>,
}

/// Every module `source` names in a plain string, in the order of the text. A name that is put
/// together or has an escape is left out, and so is one in a type such as `import("x").Y`. The error
/// says why the file cannot be read.
pub fn specifiers(name: &str, source: &str) -> Result<Vec<Specifier>, String> {
    let unread = |why: &str| format!("{name}: {why}");
    let Some(language) = language_of(name) else { return Ok(Vec::new()) };
    let read = || {
        let allocator = Allocator::default();
        let parsed = Parser::new(&allocator, source, language.source_type()).parse();
        if parsed.fatal_error || parsed.diagnostics.has_errors() {
            let diagnostics = parsed.diagnostics.into_vec();
            let why = diagnostics.first().map_or("does not parse", |first| &first.message);
            return Err(unread(why));
        }
        let semantic = SemanticBuilder::new().build(&parsed.program).semantic;
        let mut reader = Reader { source, scoping: semantic.scoping(), found: Vec::new() };
        reader.visit_program(&parsed.program);
        reader.found.sort_by_key(|specifier| specifier.text.start);
        Ok(reader.found)
    };
    std::thread::scope(|scope| {
        std::thread::Builder::new()
            .stack_size(nesting::stack_for(source).max(STACK))
            .spawn_scoped(scope, read)
            .map_err(|error| unread(&error.to_string()))?
            .join()
            .unwrap_or_else(|_| Err(unread("its thread ended")))
    })
}

struct Reader<'s> {
    source: &'s str,
    scoping: &'s Scoping,
    found: Vec<Specifier>,
}

impl Reader<'_> {
    fn add(&mut self, module: Option<&str>, quoted: Span) {
        // A string that is no Unicode names no module.
        let Some(module) = module else { return };
        let text = quoted.start as usize + 1..(quoted.end as usize).saturating_sub(1);
        if self.source.get(text.clone()) == Some(module) {
            self.found.push(Specifier { module: module.into(), text });
        }
    }

    fn add_literal(&mut self, literal: &StringLiteral<'_>) {
        self.add(literal.value.as_str(), literal.span);
    }

    fn add_expression(&mut self, expression: &Expression<'_>) {
        if let Expression::StringLiteral(literal) = expression {
            self.add_literal(literal);
        } else if let Expression::TemplateLiteral(template) = expression
            && let Some(module) = template.single_quasi()
        {
            self.add(module.as_str(), template.span);
        }
    }
}

impl<'a> Visit<'a> for Reader<'_> {
    fn visit_import_declaration(&mut self, import: &ImportDeclaration<'a>) {
        self.add_literal(&import.source);
    }

    fn visit_export_all_declaration(&mut self, export: &ExportAllDeclaration<'a>) {
        self.add_literal(&export.source);
    }

    fn visit_export_from_declaration(&mut self, export: &ExportFromDeclaration<'a>) {
        self.add_literal(&export.source);
    }

    fn visit_import_expression(&mut self, import: &ImportExpression<'a>) {
        self.add_expression(&import.source);
        walk::walk_import_expression(self, import);
    }

    fn visit_call_expression(&mut self, call: &CallExpression<'a>) {
        // A require that the file declares can be anything.
        if let Expression::Identifier(callee) = &call.callee
            && callee.name == "require"
            && callee.is_global_reference(self.scoping)
            && let [argument] = &call.arguments[..]
            && let Some(argument) = argument.as_expression()
        {
            self.add_expression(argument);
        }
        walk::walk_call_expression(self, call);
    }

    fn visit_ts_import_equals_declaration(&mut self, import: &TSImportEqualsDeclaration<'a>) {
        if let TSModuleReference::ExternalModuleReference(module) = &import.module_reference {
            self.add_literal(&module.expression);
        }
    }
}

#[cfg(test)]
mod tests {
    #![allow(clippy::unwrap_used)]

    use super::specifiers;

    #[test]
    fn every_import_of_the_code_is_found_and_no_other_text() {
        let source = r#"
import { a } from "one";
import type { A } from 'two';
export * from "three";
export type { B } from "four";
const later = () => import(`five`);
const old = require("six");
// import { c } from "comment";
const text = 'import { d } from "text"';
type T = import("type").T;
const joined = import("jo" + "ined");
const escaped = import("esc\u0061ped");
function own(require: (name: string) => void) { require("argument"); }
"#;
        let found = specifiers("modules/a.ts", source).unwrap();
        let named: Vec<_> = found.iter().map(|specifier| specifier.module.as_str()).collect();
        assert_eq!(named, ["one", "two", "three", "four", "five", "six"]);
        for specifier in &found {
            assert_eq!(source.get(specifier.text.clone()), Some(specifier.module.as_str()));
        }
        assert!(specifiers("a.ts", "import {").unwrap_err().starts_with("a.ts: "));
        assert_eq!(specifiers("README.md", "import {"), Ok(Vec::new()));
    }
}
