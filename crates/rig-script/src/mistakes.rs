//! Code that would run and build a plan that is not what it says.

use std::collections::{HashMap, HashSet};

use oxc::ast::ast::{
    Argument, BinaryExpression, BindingPattern, CallExpression, ConditionalExpression, Declaration,
    DoWhileStatement, Expression, ForStatement, FormalParameter, FormalParameters,
    IdentifierReference, IfStatement, ImportDeclarationSpecifier, LogicalExpression,
    ObjectPropertyKind, Program, Statement, SwitchStatement, TSNamespaceDeclaration,
    TSNamespaceDeclarationBody, TSType, TSTypeAnnotation, TSTypeName, UnaryExpression,
    VariableDeclaration, WhileStatement,
};
use oxc::ast_visit::{Visit, walk};
use oxc::diagnostics::OxcDiagnostic;
use oxc::semantic::{ScopeId, Scoping, SymbolId};
use oxc::span::{GetSpan, Span};
use oxc::syntax::operator::{LogicalOperator, UnaryOperator};
use oxc::syntax::reference::ReferenceId;

use crate::typescript::unheld;

/// The facts internal/rigts/helper.ts gives a machine as values that only apply knows. m.os is a text.
const FACTS: [&str; 5] = ["home", "user", "hostname", "arch", "wsl"];

pub fn mistakes(program: &Program<'_>, scoping: &Scoping, source: &str) -> Vec<OxcDiagnostic> {
    let mut found = namespaces(program, scoping);
    let mut conditions = Conditions {
        scoping,
        source,
        names: HashMap::new(),
        tested: HashSet::new(),
        only_tested: Vec::new(),
        found: Vec::new(),
    };
    conditions.imports(program);
    if !conditions.names.is_empty() {
        // A function can test a constant that is declared after it, so the names have to be known first.
        loop {
            let known = conditions.names.len();
            conditions.visit_program(program);
            if conditions.names.len() == known {
                break;
            }
            conditions.tested.clear();
            conditions.only_tested.clear();
            conditions.found.clear();
        }
        found.append(&mut conditions.reported());
    }
    found
}

fn mistake(message: String, at: Span) -> OxcDiagnostic {
    OxcDiagnostic::error(message).with_label(at)
}

/// What a name or an expression stands for.
#[derive(Clone)]
enum Known {
    /// `import * as rig from "aqt-rig"`.
    Helper,
    Env,
    /// The argument of a profile's function, by the name it has there. `cast` says that its type was
    /// asserted, so it may be a machine without `wsl`.
    Machine {
        name: String,
        cast: bool,
    },
    /// The function profile().
    Profile,
    /// A type of such an argument.
    MachineType,
    /// The type of a function that takes one.
    ModuleType,
    Value(Value),
}

/// An object that stands for what only apply knows.
#[derive(Clone)]
struct Value {
    /// As rig.ts can write it.
    text: String,
    kind: Kind,
    or: Or,
}

#[derive(Clone, Copy, PartialEq, Eq)]
enum Kind {
    /// A value of the machine, such as env.NAME.
    Value,
    /// Something apply decides, such as env.NAME.is("x").
    Condition,
}

/// What an expression may give in place of the object.
#[derive(Clone, Copy, PartialEq, Eq)]
enum Or {
    Nothing,
    /// Something that counts as false, as in `m.os === "linux" && m.wsl`. Asking which of the two it is
    /// can be right.
    Falsy,
    /// Something that counts as true, as in `options.name || env.NAME`.
    Truthy,
}

impl Value {
    fn of_machine(text: String) -> Self {
        Self { text, kind: Kind::Value, or: Or::Nothing }
    }

    /// The value where `or` may stand in its place too.
    fn or(self, or: Or) -> Option<Self> {
        (self.or == Or::Nothing || self.or == or).then_some(Self { or, ..self })
    }
}

fn exported(name: &str) -> Option<Known> {
    match name {
        "env" => Some(Known::Env),
        "profile" => Some(Known::Profile),
        "Machine" | "Linux" | "Mac" | "Windows" => Some(Known::MachineType),
        "Module" => Some(Known::ModuleType),
        _ => None,
    }
}

