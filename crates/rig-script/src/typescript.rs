//! TypeScript to the JavaScript that QuickJS runs, with the way back from its lines to the source's.

use std::collections::HashSet;
use std::path::Path;

use oxc::allocator::{Allocator, ArenaVec, CloneIn, TakeIn};
use oxc::ast::ast::{
    Argument, AssignmentOperator, AssignmentTarget, BindingIdentifier, CallExpression, Class,
    ClassElement, ComputedMemberExpression, Declaration, ExportAllDeclaration,
    ExportFromDeclaration, Expression, IdentifierName, IdentifierReference, ImportDeclaration,
    ImportDeclarationSpecifier, ImportExpression, ImportOrExportKind, MethodDefinitionKind,
    NewExpression, Program, Statement, StaticMemberExpression, StringLiteral, TSEnumDeclaration,
    TSEnumMember, TSImportEqualsDeclaration, TSModuleReference, TaggedTemplateExpression,
    TemplateElement, TemplateElementValue, VariableDeclaration,
};
use oxc::ast::builder::AstBuilder;
use oxc::ast_visit::{Visit, VisitMut, walk, walk_mut};
use oxc::codegen::{Codegen, CodegenOptions, CommentOptions};
use oxc::diagnostics::OxcDiagnostic;
use oxc::parser::Parser;
use oxc::semantic::{IsGlobalReference, Scoping, SemanticBuilder};
use oxc::span::{GetSpan, SPAN, SourceType, Span};
use oxc::transformer::{EnvOptions, Module, TransformOptions, Transformer, TypeScriptOptions};

use crate::{mistakes, nesting};

/// Stands between a dynamic import's specifier and its line, since the call is over when the engine
/// asks for the module.
pub const IMPORT_LINE: char = '\u{10ffff}';

#[derive(Clone, Copy, PartialEq, Eq)]
pub enum Language {
    TypeScript,
    JavaScript,
}

impl Language {
    pub fn source_type(self) -> SourceType {
        match self {
            Self::TypeScript => SourceType::ts(),
            Self::JavaScript => SourceType::mjs(),
        }
    }
}

/// What a script is for.
#[derive(Clone, Copy, PartialEq, Eq)]
pub enum Purpose {
    /// aqt-rig's own helper, which no error points at.
    Helper,
    /// A file of the repo, where the engine has to name the line of every call.
    Repo,
}

/// The stack `strip` may use of the thread that calls it.
pub const STACK: usize = 32 << 20;

/// A function whose one property holds a value for the moment between its evaluation and its use. It is a
/// function since those exist before the module that declares them runs. A file that has the name already
/// gets a longer one. See `Placer`.
const HOLDER: &str = "$aqt_rig_holder";

/// A place in a file, both from 1.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Position {
    pub line: u32,
    pub column: u32,
}

/// An import or a re-export of `names` from the module `specifier`.
pub struct Import {
    pub specifier: String,
    pub line: u32,
    /// Whether the source spells the specifier without an escape.
    pub literal: bool,
    /// The line of the whole statement, which an error about one of its names points at.
    pub statement: u32,
    pub names: Vec<String>,
}

pub struct Script {
    pub code: String,
    pub imports: Vec<Import>,
    lines: Lines,
    map: Vec<Mapping>,
    /// Where the source ends.
    end: Position,
}

struct Mapping {
    generated: (u32, u32),
    source: Position,
}

impl Script {
    /// JavaScript that aqt-rig wrote, which no error points at.
    pub fn written(code: String) -> Self {
        Self {
            code,
            imports: Vec::new(),
            lines: Lines(Vec::new()),
            map: Vec::new(),
            end: Position { line: 0, column: 0 },
        }
    }

    /// The place in the source of a line and a byte column of the code, both from 1. Code that nobody wrote
    /// has none.
    pub fn source_position(&self, line: u32, column: u32) -> Option<Position> {
        let start = self.lines.0.get(line.saturating_sub(1) as usize).copied().unwrap_or_default();
        let bytes = self.code.as_bytes().get(start..).unwrap_or_default();
        // A method that starts a line stands before its indentation.
        let at = bytes.len().min(column.saturating_sub(1) as usize);
        let indentation = bytes[at..].iter().take_while(|&&byte| byte == b'\t').count();
        let before = String::from_utf8_lossy(&bytes[..at + indentation]);
        let place = (line.saturating_sub(1), before.encode_utf16().count() as u32);
        let after = self.map.partition_point(|mapping| mapping.generated <= place);
        let Some(mapping) = self.map.get(after.saturating_sub(1)) else {
            return Some(Position { line, column });
        };
        if mapping.source == self.end {
            return None;
        }
        let (line, column) = mapping.generated;
        let inside = if line == place.0 { place.1.saturating_sub(column) } else { 0 };
        Some(Position { column: mapping.source.column + inside, ..mapping.source })
    }
}

/// The byte each line starts at.
struct Lines(Vec<usize>);

impl Lines {
    /// Ends a line where JavaScript does.
    fn of_source(text: &str) -> Self {
        let mut starts = vec![0];
        let mut chars = text.char_indices().peekable();
        while let Some((at, char)) = chars.next() {
            let crlf = char == '\r' && chars.peek().is_some_and(|&(_, next)| next == '\n');
            if matches!(char, '\n' | '\r' | '\u{2028}' | '\u{2029}') && !crlf {
                starts.push(at + char.len_utf8());
            }
        }
        Self(starts)
    }

    /// Ends a line where QuickJS and the source map do in what oxc prints.
    fn of_code(code: &str) -> Self {
        Self(std::iter::once(0).chain(code.match_indices('\n').map(|(at, _)| at + 1)).collect())
    }

    fn position(&self, offset: u32) -> Position {
        let line = self.0.partition_point(|&start| start <= offset as usize);
        let start = self.0.get(line.saturating_sub(1)).copied().unwrap_or_default();
        Position { line: line as u32, column: offset - start as u32 + 1 }
    }
}

/// Text that is no TypeScript or JavaScript: where, and one line for each reason.
pub struct Unreadable {
    pub line: Option<u32>,
    pub text: String,
}

/// Removes the types of `source`, and keeps its imports as written, so that a type imported without
/// `type` fails as tsc's verbatimModuleSyntax says it would.
pub fn strip(
    source: &str,
    name: &str,
    language: Language,
    purpose: Purpose,
) -> Result<Script, Unreadable> {
    let stack = nesting::stack_for(source);
    if purpose == Purpose::Helper || stack <= STACK {
        return strip_here(source, name, language, purpose);
    }
    let failed = |why: String| Unreadable {
        line: None,
        text: format!("{name}: could not get the memory to read it: {why}"),
    };
    std::thread::scope(|scope| {
        std::thread::Builder::new()
            .stack_size(stack)
            .spawn_scoped(scope, || strip_here(source, name, language, purpose))
            .map_err(|error| failed(error.to_string()))?
            .join()
            .unwrap_or_else(|_| Err(failed("its thread ended".into())))
    })
}

/// The language of a file, or `None` for one that is no TypeScript or JavaScript.
pub fn language_of(name: &str) -> Option<Language> {
    match Path::new(name).extension()?.to_str()? {
        "js" | "mjs" => Some(Language::JavaScript),
        "ts" | "mts" => Some(Language::TypeScript),
        _ => None,
    }
}

/// The line on which a file, once its types are gone, imports, requires or re-exports `specifier`. A
/// file that is no TypeScript or JavaScript imports nothing.
pub fn importing_line(name: &str, source: &str, specifier: &str) -> Option<u32> {
    let language = language_of(name)?;
    let first_line = || {
        let script = strip_here(source, name, language, Purpose::Helper).ok()?;
        let imports = script.imports.iter().filter(|import| import.specifier == specifier);
        imports.map(|import| import.line).chain(calling_line(source, language, specifier)).min()
    };
    std::thread::scope(|scope| {
        std::thread::Builder::new()
            .stack_size(nesting::stack_for(source).max(STACK))
            .spawn_scoped(scope, first_line)
            .ok()?
            .join()
            .ok()?
    })
}