/// Finds a value of the machine where only its content would make sense: it is an object, so it counts
/// as true and equals nothing.
struct Conditions<'s> {
    scoping: &'s Scoping,
    source: &'s str,
    names: HashMap<SymbolId, Known>,
    /// Where a name only decides something by being true or not.
    tested: HashSet<ReferenceId>,
    /// Mistakes only if their name is used for nothing else, since the value may not be there.
    only_tested: Vec<(SymbolId, OxcDiagnostic)>,
    found: Vec<OxcDiagnostic>,
}

impl Conditions<'_> {
    fn imports(&mut self, program: &Program<'_>) {
        for statement in &program.body {
            let Statement::ImportDeclaration(import) = statement else { continue };
            if import.source.value.as_str() != Some("aqt-rig") {
                continue;
            }
            for specifier in import.specifiers.iter().flatten() {
                let known = match specifier {
                    ImportDeclarationSpecifier::ImportSpecifier(named) => {
                        exported(named.imported.name().as_ref())
                    }
                    ImportDeclarationSpecifier::ImportDefaultSpecifier(_) => None,
                    ImportDeclarationSpecifier::ImportNamespaceSpecifier(_) => Some(Known::Helper),
                };
                if let (Some(symbol), Some(known)) = (specifier.local().symbol_id.get(), known) {
                    self.names.insert(symbol, known);
                }
            }
        }
    }

    fn reported(self) -> Vec<OxcDiagnostic> {
        let Self { scoping, tested, only_tested, mut found, .. } = self;
        found.extend(only_tested.into_iter().filter_map(|(symbol, mistake)| {
            let mut uses = scoping.get_resolved_reference_ids(symbol).iter();
            uses.all(|reference| tested.contains(reference)).then_some(mistake)
        }));
        // An operand of `||` is met on its own and in the condition around it.
        let mut places = HashSet::new();
        found.retain(|mistake| {
            mistake.labels.first().is_none_or(|label| places.insert(label.offset()))
        });
        found
    }

    fn symbol(&self, name: &IdentifierReference<'_>) -> Option<SymbolId> {
        self.scoping.get_reference(name.reference_id.get()?).symbol_id()
    }

    fn named(&self, name: &IdentifierReference<'_>) -> Option<Known> {
        self.names.get(&self.symbol(name)?).cloned()
    }

    fn known(&self, value: &Expression<'_>) -> Option<Known> {
        let cast = is_cast(value);
        let value = plain(value);
        if let Expression::Identifier(name) = value {
            let mut known = self.named(name)?;
            if let Known::Machine { cast: before, .. } = &mut known {
                *before |= cast;
            }
            return Some(known);
        }
        if let Some(member) = value.as_member_expression() {
            let name = member.static_property_name()?;
            return member_of(&self.known(member.object())?, name.as_str()?);
        }
        if let Expression::LogicalExpression(logical) = value {
            let (left, right) = (self.value(&logical.left), &logical.right);
            return match (logical.operator, left) {
                (LogicalOperator::And, _) => self.value(right)?.or(Or::Falsy),
                (LogicalOperator::Or | LogicalOperator::Coalesce, Some(left))
                    if left.or != Or::Falsy =>
                {
                    Some(left)
                }
                (LogicalOperator::Or, _) => self.value(right)?.or(Or::Truthy),
                (LogicalOperator::Coalesce, _) => None,
            }
            .map(Known::Value);
        }
        if let Expression::ConditionalExpression(either) = value {
            let sides = [&either.consequent, &either.alternate];
            return match sides.map(|side| self.value(side)) {
                [Some(value), Some(other)] => (value.or == other.or).then_some(value),
                [Some(value), None] if is_falsy(sides[1]) => value.or(Or::Falsy),
                [None, Some(value)] if is_falsy(sides[0]) => value.or(Or::Falsy),
                [Some(_), None] | [None, Some(_) | None] => None,
            }
            .map(Known::Value);
        }
        let Expression::CallExpression(call) = value else { return None };
        let method = call.callee.as_member_expression()?;
        let value = self.value(method.object()).filter(|value| value.kind == Kind::Value)?;
        let (text, kind) = match method.static_property_name()?.as_str()? {
            "or" => (value.text, Kind::Value),
            "is" => {
                let argument = call.arguments.first().and_then(Argument::as_expression);
                let text = format!("{}.is({})", value.text, self.literal(argument));
                (text, Kind::Condition)
            }
            _ => return None,
        };
        Some(Known::Value(Value { text, kind, or: Or::Nothing }))
    }

    fn value(&self, expression: &Expression<'_>) -> Option<Value> {
        if let Some(Known::Value(value)) = self.known(expression) { Some(value) } else { None }
    }

    /// The source of a literal, or a word for any other value.
    fn literal(&self, value: Option<&Expression<'_>>) -> &str {
        value
            .map(plain)
            .filter(|value| {
                matches!(
                    value,
                    Expression::StringLiteral(_)
                        | Expression::NumericLiteral(_)
                        | Expression::BooleanLiteral(_)
                )
            })
            .and_then(|value| {
                self.source.get(value.span().start as usize..value.span().end as usize)
            })
            .unwrap_or("value")
    }

    /// Notes what the names in `pattern` stand for once it holds `known`.
    fn bind(&mut self, pattern: &BindingPattern<'_>, mut known: Known) {
        match pattern {
            BindingPattern::BindingIdentifier(name) => {
                if let Known::Machine { name: own, .. } = &mut known {
                    *own = name.name.to_string();
                }
                if let Some(symbol) = name.symbol_id.get() {
                    self.names.insert(symbol, known);
                }
            }
            BindingPattern::ObjectPattern(object) => {
                for property in &object.properties {
                    let name = property.key.static_name();
                    let name = name.as_ref().and_then(|name| name.as_str());
                    if let Some(known) = name.and_then(|name| member_of(&known, name)) {
                        self.bind(&property.value, known);
                    }
                }
            }
            BindingPattern::AssignmentPattern(default) => self.bind(&default.left, known),
            BindingPattern::ArrayPattern(_) => {}
        }
    }

    /// Notes that `function` gets a machine.
    fn takes_machine(&mut self, function: &Expression<'_>) {
        let function = plain(function);
        let parameters: &FormalParameters<'_> =
            if let Expression::ArrowFunctionExpression(arrow) = function {
                &arrow.params
            } else if let Expression::FunctionExpression(function) = function {
                &function.params
            } else {
                return;
            };
        if let Some(first) = parameters.items.first() {
            self.bind(&first.pattern, a_machine());
        }
    }

    fn typed(&self, annotation: Option<&TSTypeAnnotation<'_>>) -> Option<Known> {
        let TSType::TSTypeReference(reference) = &annotation?.type_annotation else { return None };
        match &reference.type_name {
            TSTypeName::IdentifierReference(name) => self.named(name),
            TSTypeName::QualifiedName(name) => {
                let TSTypeName::IdentifierReference(helper) = &name.left else { return None };
                member_of(&self.named(helper)?, &name.right.name)
            }
            TSTypeName::ThisExpression(_) => None,
        }
    }

    /// Reports a value that decides something by being true or not. The left side of `&&` is reported
    /// where that is visited.
    fn truth(&mut self, tested: &Expression<'_>) {
        let tested = plain(tested);
        if let Expression::LogicalExpression(logical) = tested {
            if logical.operator != LogicalOperator::And {
                self.truth(&logical.left);
            }
            return self.truth(&logical.right);
        }
        if let Expression::ConditionalExpression(either) = tested {
            self.truth(&either.consequent);
            return self.truth(&either.alternate);
        }
        let Some(Value { text, kind, or }) = self.value(tested) else { return };
        let (what, condition) = match kind {
            Kind::Value => (
                format!("{text} is a value of the machine, which only apply knows"),
                format!("{text}.is(value)"),
            ),
            Kind::Condition => (format!("{text} is decided on the machine, when it applies"), text),
        };
        let mistake = mistake(
            format!(
                "{what}, so here it always counts as true; write m.when({condition}, () => {{ ... }})"
            ),
            tested.span(),
        );
        match or {
            Or::Nothing | Or::Truthy => self.found.push(mistake),
            Or::Falsy => {
                if let Expression::Identifier(name) = tested
                    && let (Some(symbol), Some(reference)) =
                        (self.symbol(name), name.reference_id.get())
                {
                    self.tested.insert(reference);
                    self.only_tested.push((symbol, mistake));
                }
            }
        }
    }
}