/// The line of the first require of `specifier`, or import() of it as a template. The engine that runs
/// `rig.ts` has neither, but Node does.
fn calling_line(source: &str, language: Language, specifier: &str) -> Option<u32> {
    let allocator = Allocator::default();
    let program = Parser::new(&allocator, source, language.source_type()).parse().program;
    let semantic = SemanticBuilder::new().build(&program).semantic;
    let mut calls = Calls { scoping: semantic.scoping(), specifier, first: None };
    calls.visit_program(&program);
    calls.first.map(|at| Lines::of_source(source).position(at).line)
}

struct Calls<'s> {
    scoping: &'s Scoping,
    specifier: &'s str,
    first: Option<u32>,
}

impl Calls<'_> {
    fn add(&mut self, specifier: Option<&str>, at: Span) {
        if specifier == Some(self.specifier) {
            self.first = Some(self.first.map_or(at.start, |first| first.min(at.start)));
        }
    }

    fn add_expression(&mut self, expression: &Expression<'_>) {
        if let Expression::StringLiteral(text) = expression {
            self.add(text.value.as_str(), text.span);
        } else if let Expression::TemplateLiteral(text) = expression {
            self.add(text.single_quasi().and_then(|text| text.as_str()), text.span);
        }
    }
}

impl<'a> Visit<'a> for Calls<'_> {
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
        if !import.import_kind.is_type()
            && let TSModuleReference::ExternalModuleReference(module) = &import.module_reference
        {
            self.add(module.expression.value.as_str(), module.expression.span);
        }
    }
}

fn strip_here(
    source: &str,
    name: &str,
    language: Language,
    purpose: Purpose,
) -> Result<Script, Unreadable> {
    let allocator = Allocator::default();
    let lines = Lines::of_source(source);
    let unreadable = |diagnostics: Vec<OxcDiagnostic>| {
        let places: Vec<_> = diagnostics
            .iter()
            .map(|diagnostic| {
                let labels = &diagnostic.labels;
                // The second declaration is the one that is wrong.
                let label = if diagnostic.message.contains("already been declared") {
                    labels.last()
                } else {
                    labels.first()
                }?;
                // esbuild points at the end of the file for what goes on to it.
                let open = ["/*", "`"].iter().any(|start| {
                    source
                        .get(label.offset() as usize..)
                        .is_some_and(|rest| rest.starts_with(start))
                });
                let to_the_end = open && diagnostic.message.starts_with("Unterminated");
                Some(lines.position(if to_the_end { source.len() as u32 } else { label.offset() }))
            })
            .collect();
        let text = diagnostics.iter().zip(&places).map(|(diagnostic, place)| match place {
            Some(place) => {
                format!("{name}:{}:{}: {}", place.line, place.column, diagnostic.message)
            }
            None => format!("{name}: {}", diagnostic.message),
        });
        Unreadable {
            text: text.collect::<Vec<_>>().join("\n"),
            line: places.first().copied().flatten().map(|place| place.line),
        }
    };

    // The last character is the place of code that nobody wrote. See `Placer::construct`.
    let ended = allocator.alloc_str(&format!("{source}\n"));
    let parsed = Parser::new(&allocator, ended, language.source_type()).parse();
    if parsed.fatal_error || parsed.diagnostics.has_errors() {
        return Err(unreadable(parsed.diagnostics.into_vec()));
    }
    let mut program = parsed.program;
    let placed = purpose != Purpose::Helper;
    let mut holder = "";
    if placed && let Some(place) = nesting::too_deep(&program) {
        return Err(unreadable(vec![place]));
    }
    let builder = AstBuilder::from_program(&allocator, &program);
    let mut reader =
        ImportReader { allocator: &allocator, builder, source, lines: &lines, imports: Vec::new() };
    reader.visit_program(&mut program);
    let imports = reader.imports;
    if placed {
        let builder = AstBuilder::from_program(&allocator, &program);
        let names = Names::of(&program);
        holder = allocator.alloc_str(&names.free_holder());
        Placer { allocator: &allocator, builder, source, lines: &lines, names, holder }
            .visit_program(&mut program);
    }

    let semantic =
        SemanticBuilder::new().with_check_syntax_error(true).with_enum_eval(true).build(&program);
    if semantic.diagnostics.has_errors() {
        return Err(unreadable(semantic.diagnostics.into_vec()));
    }
    let scoping = semantic.semantic.into_scoping();
    let mistakes = if placed { mistakes::mistakes(&program, &scoping, source) } else { Vec::new() };
    if !mistakes.is_empty() {
        return Err(unreadable(mistakes));
    }
    // A name that nothing in the file declares can only be a type, as esbuild sees it.
    if language == Language::TypeScript {
        for statement in &mut program.body {
            if let Statement::ExportNamedDeclaration(export) = statement {
                export.specifiers.retain(|specifier| {
                    scoping.get_root_binding(specifier.local.name().as_str().into()).is_some()
                });
            }
        }
    }
    let options = TransformOptions {
        typescript: TypeScriptOptions {
            only_remove_type_imports: true,
            ..TypeScriptOptions::default()
        },
        // Keeps `import x = require()` a call of require, which the engine then does not find.
        env: EnvOptions { module: Module::CommonJS, ..EnvOptions::default() },
        ..TransformOptions::default()
    };
    let transformed = Transformer::new(&allocator, Path::new(name), &options)
        .build_with_scoping(scoping, &mut program);
    // Its warnings are about code it gives another meaning.
    if !transformed.diagnostics.is_empty() {
        return Err(unreadable(transformed.diagnostics.into_vec()));
    }
    let printed = Codegen::new()
        .with_options(CodegenOptions {
            comments: CommentOptions::disabled(),
            source_map_path: Some(name.into()),
            ..CodegenOptions::default()
        })
        .build(&program);
    let holder = if placed { format!("function {holder}() {{}}\n") } else { String::new() };
    let map = printed.map.iter().flat_map(|map| map.get_tokens());
    Ok(Script {
        map: map
            .filter(|token| token.get_source_id().is_some())
            .map(|token| Mapping {
                generated: (token.get_dst_line(), token.get_dst_col()),
                source: Position {
                    line: token.get_src_line() + 1,
                    column: token.get_src_col() + 1,
                },
            })
            .collect(),
        lines: Lines::of_code(&printed.code),
        code: printed.code + &holder,
        imports,
        end: lines.position(source.len() as u32),
    })
}

/// Lists the imports of a file, takes off their attributes, and puts its line behind the specifier
/// of each import().
struct ImportReader<'a, 's> {
    allocator: &'a Allocator,
    builder: AstBuilder<'a>,
    source: &'s str,
    lines: &'s Lines,
    imports: Vec<Import>,
}

impl ImportReader<'_, '_> {
    fn add(&mut self, specifier: &StringLiteral<'_>, statement: u32, names: Vec<String>) {
        // A lone surrogate is in no path, and the engine refuses the import at run time.
        let Some(value) = specifier.value.as_str() else { return };
        let written = self.source.get(
            specifier.span.start as usize + 1..(specifier.span.end as usize).saturating_sub(1),
        );
        self.imports.push(Import {
            specifier: value.into(),
            line: self.lines.position(specifier.span.start).line,
            literal: written == Some(value),
            statement: self.lines.position(statement).line,
            names,
        });
    }
}