fn a_machine() -> Known {
    Known::Machine { name: "m".into(), cast: false }
}

fn member_of(object: &Known, name: &str) -> Option<Known> {
    match object {
        Known::Helper => exported(name),
        Known::Env => Some(Known::Value(Value::of_machine(format!("env.{name}")))),
        Known::Machine { name: machine, cast } => {
            let value = Value::of_machine(format!("{machine}.{name}"));
            let or = if *cast && name == "wsl" { Or::Falsy } else { Or::Nothing };
            FACTS.contains(&name).then_some(Known::Value(Value { or, ..value }))
        }
        Known::Profile | Known::MachineType | Known::ModuleType | Known::Value(_) => None,
    }
}

/// The expression without its types, its parentheses, and what `Placer` put around it.
fn plain<'e, 'a>(value: &'e Expression<'a>) -> &'e Expression<'a> {
    let mut value = value.get_inner_expression();
    while let Some(inner) = unheld(value) {
        value = inner.get_inner_expression();
    }
    value
}

fn is_cast(value: &Expression<'_>) -> bool {
    if let Expression::ParenthesizedExpression(inner) = value {
        return is_cast(&inner.expression);
    }
    matches!(value, Expression::TSAsExpression(_) | Expression::TSTypeAssertion(_))
        || unheld(value).is_some_and(is_cast)
}