impl<'a> VisitMut<'a> for ImportReader<'a, '_> {
    fn visit_import_declaration(&mut self, import: &mut ImportDeclaration<'a>) {
        import.with_clause = None;
        if import.import_kind.is_type() {
            return;
        }
        let names = import.specifiers.iter().flatten().filter_map(|specifier| match specifier {
            ImportDeclarationSpecifier::ImportSpecifier(named) if named.import_kind.is_type() => {
                None
            }
            ImportDeclarationSpecifier::ImportSpecifier(named) => {
                Some(named.imported.name().to_string())
            }
            ImportDeclarationSpecifier::ImportDefaultSpecifier(_) => Some("default".into()),
            ImportDeclarationSpecifier::ImportNamespaceSpecifier(_) => None,
        });
        self.add(&import.source, import.span.start, names.collect());
    }

    /// A re-export whose names are all types still runs the module, as an import of only types does.
    fn visit_statement(&mut self, statement: &mut Statement<'a>) {
        walk_mut::walk_statement(self, statement);
        if let Statement::ExportFromDeclaration(export) = statement
            && !export.export_kind.is_type()
            && export.specifiers.iter().all(|specifier| specifier.export_kind.is_type())
        {
            let source = export.source.clone_in(self.allocator);
            *statement = Statement::new_import_declaration(
                export.span,
                None,
                source,
                None,
                None,
                ImportOrExportKind::Value,
                &self.builder,
            );
        }
    }

    fn visit_export_from_declaration(&mut self, export: &mut ExportFromDeclaration<'a>) {
        export.with_clause = None;
        if export.export_kind.is_type() {
            return;
        }
        let names = export.specifiers.iter().filter(|specifier| !specifier.export_kind.is_type());
        self.add(
            &export.source,
            export.span.start,
            names.map(|specifier| specifier.local.name().to_string()).collect(),
        );
    }

    fn visit_export_all_declaration(&mut self, export: &mut ExportAllDeclaration<'a>) {
        export.with_clause = None;
        if !export.export_kind.is_type() {
            self.add(&export.source, export.span.start, Vec::new());
        }
    }

    fn visit_import_expression(&mut self, import: &mut ImportExpression<'a>) {
        walk_mut::walk_import_expression(self, import);
        if let Expression::StringLiteral(specifier) = &import.source {
            self.add(specifier, import.span.start, Vec::new());
        }
        import.options = None;
        let builder = &self.builder;
        let line = format!("{IMPORT_LINE}{}", self.lines.position(import.source.span().start).line);
        let text = |text: &str, tail| {
            let text = self.allocator.alloc_str(text);
            TemplateElement::new(
                SPAN,
                TemplateElementValue { raw: text.into(), cooked: Some(text.into()) },
                tail,
                builder,
            )
        };
        let specifier =
            std::mem::replace(&mut import.source, Expression::new_null_literal(SPAN, builder));
        import.source = Expression::new_template_literal(
            SPAN,
            ArenaVec::from_array_in([text("", false), text(&line, true)], builder),
            ArenaVec::from_array_in([specifier], builder),
            builder,
        );
    }
}

/// Makes the engine name the right place. QuickJS notes a place at names and operators, so what runs once
/// the arguments of a call are evaluated, the call itself among it, has the place of the last name in
/// them. `f(a, b.c)` becomes `f(a, (holder.held = b.c, holder.held))`, whose last name stands for the
/// parenthesis of the call.
struct Placer<'a, 's> {
    allocator: &'a Allocator,
    builder: AstBuilder<'a>,
    source: &'s str,
    lines: &'s Lines,
    names: Names,
    holder: &'a str,
}

/// Moves everything to the end of the file.
struct AtEnd(u32);

impl VisitMut<'_> for AtEnd {
    fn visit_span(&mut self, span: &mut Span) {
        // The code generator notes no place for an empty one.
        *span = Span::new(self.0, self.0 + 1);
    }
}

/// The names a file has for its constants, for its enums, and for anything that starts as `HOLDER`.
#[derive(Default)]
struct Names {
    constants: HashSet<String>,
    enums: HashSet<String>,
    like_holder: HashSet<String>,
}