/// `undefined`, `null` or `void 0`, which ask whether a value is there.
fn is_absent(value: &Expression<'_>) -> bool {
    let value = plain(value);
    value.is_null() || value.is_undefined() || value.is_void()
}

/// Something written out that counts as false.
fn is_falsy(value: &Expression<'_>) -> bool {
    let value = plain(value);
    is_absent(value)
        || matches!(value, Expression::BooleanLiteral(literal) if !literal.value)
        || matches!(value, Expression::StringLiteral(literal) if literal.value.is_empty())
        || matches!(value, Expression::NumericLiteral(literal) if literal.value == 0.0)
}

impl<'a> Visit<'a> for Conditions<'_> {
    fn visit_formal_parameter(&mut self, parameter: &FormalParameter<'a>) {
        if let Some(Known::MachineType) = self.typed(parameter.type_annotation.as_deref()) {
            self.bind(&parameter.pattern, a_machine());
        }
        walk::walk_formal_parameter(self, parameter);
    }

    fn visit_variable_declaration(&mut self, declaration: &VariableDeclaration<'a>) {
        for declarator in &declaration.declarations {
            let Some(value) = &declarator.init else { continue };
            if let Some(Known::ModuleType) = self.typed(declarator.type_annotation.as_deref()) {
                self.takes_machine(value);
            }
            if declaration.kind.is_const()
                && let Some(known) = self.known(value)
            {
                self.bind(&declarator.id, known);
            }
        }
        walk::walk_variable_declaration(self, declaration);
    }

    fn visit_call_expression(&mut self, call: &CallExpression<'a>) {
        if let Some(Known::Profile) = self.known(&call.callee) {
            for module in call.arguments.iter().skip(1).filter_map(Argument::as_expression) {
                self.takes_machine(module);
            }
        }
        if let Some(method) = plain(&call.callee).as_member_expression()
            && method.static_property_name().is_some_and(|name| name.as_str() == Some("match"))
            && let Some(Known::Machine { .. }) = self.known(method.object())
            && let Some(Expression::ObjectExpression(cases)) =
                call.arguments.get(1).and_then(Argument::as_expression).map(plain)
        {
            for case in &cases.properties {
                if let ObjectPropertyKind::ObjectProperty(case) = case {
                    self.takes_machine(&case.value);
                }
            }
        }
        walk::walk_call_expression(self, call);
    }

    fn visit_if_statement(&mut self, statement: &IfStatement<'a>) {
        self.truth(&statement.test);
        walk::walk_if_statement(self, statement);
    }

    fn visit_while_statement(&mut self, statement: &WhileStatement<'a>) {
        self.truth(&statement.test);
        walk::walk_while_statement(self, statement);
    }

    fn visit_do_while_statement(&mut self, statement: &DoWhileStatement<'a>) {
        self.truth(&statement.test);
        walk::walk_do_while_statement(self, statement);
    }

    fn visit_for_statement(&mut self, statement: &ForStatement<'a>) {
        if let Some(test) = &statement.test {
            self.truth(test);
        }
        walk::walk_for_statement(self, statement);
    }

    fn visit_conditional_expression(&mut self, conditional: &ConditionalExpression<'a>) {
        self.truth(&conditional.test);
        walk::walk_conditional_expression(self, conditional);
    }

    fn visit_unary_expression(&mut self, unary: &UnaryExpression<'a>) {
        if unary.operator == UnaryOperator::LogicalNot {
            self.truth(&unary.argument);
        }
        walk::walk_unary_expression(self, unary);
    }

    fn visit_logical_expression(&mut self, logical: &LogicalExpression<'a>) {
        match (logical.operator, self.value(&logical.left)) {
            (LogicalOperator::Or, Some(Value { text, kind: Kind::Value, or }))
                if or != Or::Falsy && text.starts_with("env.") =>
            {
                self.found.push(mistake(
                    format!(
                        "{text} is a value of the machine, which only apply knows, so || never gets to its other side; write {text}.or(fallback)"
                    ),
                    logical.left.span(),
                ));
            }
            (LogicalOperator::Or, Some(value)) if value.or != Or::Falsy => {
                self.truth(&logical.left);
            }
            (LogicalOperator::And, _) => self.truth(&logical.left),
            (LogicalOperator::Or | LogicalOperator::Coalesce, _) => {}
        }
        walk::walk_logical_expression(self, logical);
    }

    fn visit_binary_expression(&mut self, binary: &BinaryExpression<'a>) {
        if binary.operator.is_equality() {
            for (side, other) in [(&binary.left, &binary.right), (&binary.right, &binary.left)] {
                if let Some(Value { text: name, kind: Kind::Value, or }) = self.value(side) {
                    let (operator, literal) = (binary.operator.as_str(), self.literal(Some(other)));
                    let may_be_right = match or {
                        Or::Nothing => is_absent(other),
                        Or::Falsy => literal == "value" || is_falsy(other),
                        Or::Truthy => true,
                    };
                    if may_be_right {
                        break;
                    }
                    self.found.push(mistake(
                        format!(
                            "{name} is a value of the machine, which only apply knows, so {operator} cannot compare it; write m.when({name}.is({literal}), () => {{ ... }})"
                        ),
                        binary.span,
                    ));
                    break;
                }
            }
        }
        walk::walk_binary_expression(self, binary);
    }

    fn visit_switch_statement(&mut self, switch: &SwitchStatement<'a>) {
        if let Some(Value { text: name, kind: Kind::Value, or: Or::Nothing }) =
            self.value(&switch.discriminant)
        {
            self.found.push(mistake(
                format!(
                    "{name} is a value of the machine, which only apply knows, so no case is ever equal to it; write m.match({name}, {{ ... }})"
                ),
                switch.discriminant.span(),
            ));
        }
        walk::walk_switch_statement(self, switch);
    }
}

/// One of the declarations that make up a namespace.
struct Part {
    namespace: String,
    scope: Option<ScopeId>,
    exports: Vec<String>,
}

/// oxc gives a namespace's variables a copy in its object, so it cannot follow one that changes, and it
/// does not know what another part of the namespace exports.
fn namespaces(program: &Program<'_>, scoping: &Scoping) -> Vec<OxcDiagnostic> {
    let mut parts = Parts { parts: Vec::new(), found: Vec::new() };
    parts.of(&program.body, "");
    let Parts { parts, found } = parts;
    if parts.is_empty() {
        return found;
    }
    let mut readers = NamespaceReaders { scoping, parts: &parts, inside: Vec::new(), found };
    readers.visit_program(program);
    readers.found
}

struct Parts {
    parts: Vec<Part>,
    found: Vec<OxcDiagnostic>,
}

impl Parts {
    /// Adds the namespaces of a list of statements, which stand in the namespace `parent`.
    fn of(&mut self, statements: &[Statement<'_>], parent: &str) {
        for statement in statements {
            if let Statement::TSNamespaceDeclaration(namespace) = statement {
                // Outside the top level, one that is not exported merges with none of another part.
                let own = format!("{parent}{}", namespace.span.start);
                self.add(namespace, if parent.is_empty() { "" } else { &own });
            } else if let Statement::ExportDeclaration(export) = statement
                && let Declaration::TSNamespaceDeclaration(namespace) = &export.declaration
            {
                self.add(namespace, parent);
            }
        }
    }

    fn add(&mut self, namespace: &TSNamespaceDeclaration<'_>, parent: &str) {
        if namespace.declare {
            return;
        }
        let name = format!("{parent}.{}", namespace.id.name);
        let mut exports = Vec::new();
        match &namespace.body {
            TSNamespaceDeclarationBody::TSNamespaceDeclaration(inner) => {
                exports.push(inner.id.name.to_string());
                self.add(inner, &name);
            }
            TSNamespaceDeclarationBody::TSModuleBlock(block) => {
                for statement in &block.body {
                    let Statement::ExportDeclaration(export) = statement else { continue };
                    if let Declaration::VariableDeclaration(variables) = &export.declaration {
                        if !variables.kind.is_const() && !variables.declare {
                            self.found.push(mistake(
                                format!(
                                    "the namespace {} exports a variable that can change; write export const, or export a function that returns it",
                                    namespace.id.name
                                ),
                                variables.span,
                            ));
                        }
                        for variable in &variables.declarations {
                            let names = variable.id.get_binding_identifiers();
                            exports.extend(names.iter().map(|name| name.name.to_string()));
                        }
                    } else if !export.declaration.is_type()
                        && let Some(name) = export.declaration.id()
                    {
                        exports.push(name.name.to_string());
                    }
                }
                self.of(&block.body, &name);
            }
        }
        self.parts.push(Part { namespace: name, scope: namespace.scope_id.get(), exports });
    }
}

struct NamespaceReaders<'s> {
    scoping: &'s Scoping,
    parts: &'s [Part],
    /// The parts around the place that is visited, outermost first.
    inside: Vec<&'s Part>,
    found: Vec<OxcDiagnostic>,
}