impl Names {
    fn of(program: &Program<'_>) -> Self {
        let mut names = Self::default();
        names.visit_program(program);
        names
    }

    fn free_holder(&self) -> String {
        let mut holder = HOLDER.to_owned();
        while self.like_holder.contains(&holder) {
            holder.push('_');
        }
        holder
    }

    fn add_like_holder(&mut self, name: &str) {
        if name.starts_with(HOLDER) {
            self.like_holder.insert(name.into());
        }
    }
}

impl<'a> Visit<'a> for Names {
    fn visit_binding_identifier(&mut self, name: &BindingIdentifier<'a>) {
        self.add_like_holder(&name.name);
    }

    fn visit_identifier_reference(&mut self, name: &IdentifierReference<'a>) {
        self.add_like_holder(&name.name);
    }

    fn visit_ts_enum_declaration(&mut self, declaration: &TSEnumDeclaration<'a>) {
        self.enums.insert(declaration.id.name.to_string());
        walk::walk_ts_enum_declaration(self, declaration);
    }

    fn visit_variable_declaration(&mut self, declaration: &VariableDeclaration<'a>) {
        if declaration.kind.is_const() {
            for declarator in &declaration.declarations {
                let names = declarator.id.get_binding_identifiers();
                self.constants.extend(names.iter().map(|name| name.name.to_string()));
            }
        }
        walk::walk_variable_declaration(self, declaration);
    }
}

/// Removes the types from the value of an enum's member. oxc finds no constant behind a cast.
struct Untyped<'b, 'a>(&'b AstBuilder<'a>);

impl<'a> VisitMut<'a> for Untyped<'_, 'a> {
    fn visit_expression(&mut self, value: &mut Expression<'a>) {
        *value = value.take_in(self.0).into_inner_expression();
        walk_mut::walk_expression(self, value);
    }
}

/// What `Placer::hold` wrapped.
pub fn unheld<'e, 'a>(value: &'e Expression<'a>) -> Option<&'e Expression<'a>> {
    let Expression::SequenceExpression(sequence) = value else { return None };
    let Some(Expression::AssignmentExpression(assignment)) = sequence.expressions.first() else {
        return None;
    };
    let AssignmentTarget::StaticMemberExpression(target) = &assignment.left else { return None };
    let object = target.object.get_identifier_reference()?;
    object.name.starts_with(HOLDER).then_some(&assignment.right)
}