impl<'a> Visit<'a> for NamespaceReaders<'_> {
    fn visit_ts_namespace_declaration(&mut self, namespace: &TSNamespaceDeclaration<'a>) {
        let scope = namespace.scope_id.get();
        let part = self.parts.iter().find(|part| part.scope == scope);
        self.inside.extend(part);
        walk::walk_ts_namespace_declaration(self, namespace);
        if part.is_some() {
            self.inside.pop();
        }
    }

    fn visit_identifier_reference(&mut self, name: &IdentifierReference<'a>) {
        let Some(reference) = name.reference_id.get().map(|id| self.scoping.get_reference(id))
        else {
            return;
        };
        if !reference.is_value() {
            return;
        }
        let declared = reference.symbol_id().map(|symbol| self.scoping.symbol_scope_id(symbol));
        for part in self.inside.iter().rev() {
            let own = declared.zip(part.scope).is_some_and(|(declared, own)| {
                self.scoping.scope_ancestors(declared).any(|scope| scope == own)
            });
            if own {
                return;
            }
            let another = self.parts.iter().any(|other| {
                other.scope != part.scope
                    && other.namespace == part.namespace
                    && other.exports.iter().any(|export| **export == *name.name)
            });
            if another {
                let namespace = part.namespace.rsplit('.').next().unwrap_or_default();
                self.found.push(mistake(
                    format!(
                        "another part of the namespace {namespace} exports {0}; write {namespace}.{0}",
                        name.name
                    ),
                    name.span,
                ));
                return;
            }
        }
    }
}