impl<'a> Placer<'a, '_> {
    fn holder(&self, at: u32) -> Expression<'a> {
        Expression::new_identifier(Span::new(at, at + 1), self.holder, &self.builder)
    }

    fn replace(
        &self,
        value: &mut Expression<'a>,
        with: impl FnOnce(Expression<'a>) -> Expression<'a>,
    ) {
        *value = with(value.take_in(&self.builder));
    }

    /// QuickJS gives an assignment to a constant the place of the last code before the next jump target,
    /// so `c = 1` becomes `holder ? (holder.held = c = 1, holder.held) : 0`.
    fn end_at_start(&self, value: &mut Expression<'a>) {
        let (builder, at) = (&self.builder, value.span().start);
        self.hold(value, at);
        self.replace(value, |held| {
            let zero = Expression::new_null_literal(SPAN, builder);
            Expression::new_conditional_expression(SPAN, self.holder(at), held, zero, builder)
        });
    }

    /// Wraps `value` so that the engine is at the offset `at` once it is evaluated.
    fn hold(&self, value: &mut Expression<'a>, at: u32) {
        let builder = &self.builder;
        let inner = std::mem::replace(value, Expression::new_null_literal(SPAN, builder));
        let span = inner.span();
        let held = || IdentifierName::new(Span::new(at, at + 1), "held", builder);
        let target = AssignmentTarget::new_static_member_expression(
            SPAN,
            self.holder(span.start),
            held(),
            false,
            builder,
        );
        let assigned = Expression::new_assignment_expression(
            SPAN,
            AssignmentOperator::Assign,
            target,
            inner,
            builder,
        );
        let read =
            Expression::new_static_member_expression(SPAN, self.holder(at), held(), false, builder);
        *value = Expression::new_sequence_expression(
            span,
            ArenaVec::from_array_in([assigned, read], builder),
            builder,
        );
    }

    /// QuickJS has a frame for a constructor that nobody wrote, so this writes one, at the end of the file,
    /// where nothing else stands.
    fn construct(&self, class: &mut Class<'a>) {
        let text = if class.heritage.is_some() {
            "class A extends A { constructor(...values) { super(...values); } }"
        } else {
            "class A { constructor() {} }"
        };
        let mut program = Parser::new(self.allocator, text, SourceType::mjs()).parse().program;
        AtEnd(self.source.len() as u32).visit_program(&mut program);
        if let Some(Statement::ClassDeclaration(written)) = program.body.first_mut() {
            class.body.body.append(&mut written.body.body);
        }
    }

    fn hold_last(&self, arguments: &mut ArenaVec<'a, Argument<'a>>, at: u32) {
        let last = arguments.last_mut().and_then(|argument| {
            if let Argument::SpreadElement(spread) = argument {
                Some(&mut spread.argument)
            } else {
                argument.as_expression_mut()
            }
        });
        if let Some(last) = last {
            self.hold(last, at);
        }
    }

    /// The object of a member that stands on a later line, whose place the engine does not note, or `this`,
    /// which has no place either, so that a getter would be called from nowhere.
    fn hold_object(&self, object: &mut Expression<'a>, member: u32) {
        let line = |offset| self.lines.position(offset).line;
        let this = matches!(object, Expression::ThisExpression(_));
        if (this || line(object.span().start) != line(member))
            && !matches!(object, Expression::Super(_))
            && !may_stop_early(object)
            && !self.is_enum(object)
        {
            self.hold(object, member);
        }
    }

    /// Whether the object is an enum, whose members oxc has to recognise in the values of another one.
    fn is_enum(&self, object: &Expression<'a>) -> bool {
        let name = object
            .as_member_expression()
            .and_then(|member| member.static_property_name()?.as_str())
            .or_else(|| Some(object.get_identifier_reference()?.name.as_str()));
        name.is_some_and(|name| self.names.enums.contains(name))
    }

    fn destructured_from(declaration: &VariableDeclaration<'a>) -> Option<u32> {
        let patterns = declaration
            .declarations
            .iter()
            .filter(|declarator| declarator.id.is_destructuring_pattern());
        patterns
            .filter_map(|declarator| declarator.init.as_ref())
            .map(|init| init.span().start)
            .next()
    }
}

/// What a member or a call stands on, and whether `?.` leads from there.
fn stands_on<'e, 'a>(value: &'e Expression<'a>) -> Option<(&'e Expression<'a>, bool)> {
    if let Some(member) = value.as_member_expression() {
        return Some((member.object(), member.optional()));
    }
    if let Expression::CallExpression(call) = value {
        return Some((&call.callee, call.optional));
    }
    if let Expression::TaggedTemplateExpression(tagged) = value {
        return Some((&tagged.tag, false));
    }
    None
}

fn starts_with_new(value: &Expression<'_>) -> bool {
    let value = value.get_inner_expression();
    matches!(value, Expression::NewExpression(_))
        || stands_on(value).is_some_and(|(first, _)| starts_with_new(first))
}

/// Whether the expression is part of a chain that `?.` can end, which parentheses would cut.
fn may_stop_early(value: &Expression<'_>) -> bool {
    if let Expression::TSNonNullExpression(value) = value {
        return may_stop_early(&value.expression);
    }
    stands_on(value).is_some_and(|(first, optional)| optional || may_stop_early(first))
}

impl<'a> VisitMut<'a> for Placer<'a, '_> {
    /// Destructuring notes no place, so it gets that of the statement before it.
    fn visit_statements(&mut self, statements: &mut ArenaVec<'a, Statement<'a>>) {
        walk_mut::walk_statements(self, statements);
        let mut at = 0;
        while let Some(statement) = statements.get(at) {
            let declaration = if let Statement::ExportDeclaration(export) = statement {
                if let Declaration::VariableDeclaration(declaration) = &export.declaration {
                    Some(declaration)
                } else {
                    None
                }
            } else if let Statement::VariableDeclaration(declaration) = statement {
                Some(declaration)
            } else {
                None
            };
            let from = declaration.and_then(|declaration| Self::destructured_from(declaration));
            if let Some(from) = from {
                statements.insert(
                    at,
                    Statement::new_expression_statement(SPAN, self.holder(from), &self.builder),
                );
                at += 1;
            }
            at += 1;
        }
    }

    fn visit_expression(&mut self, value: &mut Expression<'a>) {
        walk_mut::walk_expression(self, value);
        let constant =
            |target: Option<&str>| target.is_some_and(|name| self.names.constants.contains(name));
        if let Expression::AssignmentExpression(assignment) = value {
            if assignment.left.is_assignment_target_pattern() {
                let first = self.holder(assignment.right.span().start);
                self.replace(value, |assignment| {
                    let both = ArenaVec::from_array_in([first, assignment], &self.builder);
                    Expression::new_sequence_expression(SPAN, both, &self.builder)
                });
            } else if constant(assignment.left.get_identifier_name()) {
                self.end_at_start(value);
            }
        } else if let Expression::UpdateExpression(update) = value
            && constant(update.argument.get_identifier_name())
        {
            self.end_at_start(value);
        }
    }

    fn visit_ts_enum_member(&mut self, member: &mut TSEnumMember<'a>) {
        if let Some(value) = &mut member.initializer {
            Untyped(&self.builder).visit_expression(value);
        }
        walk_mut::walk_ts_enum_member(self, member);
    }

    fn visit_class(&mut self, class: &mut Class<'a>) {
        walk_mut::walk_class(self, class);
        let written = class.body.body.iter().any(|element| {
            matches!(element, ClassElement::MethodDefinition(method) if method.kind == MethodDefinitionKind::Constructor)
        });
        if !written && !class.declare {
            self.construct(class);
        }
    }

    fn visit_call_expression(&mut self, call: &mut CallExpression<'a>) {
        walk_mut::walk_call_expression(self, call);
        let end =
            call.type_arguments.as_ref().map_or(call.callee.span().end, |types| types.span.end);
        let parenthesis = self.source.get(end as usize..).and_then(|rest| rest.find('('));
        self.hold_last(&mut call.arguments, end + parenthesis.unwrap_or_default() as u32);
    }

    fn visit_new_expression(&mut self, new: &mut NewExpression<'a>) {
        walk_mut::walk_new_expression(self, new);
        // QuickJS reads `new new A().b()`, as oxc prints it, as a call of b.
        if starts_with_new(&new.callee) {
            self.hold(&mut new.callee, new.span.start);
        }
        self.hold_last(&mut new.arguments, new.span.start);
    }

    fn visit_tagged_template_expression(&mut self, tagged: &mut TaggedTemplateExpression<'a>) {
        walk_mut::walk_tagged_template_expression(self, tagged);
        if let Some(last) = tagged.quasi.expressions.last_mut() {
            self.hold(last, tagged.quasi.span.start);
        }
    }

    fn visit_static_member_expression(&mut self, member: &mut StaticMemberExpression<'a>) {
        walk_mut::walk_static_member_expression(self, member);
        self.hold_object(&mut member.object, member.property.span.start);
    }

    fn visit_computed_member_expression(&mut self, member: &mut ComputedMemberExpression<'a>) {
        walk_mut::walk_computed_member_expression(self, member);
        self.hold_object(&mut member.object, member.expression.span().start);
    }
}
