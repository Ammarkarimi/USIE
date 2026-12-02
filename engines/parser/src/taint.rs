//! Data-flow (taint) analysis for Python (ADR 0016).
//!
//! Each function is interpreted abstractly, statement by statement: values
//! carry what is known about them (a constant, the shape of a list, a dict
//! or a `configparser` object, an imported module path) and where they come
//! from (user input, a parameter or code the analysis cannot see). Branches
//! whose condition is a known constant are skipped, the states of the other
//! branches are merged, and loops are iterated a bounded number of times.
//!
//! At a sink the analysis decides one of three things:
//! - the value carries user input that was not sanitised for this sink: a
//!   finding of the data-flow rule, naming the source;
//! - the value is built only from constants and sanitised values: the
//!   syntactic rule for this sink (if any) is not reported;
//! - otherwise the syntactic rule decides, as without data-flow.
//!
//! Sources, sinks and sanitisers are library APIs (Flask, the standard
//! library, PyYAML, lxml, ldap3). Flows across files are not followed: a call
//! into another module passes taint from its arguments to its result.

use crate::common::{collapse_ws, named_children, span};
use std::collections::HashMap;
use tree_sitter::Node;
use usie_ir::{Finding, Span};

// ---- sink kinds ----------------------------------------------------------

pub(crate) type Mask = u16;
const SQL: Mask = 1 << 0;
const CMD: Mask = 1 << 1;
const CODE: Mask = 1 << 2;
const DESER: Mask = 1 << 3;
const PATH: Mask = 1 << 4;
const REDIRECT: Mask = 1 << 5;
const XSS: Mask = 1 << 6;
const LDAP: Mask = 1 << 7;
const XPATH: Mask = 1 << 8;
const TRUST: Mask = 1 << 9;
const XXE: Mask = 1 << 10;
/// Kinds a content check (an allow-list, a search for special characters)
/// protects against.
const INJECTION: Mask = SQL | CMD | CODE | PATH | REDIRECT | XSS | LDAP | XPATH | TRUST;
const ALL: Mask = INJECTION | DESER | XXE;

const MAX_LOOP: usize = 3;
const MAX_STEPS: usize = 200_000;
const MAX_DEPTH: u32 = 150;
const MAX_SEQ: usize = 64;
const MAX_STR: usize = 4096;
const MAX_DEPS: usize = 16;

/// A data-flow rule: its id, the sink kind it checks, and the syntactic rule
/// it decides about.
struct FlowRule {
    id: &'static str,
    kind: Mask,
    replaces: Option<&'static str>,
}

const FLOW_RULES: &[FlowRule] = &[
    FlowRule {
        id: "sql-injection",
        kind: SQL,
        replaces: Some("sql-injection"),
    },
    FlowRule {
        id: "command-injection",
        kind: CMD,
        replaces: Some("command-execution"),
    },
    FlowRule {
        id: "code-injection",
        kind: CODE,
        replaces: Some("dynamic-code-execution"),
    },
    FlowRule {
        id: "untrusted-deserialization",
        kind: DESER,
        replaces: Some("unsafe-deserialization"),
    },
    FlowRule {
        id: "path-traversal",
        kind: PATH,
        replaces: None,
    },
    FlowRule {
        id: "open-redirect",
        kind: REDIRECT,
        replaces: None,
    },
    FlowRule {
        id: "reflected-xss",
        kind: XSS,
        replaces: None,
    },
    FlowRule {
        id: "ldap-injection",
        kind: LDAP,
        replaces: None,
    },
    FlowRule {
        id: "xpath-injection",
        kind: XPATH,
        replaces: None,
    },
    FlowRule {
        id: "trust-boundary-violation",
        kind: TRUST,
        replaces: None,
    },
    FlowRule {
        id: "xml-external-entities",
        kind: XXE,
        replaces: None,
    },
];

fn flow_rule(kind: Mask) -> &'static FlowRule {
    FLOW_RULES
        .iter()
        .find(|r| r.kind == kind)
        .expect("kind has a rule")
}

// ---- abstract values -----------------------------------------------------

/// Where a value comes from.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
struct Taint {
    /// Sink kinds for which the value may carry user input that was not
    /// sanitised.
    src: Mask,
    /// The value depends on something the analysis cannot see: a parameter,
    /// an unknown call, a global.
    unk: bool,
    /// First line of the user input it carries, and what that input is.
    line: u32,
    origin: &'static str,
}

impl Taint {
    fn source(origin: &'static str, line: u32) -> Taint {
        Taint {
            src: ALL,
            unk: false,
            line,
            origin,
        }
    }
    fn unknown() -> Taint {
        Taint {
            unk: true,
            ..Taint::default()
        }
    }
    fn or(self, o: Taint) -> Taint {
        let (line, origin) = match (self.src != 0, o.src != 0) {
            (true, true) if o.line < self.line => (o.line, o.origin),
            (true, _) => (self.line, self.origin),
            (false, true) => (o.line, o.origin),
            _ => (0, ""),
        };
        Taint {
            src: self.src | o.src,
            unk: self.unk || o.unk,
            line,
            origin,
        }
    }
    fn sanitize(mut self, kinds: Mask) -> Taint {
        self.src &= !kinds;
        if self.src == 0 {
            self.line = 0;
            self.origin = "";
        }
        self
    }
}

#[derive(Clone, Debug, PartialEq)]
enum Lit {
    Str(String),
    Int(i64),
    Bool(bool),
    None,
}

impl Lit {
    fn truthy(&self) -> bool {
        match self {
            Lit::Str(s) => !s.is_empty(),
            Lit::Int(i) => *i != 0,
            Lit::Bool(b) => *b,
            Lit::None => false,
        }
    }
    fn as_str(&self) -> Option<&str> {
        match self {
            Lit::Str(s) => Some(s),
            _ => None,
        }
    }
}

#[derive(Clone, Debug, PartialEq)]
enum Shape {
    Opaque,
    /// A list or tuple whose elements are known.
    Seq(Vec<Val>),
    /// A dict whose keys are all known constants.
    Map(Vec<(Lit, Val)>),
    /// A configparser object: (section, option) -> value.
    Config(Vec<(Lit, Lit, Val)>),
    /// An imported module, or a name inside one (`flask.request.args`).
    Module(String),
    /// An XML parser; true when external entities are enabled.
    Parser(bool),
    /// A pathlib path.
    FsPath,
    /// An HTTP response and the value of its body.
    Response(Box<Val>),
}

#[derive(Clone, Debug, PartialEq)]
struct Val {
    /// Summary of everything the value contains, elements included.
    t: Taint,
    lit: Option<Lit>,
    shape: Shape,
}

impl Val {
    fn clean() -> Val {
        Val {
            t: Taint::default(),
            lit: None,
            shape: Shape::Opaque,
        }
    }
    fn unknown() -> Val {
        Val {
            t: Taint::unknown(),
            lit: None,
            shape: Shape::Opaque,
        }
    }
    fn lit(l: Lit) -> Val {
        Val {
            t: Taint::default(),
            lit: Some(l),
            shape: Shape::Opaque,
        }
    }
    fn taint(t: Taint) -> Val {
        Val {
            t,
            lit: None,
            shape: Shape::Opaque,
        }
    }
    fn module(path: String, t: Taint) -> Val {
        Val {
            t,
            lit: None,
            shape: Shape::Module(path),
        }
    }
    fn seq(items: Vec<Val>) -> Val {
        let t = items.iter().fold(Taint::default(), |a, v| a.or(v.t));
        Val {
            t,
            lit: None,
            shape: Shape::Seq(items),
        }
    }
    fn map(entries: Vec<(Lit, Val)>) -> Val {
        let t = entries.iter().fold(Taint::default(), |a, (_, v)| a.or(v.t));
        Val {
            t,
            lit: None,
            shape: Shape::Map(entries),
        }
    }
    fn config(entries: Vec<(Lit, Lit, Val)>) -> Val {
        let t = entries
            .iter()
            .fold(Taint::default(), |a, (_, _, v)| a.or(v.t));
        Val {
            t,
            lit: None,
            shape: Shape::Config(entries),
        }
    }
    fn path(&self) -> Option<&str> {
        match &self.shape {
            Shape::Module(p) => Some(p),
            _ => None,
        }
    }
    fn lit_str(&self) -> Option<&str> {
        self.lit.as_ref().and_then(Lit::as_str)
    }
    fn sanitized(mut self, kinds: Mask) -> Val {
        self.t = self.t.sanitize(kinds);
        self.shape = match self.shape {
            Shape::Seq(items) => {
                Shape::Seq(items.into_iter().map(|v| v.sanitized(kinds)).collect())
            }
            Shape::Map(es) => Shape::Map(
                es.into_iter()
                    .map(|(k, v)| (k, v.sanitized(kinds)))
                    .collect(),
            ),
            Shape::Config(es) => Shape::Config(
                es.into_iter()
                    .map(|(s, k, v)| (s, k, v.sanitized(kinds)))
                    .collect(),
            ),
            Shape::Response(b) => Shape::Response(Box::new(b.sanitized(kinds))),
            s => s,
        };
        self
    }
    /// The value with its structure forgotten (taint kept).
    fn opaque(&self) -> Val {
        Val::taint(self.t)
    }
}

fn join(a: &Val, b: &Val) -> Val {
    if a == b {
        return a.clone();
    }
    let t = a.t.or(b.t);
    let lit = if a.lit == b.lit { a.lit.clone() } else { None };
    let shape = match (&a.shape, &b.shape) {
        (Shape::Seq(x), Shape::Seq(y)) if x.len() == y.len() => {
            Shape::Seq(x.iter().zip(y).map(|(p, q)| join(p, q)).collect())
        }
        (Shape::Map(x), Shape::Map(y)) => {
            let mut out: Vec<(Lit, Val)> = Vec::new();
            for (k, v) in x {
                match y.iter().find(|(k2, _)| k2 == k) {
                    Some((_, w)) => out.push((k.clone(), join(v, w))),
                    None => out.push((k.clone(), v.clone())),
                }
            }
            for (k, w) in y {
                if !x.iter().any(|(k2, _)| k2 == k) {
                    out.push((k.clone(), w.clone()));
                }
            }
            Shape::Map(out)
        }
        (Shape::Config(x), Shape::Config(y)) => {
            let mut out = x.clone();
            for (s, k, w) in y {
                match out.iter_mut().find(|(s2, k2, _)| s2 == s && k2 == k) {
                    Some(e) => e.2 = join(&e.2, w),
                    None => out.push((s.clone(), k.clone(), w.clone())),
                }
            }
            Shape::Config(out)
        }
        (Shape::Module(p), Shape::Module(q)) if p == q => Shape::Module(p.clone()),
        (Shape::Parser(p), Shape::Parser(q)) => Shape::Parser(*p || *q),
        (Shape::FsPath, Shape::FsPath) => Shape::FsPath,
        (Shape::Response(x), Shape::Response(y)) => Shape::Response(Box::new(join(x, y))),
        _ => Shape::Opaque,
    };
    Val { t, lit, shape }
}

/// Variables of a function, and for each the variables its value was
/// computed from (so that a check on `url = urlparse(bar)` also covers `bar`).
#[derive(Clone, Debug, Default, PartialEq)]
struct Env {
    vars: HashMap<String, Val>,
    deps: HashMap<String, Vec<String>>,
}

fn join_env(a: Option<Env>, b: Option<Env>) -> Option<Env> {
    match (a, b) {
        (None, x) | (x, None) => x,
        (Some(mut a), Some(b)) => {
            if a == b {
                return Some(a);
            }
            for (k, v) in b.vars {
                let merged = match a.vars.get(&k) {
                    Some(u) => join(u, &v),
                    None => v,
                };
                a.vars.insert(k, merged);
            }
            for (k, d) in b.deps {
                let e = a.deps.entry(k).or_default();
                for x in d {
                    if !e.contains(&x) && e.len() < MAX_DEPS {
                        e.push(x);
                    }
                }
            }
            Some(a)
        }
    }
}

// ---- results ---------------------------------------------------------------

/// What the analysis found in one file.
pub(crate) struct Outcome {
    /// Findings of the data-flow rules.
    pub findings: Vec<Finding>,
    /// Syntactic findings to drop: (rule, start byte, end byte) of a sink
    /// call whose argument is proven constant or sanitised, or that a
    /// data-flow finding replaces.
    pub suppress: Vec<(&'static str, usize, usize)>,
}

struct Hit {
    kind: Mask,
    start: usize,
    end: usize,
    span: Span,
    sink: String,
    context: String,
    function: Option<String>,
    taint: Taint,
}

struct Loop {
    breaks: Option<Env>,
    continues: Option<Env>,
}

struct Analyzer<'s> {
    src: &'s [u8],
    hits: Vec<Hit>,
    /// Start bytes of the calls the analysis evaluated.
    evaluated: std::collections::HashSet<usize>,
    /// Bodies analysed: calls in them that were never evaluated are
    /// unreachable (a constant condition, code after return).
    bodies: Vec<Node<'s>>,
    steps: usize,
    depth: u32,
    function: Vec<String>,
    route: bool,
    loops: Vec<Loop>,
}

/// Analyses a Python module. `fingerprint` turns (rule, matched code) into
/// a finding's context hash, as the syntactic rules do.
pub(crate) fn analyze<'s>(
    root: Node<'s>,
    src: &'s [u8],
    fingerprint: &dyn Fn(&str, &str) -> String,
) -> Outcome {
    let mut a = Analyzer {
        src,
        hits: Vec::new(),
        evaluated: Default::default(),
        bodies: vec![root],
        steps: 0,
        depth: 0,
        function: Vec::new(),
        route: false,
        loops: Vec::new(),
    };
    // Module-level code first: its imports and constants are visible in
    // every function.
    let module = a.block(root, Some(Env::default())).unwrap_or_default();
    let mut defs = Vec::new();
    collect_functions(root, &mut defs, 0);
    for (def, decorators) in defs {
        if a.steps > MAX_STEPS {
            break;
        }
        a.function_def(def, &decorators, &module);
    }
    a.outcome(fingerprint)
}

fn collect_functions<'t>(node: Node<'t>, out: &mut Vec<(Node<'t>, Vec<Node<'t>>)>, depth: u32) {
    if depth > MAX_DEPTH {
        return;
    }
    for child in named_children(node) {
        match child.kind() {
            "function_definition" => {
                out.push((child, Vec::new()));
                collect_functions(child, out, depth + 1);
            }
            "decorated_definition" => {
                let decorators: Vec<Node> = named_children(child)
                    .into_iter()
                    .filter(|c| c.kind() == "decorator")
                    .collect();
                if let Some(def) = child.child_by_field_name("definition") {
                    if def.kind() == "function_definition" {
                        out.push((def, decorators));
                    }
                    collect_functions(def, out, depth + 1);
                }
            }
            _ => collect_functions(child, out, depth + 1),
        }
    }
}

impl<'s> Analyzer<'s> {
    fn text(&self, n: Node) -> &'s str {
        n.utf8_text(self.src).unwrap_or("")
    }

    fn line(&self, n: Node) -> u32 {
        n.start_position().row as u32 + 1
    }

    fn outcome(self, fingerprint: &dyn Fn(&str, &str) -> String) -> Outcome {
        let mut out = Outcome {
            findings: Vec::new(),
            suppress: Vec::new(),
        };
        // Calls the analysis never reached cannot run: the syntactic rules
        // the data-flow rules replace are not reported on them. Only when
        // the analysis finished within its limits.
        if self.steps <= MAX_STEPS {
            let mut dead = Vec::new();
            for body in &self.bodies {
                unevaluated_calls(*body, &self.evaluated, &mut dead, 0);
            }
            for (start, end) in dead {
                for r in FLOW_RULES.iter().filter_map(|r| r.replaces) {
                    out.suppress.push((r, start, end));
                }
            }
        }
        // One decision per sink and kind: the union over every visit.
        let mut merged: Vec<Hit> = Vec::new();
        for h in self.hits {
            match merged
                .iter_mut()
                .find(|m| m.kind == h.kind && m.start == h.start && m.end == h.end)
            {
                Some(m) => m.taint = m.taint.or(h.taint),
                None => merged.push(h),
            }
        }
        for h in merged {
            let rule = flow_rule(h.kind);
            let tainted = h.taint.src & h.kind != 0;
            if tainted {
                out.findings.push(Finding {
                    rule: rule.id.to_string(),
                    span: h.span,
                    message: message(rule.id, &h.sink, h.taint),
                    function: h.function.clone(),
                    context: fingerprint(rule.id, &h.context),
                });
            }
            if let Some(r) = rule.replaces {
                if tainted || !h.taint.unk {
                    out.suppress.push((r, h.start, h.end));
                }
            }
        }
        out
    }

    fn hit(&mut self, kind: Mask, node: Node, sink: &str, t: Taint) {
        let text = self.text(node);
        let context = collapse_ws(&crate::checks::truncate_bytes(text, 400));
        self.hits.push(Hit {
            kind,
            start: node.start_byte(),
            end: node.end_byte(),
            span: span(node),
            sink: sink.to_string(),
            context,
            function: self.function.last().cloned(),
            taint: t,
        });
    }

    // ---- functions ---------------------------------------------------------

    fn function_def(&mut self, def: Node<'s>, decorators: &[Node], module: &Env) {
        let name = def
            .child_by_field_name("name")
            .map(|n| self.text(n).to_string())
            .unwrap_or_default();
        let mut route = false;
        let mut route_vars: Vec<String> = Vec::new();
        for d in decorators {
            let call = named_children(*d).into_iter().find(|c| c.kind() == "call");
            let Some(call) = call else { continue };
            let f = call
                .child_by_field_name("function")
                .map(|f| self.text(f))
                .unwrap_or("");
            let last = f.rsplit('.').next().unwrap_or("");
            if f.contains('.')
                && matches!(last, "route" | "get" | "post" | "put" | "patch" | "delete")
            {
                route = true;
                if let Some(args) = call.child_by_field_name("arguments") {
                    for a in named_children(args) {
                        if a.kind() == "string" {
                            route_vars.extend(route_variables(self.text(a)));
                        }
                    }
                }
            }
        }
        let mut env = module.clone();
        if let Some(params) = def.child_by_field_name("parameters") {
            for p in named_children(params) {
                let ident = match p.kind() {
                    "identifier" => Some(p),
                    "typed_parameter" | "list_splat_pattern" | "dictionary_splat_pattern" => {
                        named_children(p)
                            .into_iter()
                            .find(|c| c.kind() == "identifier")
                    }
                    "default_parameter" | "typed_default_parameter" => {
                        p.child_by_field_name("name")
                    }
                    _ => None,
                };
                if let Some(id) = ident {
                    let n = self.text(id).to_string();
                    let v = if route && route_vars.contains(&n) {
                        Val::taint(Taint::source("a route parameter", self.line(id)))
                    } else {
                        Val::unknown()
                    };
                    env.vars.insert(n, v);
                }
            }
        }
        self.function.push(name);
        let saved = self.route;
        self.route = route;
        if let Some(body) = def.child_by_field_name("body") {
            self.bodies.push(body);
            self.block(body, Some(env));
        }
        self.route = saved;
        self.function.pop();
    }

    // ---- statements --------------------------------------------------------

    fn block(&mut self, node: Node, env: Option<Env>) -> Option<Env> {
        let mut env = env;
        for stmt in named_children(node) {
            let e = env?;
            env = self.stmt(stmt, e);
        }
        env
    }

    fn stmt(&mut self, node: Node, mut env: Env) -> Option<Env> {
        self.steps += 1;
        if self.steps > MAX_STEPS || self.depth > MAX_DEPTH {
            return Some(env);
        }
        self.depth += 1;
        let out = self.stmt_inner(node, &mut env);
        self.depth -= 1;
        out.map(|_| env)
    }

    /// Runs a statement on `env`; None when control does not continue.
    fn stmt_inner(&mut self, node: Node, env: &mut Env) -> Option<()> {
        match node.kind() {
            "expression_statement" => {
                for c in named_children(node) {
                    self.expr_stmt(c, env);
                }
                Some(())
            }
            "return_statement" => {
                let v = named_children(node).first().map(|e| self.eval(*e, env));
                if self.route {
                    if let Some(v) = v {
                        let body = match v.shape {
                            Shape::Response(b) => *b,
                            _ => v,
                        };
                        if body.lit.is_none() {
                            self.hit(XSS, node, "the response", body.t);
                        }
                    }
                }
                None
            }
            "raise_statement" => {
                for c in named_children(node) {
                    self.eval(c, env);
                }
                None
            }
            "break_statement" => {
                if let Some(l) = self.loops.last_mut() {
                    l.breaks = join_env(l.breaks.take(), Some(env.clone()));
                }
                None
            }
            "continue_statement" => {
                if let Some(l) = self.loops.last_mut() {
                    l.continues = join_env(l.continues.take(), Some(env.clone()));
                }
                None
            }
            "if_statement" => self.if_stmt(node, env),
            "for_statement" => self.for_stmt(node, env),
            "while_statement" => self.while_stmt(node, env),
            "try_statement" => self.try_stmt(node, env),
            "with_statement" => self.with_stmt(node, env),
            "match_statement" => self.match_stmt(node, env),
            "import_statement" | "import_from_statement" => {
                self.import(node, env);
                Some(())
            }
            "function_definition" | "class_definition" | "decorated_definition" => {
                let def = if node.kind() == "decorated_definition" {
                    node.child_by_field_name("definition")
                } else {
                    Some(node)
                };
                if let Some(name) = def.and_then(|d| d.child_by_field_name("name")) {
                    env.vars.insert(self.text(name).to_string(), Val::unknown());
                }
                Some(())
            }
            "assert_statement" | "delete_statement" | "print_statement" | "exec_statement"
            | "global_statement" | "nonlocal_statement" => {
                for c in named_children(node) {
                    self.eval(c, env);
                }
                Some(())
            }
            "block" => {
                let out = self.block(node, Some(env.clone()))?;
                *env = out;
                Some(())
            }
            _ => Some(()),
        }
    }

    fn expr_stmt(&mut self, node: Node, env: &mut Env) {
        match node.kind() {
            "assignment" => self.assignment(node, env),
            "augmented_assignment" => {
                let (Some(left), Some(right)) = (
                    node.child_by_field_name("left"),
                    node.child_by_field_name("right"),
                ) else {
                    return;
                };
                let op = node
                    .child_by_field_name("operator")
                    .map(|o| self.text(o))
                    .unwrap_or("");
                let cur = self.eval(left, env);
                let r = self.eval(right, env);
                let v = binary(op.trim_end_matches('='), &cur, &r);
                self.assign(left, v, right, env);
            }
            _ => {
                self.eval(node, env);
            }
        }
    }

    fn assignment(&mut self, node: Node, env: &mut Env) {
        let Some(left) = node.child_by_field_name("left") else {
            return;
        };
        let Some(right) = node.child_by_field_name("right") else {
            return;
        };
        if right.kind() == "assignment" {
            // a = b = value
            self.assignment(right, env);
            let v = right
                .child_by_field_name("left")
                .map(|l| self.eval(l, env))
                .unwrap_or_else(Val::unknown);
            self.assign(left, v, right, env);
            return;
        }
        let v = self.eval(right, env);
        self.assign(left, v, right, env);
    }

    fn assign(&mut self, target: Node, v: Val, rhs: Node, env: &mut Env) {
        match target.kind() {
            "identifier" => {
                let name = self.text(target).to_string();
                let mut deps = self.identifiers(rhs);
                let transitive: Vec<String> = deps
                    .iter()
                    .flat_map(|d| env.deps.get(d).cloned().unwrap_or_default())
                    .collect();
                deps.extend(transitive);
                deps.retain(|d| d != &name);
                deps.sort();
                deps.dedup();
                deps.truncate(MAX_DEPS);
                env.deps.insert(name.clone(), deps);
                env.vars.insert(name, v);
            }
            "pattern_list" | "tuple_pattern" | "list_pattern" => {
                let targets = named_children(target);
                for (i, t) in targets.iter().enumerate() {
                    let item = match &v.shape {
                        Shape::Seq(items) if items.len() == targets.len() => items[i].clone(),
                        _ => v.opaque(),
                    };
                    self.assign(*t, item, rhs, env);
                }
            }
            "subscript" => {
                let (Some(obj), Some(index)) = (
                    target.child_by_field_name("value"),
                    target.child_by_field_name("subscript"),
                ) else {
                    return;
                };
                let base = self.eval(obj, env);
                let key = self.eval(index, env);
                if base.path() == Some("flask.session") {
                    self.hit(
                        TRUST,
                        target.parent().unwrap_or(target),
                        "flask.session",
                        v.t.or(key.t),
                    );
                    return;
                }
                if obj.kind() != "identifier" {
                    return;
                }
                let name = self.text(obj).to_string();
                let updated = match (&base.shape, &key.lit) {
                    (Shape::Map(es), Some(k)) => {
                        let mut es = es.clone();
                        match es.iter_mut().find(|(k2, _)| k2 == k) {
                            Some(e) => e.1 = v,
                            None => es.push((k.clone(), v)),
                        }
                        Val::map(es)
                    }
                    (Shape::Seq(items), Some(Lit::Int(i))) => {
                        let mut items = items.clone();
                        match index_of(items.len(), *i) {
                            Some(at) => {
                                items[at] = v;
                                Val::seq(items)
                            }
                            None => Val::taint(base.t.or(v.t)),
                        }
                    }
                    _ => Val::taint(base.t.or(v.t).or(key.t)),
                };
                env.vars.insert(name, updated);
            }
            _ => {
                // Attributes (obj.x = v) are not tracked.
                self.eval(target, env);
            }
        }
    }

    fn if_stmt(&mut self, node: Node, env: &mut Env) -> Option<()> {
        let cond = node.child_by_field_name("condition")?;
        let c = self.eval(cond, env);
        let decided = c.lit.as_ref().map(Lit::truthy);
        let then = node.child_by_field_name("consequence");
        let then_state = match decided {
            Some(false) => None,
            _ => then.and_then(|b| self.block(b, Some(env.clone()))),
        };
        // elif / else
        let mut rest: Option<Env> = match decided {
            Some(true) => None,
            _ => Some(env.clone()),
        };
        let mut else_seen = false;
        let mut cursor = node.walk();
        let alternatives: Vec<Node> = node
            .children_by_field_name("alternative", &mut cursor)
            .collect();
        let mut out = then_state.clone();
        for alt in alternatives {
            let Some(state) = rest.take() else { break };
            let mut state = state;
            match alt.kind() {
                "elif_clause" => {
                    let Some(ec) = alt.child_by_field_name("condition") else {
                        continue;
                    };
                    let v = self.eval(ec, &mut state);
                    let d = v.lit.as_ref().map(Lit::truthy);
                    if d != Some(false) {
                        let body = alt.child_by_field_name("consequence");
                        let s = body.and_then(|b| self.block(b, Some(state.clone())));
                        out = join_env(out, s);
                    }
                    rest = if d == Some(true) { None } else { Some(state) };
                }
                "else_clause" => {
                    else_seen = true;
                    let body = alt.child_by_field_name("body");
                    let s = body.and_then(|b| self.block(b, Some(state)));
                    out = join_env(out, s);
                }
                _ => rest = Some(state),
            }
        }
        if !else_seen {
            if let Some(mut fall) = rest {
                // `if <check on x>: return` validates x for what follows.
                if then_state.is_none() && then.is_some() {
                    for v in self.checked(cond, &fall) {
                        if let Some(val) = fall.vars.get(&v).cloned() {
                            fall.vars.insert(v, val.sanitized(INJECTION));
                        }
                    }
                }
                out = join_env(out, Some(fall));
            }
        }
        *env = out?;
        Some(())
    }

    fn for_stmt(&mut self, node: Node, env: &mut Env) -> Option<()> {
        let left = node.child_by_field_name("left")?;
        let right = node.child_by_field_name("right")?;
        let body = node.child_by_field_name("body")?;
        let iter = self.eval(right, env);
        let element = match &iter.shape {
            Shape::Seq(items) => items.iter().fold(Val::lit(Lit::None), |a, v| {
                if a.lit == Some(Lit::None) {
                    v.clone()
                } else {
                    join(&a, v)
                }
            }),
            _ => Val::taint(iter.t),
        };
        let exit = self.run_loop(
            env.clone(),
            |a, state| {
                a.assign(left, element.clone(), right, state);
                true
            },
            body,
        );
        let mut out = exit.0;
        if let Some(alt) = node.child_by_field_name("alternative") {
            out = alt
                .child_by_field_name("body")
                .and_then(|b| self.block(b, out.clone()))
                .or(out);
        }
        *env = join_env(out, exit.1)?;
        Some(())
    }

    fn while_stmt(&mut self, node: Node, env: &mut Env) -> Option<()> {
        let cond = node.child_by_field_name("condition")?;
        let body = node.child_by_field_name("body")?;
        let c = self.eval(cond, env);
        if c.lit.as_ref().map(Lit::truthy) == Some(false) {
            return Some(());
        }
        let exit = self.run_loop(
            env.clone(),
            |a, state| {
                a.eval(cond, state);
                true
            },
            body,
        );
        // `while True` without break never falls through.
        let forever = c.lit.as_ref().map(Lit::truthy) == Some(true);
        let normal = if forever { None } else { exit.0 };
        *env = join_env(normal, exit.1)?;
        Some(())
    }

    /// Runs a loop body to a bounded fixed point. Returns the state when the
    /// loop ends normally and the state at break statements.
    fn run_loop(
        &mut self,
        entry: Env,
        mut head: impl FnMut(&mut Analyzer<'s>, &mut Env) -> bool,
        body: Node,
    ) -> (Option<Env>, Option<Env>) {
        let mut state = entry;
        let mut breaks = None;
        for _ in 0..MAX_LOOP {
            let mut iter = state.clone();
            head(self, &mut iter);
            self.loops.push(Loop {
                breaks: None,
                continues: None,
            });
            let end = self.block(body, Some(iter));
            let l = self.loops.pop().expect("loop context");
            breaks = join_env(breaks, l.breaks);
            let next = join_env(Some(state.clone()), join_env(end, l.continues)).expect("state");
            if next == state {
                break;
            }
            state = next;
        }
        (Some(state), breaks)
    }

    fn try_stmt(&mut self, node: Node, env: &mut Env) -> Option<()> {
        let body = node.child_by_field_name("body")?;
        let entry = env.clone();
        let after = self.block(body, Some(entry.clone()));
        // A handler can run after any statement of the body.
        let handler_entry = join_env(Some(entry), after.clone());
        let mut out = after;
        let mut finally = None;
        for c in named_children(node) {
            match c.kind() {
                "except_clause" | "except_group_clause" => {
                    let mut state = handler_entry.clone().unwrap_or_default();
                    for part in named_children(c) {
                        if part.kind() == "block" {
                            let s = self.block(part, Some(state.clone()));
                            out = join_env(out, s);
                        } else if part.kind() == "as_pattern" {
                            if let Some(alias) = part.child_by_field_name("alias") {
                                for id in named_children(alias) {
                                    if id.kind() == "identifier" {
                                        state
                                            .vars
                                            .insert(self.text(id).to_string(), Val::unknown());
                                    }
                                }
                            }
                        }
                    }
                }
                "else_clause" => {
                    if let Some(b) = c.child_by_field_name("body") {
                        out = self.block(b, out);
                    }
                }
                "finally_clause" => finally = Some(c),
                _ => {}
            }
        }
        if let Some(f) = finally {
            let entry = join_env(out.clone(), handler_entry);
            for b in named_children(f) {
                if b.kind() == "block" {
                    let s = self.block(b, entry.clone());
                    // finally runs on the way out; control continues only if
                    // the protected code continued.
                    out = if out.is_some() { s } else { None };
                }
            }
        }
        *env = out?;
        Some(())
    }

    fn with_stmt(&mut self, node: Node, env: &mut Env) -> Option<()> {
        for c in named_children(node) {
            if c.kind() == "with_clause" {
                for item in named_children(c) {
                    let Some(value) = item.child_by_field_name("value") else {
                        continue;
                    };
                    if value.kind() == "as_pattern" {
                        let expr = named_children(value).into_iter().next();
                        let v = expr.map(|e| self.eval(e, env)).unwrap_or_else(Val::unknown);
                        if let Some(alias) = value.child_by_field_name("alias") {
                            for t in named_children(alias) {
                                self.assign(t, v.opaque(), value, env);
                            }
                        }
                    } else {
                        self.eval(value, env);
                    }
                }
            }
        }
        let body = node.child_by_field_name("body")?;
        let out = self.block(body, Some(env.clone()))?;
        *env = out;
        Some(())
    }

    fn match_stmt(&mut self, node: Node, env: &mut Env) -> Option<()> {
        let subject = node.child_by_field_name("subject")?;
        let s = self.eval(subject, env);
        let body = node.child_by_field_name("body")?;
        let mut out: Option<Env> = None;
        let mut reachable = true;
        for case in named_children(body) {
            if case.kind() != "case_clause" || !reachable {
                continue;
            }
            let patterns: Vec<Node> = named_children(case)
                .into_iter()
                .filter(|c| c.kind() == "case_pattern")
                .collect();
            let guard = named_children(case)
                .into_iter()
                .any(|c| c.kind() == "if_clause");
            let decided = self.case_matches(&patterns, &s);
            if decided == Some(false) {
                continue;
            }
            let mut state = env.clone();
            for p in &patterns {
                // A capture pattern binds the subject.
                for id in named_children(*p) {
                    if id.kind() == "dotted_name" || id.kind() == "identifier" {
                        let name = self.text(id);
                        if !name.contains('.') && name != "_" {
                            state.vars.insert(name.to_string(), s.clone());
                        }
                    }
                }
            }
            if let Some(cons) = case.child_by_field_name("consequence") {
                out = join_env(out, self.block(cons, Some(state)));
            }
            if decided == Some(true) && !guard {
                reachable = false;
            }
        }
        if reachable {
            out = join_env(out, Some(env.clone()));
        }
        *env = out?;
        Some(())
    }

    /// Whether a case's patterns match the subject: Some(true) or
    /// Some(false) when that is known.
    fn case_matches(&self, patterns: &[Node], subject: &Val) -> Option<bool> {
        let mut any_unknown = false;
        for p in patterns {
            for alt in pattern_alternatives(*p) {
                match alt.kind() {
                    "_" => return Some(true),
                    "identifier" | "dotted_name" if !self.text(alt).contains('.') => {
                        return Some(true)
                    }
                    "string" | "integer" | "true" | "false" | "none" => {
                        let lit = literal(alt, self.src);
                        match (&subject.lit, lit) {
                            (Some(a), Some(b)) if *a == b => return Some(true),
                            (Some(_), Some(_)) => {}
                            _ => any_unknown = true,
                        }
                    }
                    _ => any_unknown = true,
                }
            }
        }
        if any_unknown || subject.lit.is_none() {
            None
        } else {
            Some(false)
        }
    }

    fn import(&mut self, node: Node, env: &mut Env) {
        if node.kind() == "import_statement" {
            for c in named_children(node) {
                match c.kind() {
                    "dotted_name" => {
                        let full = self.text(c);
                        let first = full.split('.').next().unwrap_or(full).to_string();
                        let v = module_val(first.clone(), self.line(c));
                        env.vars.insert(first, v);
                    }
                    "aliased_import" => {
                        let (Some(name), Some(alias)) = (
                            c.child_by_field_name("name"),
                            c.child_by_field_name("alias"),
                        ) else {
                            continue;
                        };
                        let v = module_val(self.text(name).to_string(), self.line(c));
                        env.vars.insert(self.text(alias).to_string(), v);
                    }
                    _ => {}
                }
            }
            return;
        }
        let module = node
            .child_by_field_name("module_name")
            .map(|m| self.text(m).trim_start_matches('.').to_string())
            .unwrap_or_default();
        for c in named_children(node) {
            if Some(c) == node.child_by_field_name("module_name") {
                continue;
            }
            let (name, alias) = match c.kind() {
                "dotted_name" => (self.text(c).to_string(), self.text(c).to_string()),
                "aliased_import" => match (
                    c.child_by_field_name("name"),
                    c.child_by_field_name("alias"),
                ) {
                    (Some(n), Some(a)) => (self.text(n).to_string(), self.text(a).to_string()),
                    _ => continue,
                },
                _ => continue,
            };
            let path = if module.is_empty() {
                name
            } else {
                format!("{module}.{name}")
            };
            let v = module_val(path, self.line(c));
            env.vars.insert(alias, v);
        }
    }

    /// Variables a condition inspects with a content check: membership of a
    /// special string or in a list of constants, equality with a constant,
    /// startswith/endswith/isalnum..., or a regular expression match.
    fn checked(&self, cond: Node, env: &Env) -> Vec<String> {
        let mut out = Vec::new();
        self.collect_checks(cond, &mut out, 0);
        let mut all = out.clone();
        for v in &out {
            if let Some(d) = env.deps.get(v) {
                all.extend(d.iter().cloned());
            }
        }
        all.sort();
        all.dedup();
        all
    }

    fn collect_checks(&self, n: Node, out: &mut Vec<String>, depth: u32) {
        if depth > 20 {
            return;
        }
        match n.kind() {
            "boolean_operator" | "parenthesized_expression" | "not_operator" => {
                for c in named_children(n) {
                    self.collect_checks(c, out, depth + 1);
                }
            }
            "comparison_operator" => {
                let operands: Vec<Node> = named_children(n);
                let mut cursor = n.walk();
                let ops: Vec<String> = n
                    .children_by_field_name("operators", &mut cursor)
                    .map(|o| {
                        self.text(o)
                            .split_whitespace()
                            .collect::<Vec<_>>()
                            .join(" ")
                    })
                    .collect();
                if operands.len() != 2 || ops.len() != 1 {
                    return;
                }
                let (a, b) = (operands[0], operands[1]);
                let is_lit = |x: Node| {
                    matches!(x.kind(), "string" | "integer" | "list" | "tuple" | "set")
                        && literalish(x)
                };
                match ops[0].as_str() {
                    "in" | "not in" => {
                        if is_lit(a) {
                            out.extend(self.identifiers(b));
                        } else if is_lit(b) {
                            out.extend(self.identifiers(a));
                        }
                    }
                    "==" | "!=" => {
                        if a.kind() == "string" {
                            out.extend(self.identifiers(b));
                        } else if b.kind() == "string" {
                            out.extend(self.identifiers(a));
                        }
                    }
                    _ => {}
                }
            }
            "call" => {
                let Some(f) = n.child_by_field_name("function") else {
                    return;
                };
                if f.kind() == "attribute" {
                    let m = f
                        .child_by_field_name("attribute")
                        .map(|a| self.text(a))
                        .unwrap_or("");
                    let obj = f.child_by_field_name("object");
                    let qual = self.text(f);
                    if matches!(
                        m,
                        "startswith"
                            | "endswith"
                            | "isalnum"
                            | "isalpha"
                            | "isdigit"
                            | "isdecimal"
                            | "isnumeric"
                            | "isidentifier"
                            | "isascii"
                    ) {
                        if let Some(o) = obj {
                            out.extend(self.identifiers(o));
                        }
                    } else if matches!(qual, "re.match" | "re.fullmatch" | "re.search") {
                        if let Some(args) = n.child_by_field_name("arguments") {
                            if let Some(s) = named_children(args).get(1) {
                                out.extend(self.identifiers(*s));
                            }
                        }
                    } else if matches!(m, "match" | "fullmatch" | "search") {
                        if let Some(args) = n.child_by_field_name("arguments") {
                            if let Some(s) = named_children(args).first() {
                                out.extend(self.identifiers(*s));
                            }
                        }
                    }
                }
            }
            _ => {}
        }
    }

    /// Variable names read by an expression (not callee or attribute names).
    fn identifiers(&self, n: Node) -> Vec<String> {
        let mut out = Vec::new();
        self.collect_identifiers(n, &mut out, 0);
        out
    }

    fn collect_identifiers(&self, n: Node, out: &mut Vec<String>, depth: u32) {
        if depth > 40 || out.len() > MAX_DEPS {
            return;
        }
        match n.kind() {
            "identifier" => out.push(self.text(n).to_string()),
            "attribute" => {
                if let Some(o) = n.child_by_field_name("object") {
                    self.collect_identifiers(o, out, depth + 1);
                }
            }
            "call" => {
                if let Some(f) = n.child_by_field_name("function") {
                    if f.kind() == "attribute" {
                        if let Some(o) = f.child_by_field_name("object") {
                            self.collect_identifiers(o, out, depth + 1);
                        }
                    }
                }
                if let Some(a) = n.child_by_field_name("arguments") {
                    self.collect_identifiers(a, out, depth + 1);
                }
            }
            "keyword_argument" => {
                if let Some(v) = n.child_by_field_name("value") {
                    self.collect_identifiers(v, out, depth + 1);
                }
            }
            "lambda" | "string_start" | "string_end" => {}
            _ => {
                for c in named_children(n) {
                    self.collect_identifiers(c, out, depth + 1);
                }
            }
        }
    }

    // ---- expressions -------------------------------------------------------

    fn eval(&mut self, node: Node, env: &mut Env) -> Val {
        self.steps += 1;
        if self.depth > MAX_DEPTH || self.steps > MAX_STEPS {
            return Val::unknown();
        }
        self.depth += 1;
        let v = self.eval_inner(node, env);
        self.depth -= 1;
        v
    }

    fn eval_inner(&mut self, node: Node, env: &mut Env) -> Val {
        match node.kind() {
            "identifier" => {
                let name = self.text(node);
                match env.vars.get(name) {
                    Some(v) => v.clone(),
                    None => match name {
                        "open" | "eval" | "exec" | "compile" | "str" | "int" | "float" | "bool"
                        | "len" | "bytes" | "repr" | "list" | "dict" | "tuple" | "set"
                        | "print" | "isinstance" | "range" | "sorted" | "reversed" | "min"
                        | "max" | "sum" | "abs" | "ord" | "chr" | "hex" | "format" | "getattr"
                        | "hasattr" | "type" | "id" | "hash" | "round" | "input" | "enumerate"
                        | "zip" | "map" | "filter" | "any" | "all" | "iter" | "next" | "super"
                        | "object" | "vars" | "globals" | "locals" => {
                            Val::module(name.to_string(), Taint::default())
                        }
                        _ => Val::unknown(),
                    },
                }
            }
            "string" => self.string(node, env),
            "concatenated_string" => {
                let parts: Vec<Val> = named_children(node)
                    .into_iter()
                    .map(|p| self.eval(p, env))
                    .collect();
                parts.iter().skip(1).fold(
                    parts
                        .first()
                        .cloned()
                        .unwrap_or_else(|| Val::lit(Lit::Str(String::new()))),
                    |a, b| binary("+", &a, b),
                )
            }
            "integer" => match literal(node, self.src) {
                Some(l) => Val::lit(l),
                None => Val::clean(),
            },
            "float" => Val::clean(),
            "true" => Val::lit(Lit::Bool(true)),
            "false" => Val::lit(Lit::Bool(false)),
            "none" => Val::lit(Lit::None),
            "parenthesized_expression" => named_children(node)
                .first()
                .map(|e| self.eval(*e, env))
                .unwrap_or_else(Val::unknown),
            "binary_operator" => {
                let (Some(l), Some(r)) = (
                    node.child_by_field_name("left"),
                    node.child_by_field_name("right"),
                ) else {
                    return Val::unknown();
                };
                let op = node
                    .child_by_field_name("operator")
                    .map(|o| self.text(o))
                    .unwrap_or("");
                let a = self.eval(l, env);
                let b = self.eval(r, env);
                binary(op, &a, &b)
            }
            "boolean_operator" => {
                let (Some(l), Some(r)) = (
                    node.child_by_field_name("left"),
                    node.child_by_field_name("right"),
                ) else {
                    return Val::unknown();
                };
                let op = node
                    .child_by_field_name("operator")
                    .map(|o| self.text(o))
                    .unwrap_or("");
                let a = self.eval(l, env);
                match (op, a.lit.as_ref().map(Lit::truthy)) {
                    ("and", Some(false)) | ("or", Some(true)) => a,
                    ("and", Some(true)) | ("or", Some(false)) => self.eval(r, env),
                    _ => {
                        let b = self.eval(r, env);
                        join(&a, &b)
                    }
                }
            }
            "not_operator" => {
                let v = node
                    .child_by_field_name("argument")
                    .map(|a| self.eval(a, env))
                    .unwrap_or_else(Val::unknown);
                match v.lit {
                    Some(l) => Val::lit(Lit::Bool(!l.truthy())),
                    None => Val::clean(),
                }
            }
            "comparison_operator" => self.comparison(node, env),
            "unary_operator" => {
                let v = node
                    .child_by_field_name("argument")
                    .map(|a| self.eval(a, env))
                    .unwrap_or_else(Val::unknown);
                let op = node
                    .child_by_field_name("operator")
                    .map(|o| self.text(o))
                    .unwrap_or("");
                match (op, &v.lit) {
                    ("-", Some(Lit::Int(i))) => Val::lit(Lit::Int(i.saturating_neg())),
                    _ => v.opaque(),
                }
            }
            "conditional_expression" => {
                let parts = named_children(node);
                if parts.len() < 3 {
                    return Val::unknown();
                }
                let c = self.eval(parts[1], env);
                match c.lit.as_ref().map(Lit::truthy) {
                    Some(true) => self.eval(parts[0], env),
                    Some(false) => self.eval(parts[2], env),
                    None => {
                        let a = self.eval(parts[0], env);
                        let b = self.eval(parts[2], env);
                        join(&a, &b)
                    }
                }
            }
            "list" | "tuple" | "expression_list" => {
                let items = named_children(node);
                if items.len() > MAX_SEQ || items.iter().any(|i| i.kind() == "list_splat") {
                    let t = items
                        .into_iter()
                        .fold(Taint::default(), |a, i| a.or(self.eval(i, env).t));
                    return Val::taint(t);
                }
                let vals: Vec<Val> = items.into_iter().map(|i| self.eval(i, env)).collect();
                Val::seq(vals)
            }
            "dictionary" => {
                let mut entries = Vec::new();
                let mut t = Taint::default();
                let mut exact = true;
                for p in named_children(node) {
                    if p.kind() == "pair" {
                        let (Some(k), Some(v)) =
                            (p.child_by_field_name("key"), p.child_by_field_name("value"))
                        else {
                            continue;
                        };
                        let kv = self.eval(k, env);
                        let vv = self.eval(v, env);
                        t = t.or(vv.t).or(kv.t);
                        match kv.lit {
                            Some(l) if entries.len() < MAX_SEQ => entries.push((l, vv)),
                            _ => exact = false,
                        }
                    } else {
                        exact = false;
                        t = t.or(self.eval(p, env).t);
                    }
                }
                if exact {
                    Val::map(entries)
                } else {
                    Val::taint(t)
                }
            }
            "set" => {
                let t = named_children(node)
                    .into_iter()
                    .fold(Taint::default(), |a, i| a.or(self.eval(i, env).t));
                Val::taint(t)
            }
            "list_comprehension"
            | "set_comprehension"
            | "generator_expression"
            | "dictionary_comprehension" => self.comprehension(node, env),
            "subscript" => self.subscript(node, env),
            "attribute" => self.attribute(node, env),
            "call" => self.call(node, env),
            "lambda" => Val::clean(),
            "await" | "list_splat" | "dictionary_splat" | "parenthesized_list_splat" => {
                named_children(node)
                    .first()
                    .map(|e| self.eval(*e, env))
                    .unwrap_or_else(Val::unknown)
            }
            "named_expression" => {
                let (Some(name), Some(value)) = (
                    node.child_by_field_name("name"),
                    node.child_by_field_name("value"),
                ) else {
                    return Val::unknown();
                };
                let v = self.eval(value, env);
                self.assign(name, v.clone(), value, env);
                v
            }
            "keyword_argument" => node
                .child_by_field_name("value")
                .map(|v| self.eval(v, env))
                .unwrap_or_else(Val::unknown),
            _ => {
                let t = named_children(node)
                    .into_iter()
                    .fold(Taint::unknown(), |a, c| a.or(self.eval(c, env).t));
                Val::taint(t)
            }
        }
    }

    fn string(&mut self, node: Node, env: &mut Env) -> Val {
        let mut text = String::new();
        let mut t = Taint::default();
        let mut exact = true;
        for c in named_children(node) {
            match c.kind() {
                "string_content" | "escape_sequence" => {
                    let s = self.text(c);
                    if c.kind() == "escape_sequence" {
                        text.push_str(&unescape(s));
                    } else {
                        text.push_str(s);
                    }
                }
                "interpolation" => {
                    let v = c
                        .child_by_field_name("expression")
                        .map(|e| self.eval(e, env))
                        .unwrap_or_else(Val::unknown);
                    t = t.or(v.t);
                    match &v.lit {
                        Some(Lit::Str(s)) => text.push_str(s),
                        Some(Lit::Int(i)) => text.push_str(&i.to_string()),
                        _ => exact = false,
                    }
                }
                _ => {}
            }
        }
        if exact && text.len() <= MAX_STR {
            Val {
                t,
                lit: Some(Lit::Str(text)),
                shape: Shape::Opaque,
            }
        } else {
            Val::taint(t)
        }
    }

    fn comparison(&mut self, node: Node, env: &mut Env) -> Val {
        let operands: Vec<Node> = named_children(node);
        let mut cursor = node.walk();
        let ops: Vec<String> = node
            .children_by_field_name("operators", &mut cursor)
            .map(|o| {
                self.text(o)
                    .split_whitespace()
                    .collect::<Vec<_>>()
                    .join(" ")
            })
            .collect();
        let vals: Vec<Val> = operands.iter().map(|o| self.eval(*o, env)).collect();
        if vals.len() != ops.len() + 1 {
            return Val::clean();
        }
        let mut result = true;
        for (i, op) in ops.iter().enumerate() {
            let (a, b) = (&vals[i], &vals[i + 1]);
            let r = match (op.as_str(), &a.lit, &b.lit) {
                ("in", Some(Lit::Str(x)), Some(Lit::Str(y))) => Some(y.contains(x.as_str())),
                ("not in", Some(Lit::Str(x)), Some(Lit::Str(y))) => Some(!y.contains(x.as_str())),
                ("in" | "not in", Some(x), None) => match &b.shape {
                    Shape::Seq(items) if items.iter().all(|i| i.lit.is_some()) => {
                        let found = items.iter().any(|i| i.lit.as_ref() == Some(x));
                        Some(if op == "in" { found } else { !found })
                    }
                    _ => None,
                },
                ("==", Some(x), Some(y)) => Some(x == y),
                ("!=", Some(x), Some(y)) => Some(x != y),
                ("is", Some(Lit::None), Some(Lit::None)) => Some(true),
                ("is not", Some(Lit::None), Some(Lit::None)) => Some(false),
                ("<", Some(Lit::Int(x)), Some(Lit::Int(y))) => Some(x < y),
                ("<=", Some(Lit::Int(x)), Some(Lit::Int(y))) => Some(x <= y),
                (">", Some(Lit::Int(x)), Some(Lit::Int(y))) => Some(x > y),
                (">=", Some(Lit::Int(x)), Some(Lit::Int(y))) => Some(x >= y),
                _ => None,
            };
            match r {
                Some(true) => {}
                Some(false) => result = false,
                None => return Val::clean(),
            }
        }
        Val::lit(Lit::Bool(result))
    }

    fn comprehension(&mut self, node: Node, env: &mut Env) -> Val {
        let mut scope = env.clone();
        let mut t = Taint::default();
        for c in named_children(node) {
            if c.kind() == "for_in_clause" {
                let (Some(left), Some(right)) = (
                    c.child_by_field_name("left"),
                    c.child_by_field_name("right"),
                ) else {
                    continue;
                };
                let it = self.eval(right, &mut scope);
                t = t.or(it.t);
                self.assign(left, it.opaque(), right, &mut scope);
            }
        }
        if let Some(body) = node.child_by_field_name("body") {
            let v = self.eval(body, &mut scope);
            t = t.or(v.t);
        }
        Val::taint(t)
    }

    fn subscript(&mut self, node: Node, env: &mut Env) -> Val {
        let Some(obj) = node.child_by_field_name("value") else {
            return Val::unknown();
        };
        let base = self.eval(obj, env);
        let mut cursor = node.walk();
        let subs: Vec<Node> = node
            .children_by_field_name("subscript", &mut cursor)
            .collect();
        let Some(index) = subs.first().copied() else {
            return base.opaque();
        };
        if index.kind() == "slice" {
            let parts: Vec<Option<Val>> = self.slice_parts(index, env);
            if let (Some(Lit::Str(s)), Some(bounds)) = (&base.lit, slice_bounds(&parts)) {
                let chars: Vec<char> = s.chars().collect();
                let (from, to) = resolve_slice(chars.len(), bounds);
                return Val::lit(Lit::Str(chars[from..to].iter().collect()));
            }
            return match &base.shape {
                Shape::Seq(items) => match slice_bounds(&parts) {
                    Some(bounds) => {
                        let (from, to) = resolve_slice(items.len(), bounds);
                        Val::seq(items[from..to].to_vec())
                    }
                    None => base.opaque(),
                },
                _ => base.opaque(),
            };
        }
        let key = self.eval(index, env);
        match (&base.shape, &key.lit) {
            (Shape::Seq(items), Some(Lit::Int(i))) => match index_of(items.len(), *i) {
                Some(at) => items[at].clone(),
                None => base.opaque(),
            },
            (Shape::Map(es), Some(k)) => match es.iter().find(|(k2, _)| k2 == k) {
                Some((_, v)) => v.clone(),
                None => Val::unknown(),
            },
            _ => match (&base.lit, &key.lit) {
                (Some(Lit::Str(s)), Some(Lit::Int(i))) => {
                    let chars: Vec<char> = s.chars().collect();
                    match index_of(chars.len(), *i) {
                        Some(at) => Val::lit(Lit::Str(chars[at].to_string())),
                        None => Val::clean(),
                    }
                }
                _ => Val::taint(base.t.or(if base.t.src != 0 {
                    Taint::default()
                } else {
                    key.t.sanitize(ALL)
                })),
            },
        }
    }

    fn slice_parts(&mut self, slice: Node, env: &mut Env) -> Vec<Option<Val>> {
        // start : stop [: step]; missing parts are None.
        let mut parts: Vec<Option<Val>> = vec![None];
        let mut cursor = slice.walk();
        for c in slice.children(&mut cursor) {
            if c.kind() == ":" {
                parts.push(None);
            } else if c.is_named() {
                let v = self.eval(c, env);
                if let Some(last) = parts.last_mut() {
                    *last = Some(v);
                }
            }
        }
        parts
    }

    fn attribute(&mut self, node: Node, env: &mut Env) -> Val {
        let (Some(obj), Some(attr)) = (
            node.child_by_field_name("object"),
            node.child_by_field_name("attribute"),
        ) else {
            return Val::unknown();
        };
        let base = self.eval(obj, env);
        let name = self.text(attr);
        if let Some(path) = base.path() {
            return path_val(format!("{path}.{name}"), base.t, self.line(node));
        }
        match (&base.shape, name) {
            (Shape::FsPath, "parent" | "name" | "stem" | "suffix") => Val {
                shape: Shape::FsPath,
                ..base.opaque()
            },
            _ => base.opaque(),
        }
    }

    // ---- calls ---------------------------------------------------------------

    fn call(&mut self, node: Node, env: &mut Env) -> Val {
        self.evaluated.insert(node.start_byte());
        let Some(func) = node.child_by_field_name("function") else {
            return Val::unknown();
        };
        // The callee: a module path (`subprocess.run`), or a method of a value.
        let (qual, method, recv, recv_var): (String, String, Option<Val>, Option<String>) =
            match func.kind() {
                "attribute" => {
                    let obj = func.child_by_field_name("object");
                    let m = func
                        .child_by_field_name("attribute")
                        .map(|a| self.text(a).to_string())
                        .unwrap_or_default();
                    let base = obj.map(|o| self.eval(o, env)).unwrap_or_else(Val::unknown);
                    match base.path() {
                        Some(p) => (format!("{p}.{m}"), m, Some(base.clone()), None),
                        None => {
                            let var = obj
                                .filter(|o| o.kind() == "identifier")
                                .map(|o| self.text(o).to_string());
                            (String::new(), m, Some(base), var)
                        }
                    }
                }
                _ => {
                    let v = self.eval(func, env);
                    match v.path() {
                        Some(p) => (p.to_string(), String::new(), None, None),
                        None => (String::new(), String::new(), Some(v), None),
                    }
                }
            };
        let mut args: Vec<Val> = Vec::new();
        let mut arg_nodes: Vec<Node> = Vec::new();
        let mut kwargs: Vec<(String, Val)> = Vec::new();
        if let Some(list) = node.child_by_field_name("arguments") {
            for a in named_children(list) {
                match a.kind() {
                    "keyword_argument" => {
                        let k = a
                            .child_by_field_name("name")
                            .map(|n| self.text(n).to_string())
                            .unwrap_or_default();
                        let v = a
                            .child_by_field_name("value")
                            .map(|v| self.eval(v, env))
                            .unwrap_or_else(Val::unknown);
                        kwargs.push((k, v));
                    }
                    "comment" => {}
                    _ => {
                        args.push(self.eval(a, env));
                        arg_nodes.push(a);
                    }
                }
            }
        }
        let kw = |name: &str| {
            kwargs
                .iter()
                .find(|(k, _)| k == name)
                .map(|(_, v)| v.clone())
        };
        let arg = |i: usize, name: &str| args.get(i).cloned().or_else(|| kw(name));
        let all_t = args
            .iter()
            .chain(kwargs.iter().map(|(_, v)| v))
            .fold(Taint::default(), |a, v| a.or(v.t));
        let recv_t = recv.as_ref().map(|r| r.t).unwrap_or_default();

        // Mutating methods of tracked containers.
        if let (Some(var), Some(r)) = (&recv_var, &recv) {
            if let Some(v) = self.container_method(var, r, &method, &args, &kwargs, env) {
                return v;
            }
        }

        let last = qual.rsplit('.').next().unwrap_or("").to_string();
        let callee = if qual.is_empty() {
            method.clone()
        } else {
            qual.clone()
        };

        // ---- sinks ----
        match qual.as_str() {
            "eval" | "exec" | "compile" | "builtins.eval" | "builtins.exec" => {
                if let Some(v) = args.first() {
                    self.hit(CODE, node, &callee, v.t);
                }
                return Val::taint(all_t.or(Taint::unknown()));
            }
            "os.system"
            | "os.popen"
            | "commands.getoutput"
            | "commands.getstatusoutput"
            | "subprocess.getoutput"
            | "subprocess.getstatusoutput" => {
                if let Some(v) = arg(0, "cmd") {
                    self.hit(CMD, node, &callee, v.t);
                }
                return Val::unknown();
            }
            "subprocess.run"
            | "subprocess.call"
            | "subprocess.check_call"
            | "subprocess.check_output"
            | "subprocess.Popen" => {
                if let Some(v) = arg(0, "args") {
                    let shell = kw("shell").and_then(|s| s.lit).map(|l| l.truthy());
                    let t = command_taint(&v, shell);
                    self.hit(CMD, node, &callee, t);
                }
                return Val::taint(all_t.or(Taint::unknown()));
            }
            "pickle.loads"
            | "pickle.load"
            | "cPickle.loads"
            | "cPickle.load"
            | "_pickle.loads"
            | "marshal.loads"
            | "marshal.load"
            | "dill.loads"
            | "dill.load"
            | "jsonpickle.decode"
            | "yaml.unsafe_load"
            | "yaml.unsafe_load_all"
            | "shelve.open" => {
                if let Some(v) = args.first() {
                    self.hit(DESER, node, &callee, v.t);
                }
                return Val::unknown();
            }
            "yaml.load" | "yaml.load_all" => {
                let loader = arg(1, "Loader");
                let safe = loader
                    .as_ref()
                    .and_then(|l| l.path().map(|p| p.to_string()))
                    .map(|p| {
                        p.ends_with("SafeLoader")
                            || p.ends_with("CSafeLoader")
                            || p.ends_with("BaseLoader")
                    })
                    .unwrap_or(false);
                if !safe {
                    if let Some(v) = args.first() {
                        self.hit(DESER, node, &callee, v.t);
                    }
                } else if let Some(v) = args.first() {
                    // Safe loader: the syntactic rule must not report it either.
                    self.hit(DESER, node, &callee, v.t.sanitize(ALL));
                }
                return Val::taint(all_t.or(Taint::unknown()));
            }
            "open" | "io.open" | "codecs.open" | "os.open" | "os.remove" | "os.unlink"
            | "os.rmdir" | "os.removedirs" | "os.mkdir" | "os.makedirs" | "os.listdir"
            | "os.scandir" | "os.stat" | "os.lstat" | "os.chmod" | "os.rename" | "os.replace"
            | "os.path.exists" | "os.path.isfile" | "os.path.isdir" | "os.path.getsize"
            | "os.path.getmtime" | "shutil.copy" | "shutil.copyfile" | "shutil.copy2"
            | "shutil.copytree" | "shutil.move" | "shutil.rmtree" | "flask.send_file"
            | "tarfile.open" | "zipfile.ZipFile" | "builtins.open" => {
                if let Some(v) = arg(0, "file")
                    .or_else(|| kw("path"))
                    .or_else(|| kw("filename"))
                {
                    self.hit(PATH, node, &callee, v.t);
                }
                return Val::unknown();
            }
            "flask.redirect"
            | "werkzeug.utils.redirect"
            | "werkzeug.redirect"
            | "django.shortcuts.redirect"
            | "django.http.HttpResponseRedirect" => {
                if let Some(v) = arg(0, "location") {
                    self.hit(REDIRECT, node, &callee, v.t);
                }
                return Val {
                    t: Taint::default(),
                    lit: None,
                    shape: Shape::Response(Box::new(Val::clean())),
                };
            }
            "flask.render_template_string" | "flask.Markup" | "markupsafe.Markup" => {
                if let Some(v) = args.first() {
                    self.hit(XSS, node, &callee, v.t);
                }
                return Val::clean();
            }
            "flask.render_template" | "flask.jsonify" | "flask.json.jsonify" | "json.dumps" => {
                let body = Val::clean();
                return Val {
                    t: Taint::default(),
                    lit: None,
                    shape: Shape::Response(Box::new(body)),
                };
            }
            "flask.make_response"
            | "flask.Response"
            | "werkzeug.Response"
            | "werkzeug.wrappers.Response"
            | "django.http.HttpResponse" => {
                let body = match args.first() {
                    Some(Val {
                        shape: Shape::Seq(items),
                        ..
                    }) => items.first().cloned().unwrap_or_else(Val::clean),
                    Some(Val {
                        shape: Shape::Response(b),
                        ..
                    }) => (**b).clone(),
                    Some(v) => v.clone(),
                    None => Val::clean(),
                };
                return Val {
                    t: all_t,
                    lit: None,
                    shape: Shape::Response(Box::new(body)),
                };
            }
            "elementpath.select" | "elementpath.iter_select" | "elementpath.select_first" => {
                if let Some(v) = arg(1, "path") {
                    self.hit(XPATH, node, &callee, v.t);
                }
                return Val::unknown();
            }
            "lxml.etree.XPath" | "lxml.etree.ETXPath" => {
                if let Some(v) = args.first() {
                    self.hit(XPATH, node, &callee, v.t);
                }
                return Val::unknown();
            }
            "xml.sax.make_parser" => {
                return Val {
                    t: Taint::unknown(),
                    lit: None,
                    shape: Shape::Parser(false),
                }
            }
            "lxml.etree.XMLParser" => {
                let external = kw("resolve_entities")
                    .and_then(|v| v.lit)
                    .map(|l| l.truthy())
                    .unwrap_or(false);
                return Val {
                    t: Taint::unknown(),
                    lit: None,
                    shape: Shape::Parser(external),
                };
            }
            "xml.dom.minidom.parseString"
            | "xml.dom.minidom.parse"
            | "xml.dom.pulldom.parseString"
            | "xml.dom.pulldom.parse"
            | "lxml.etree.fromstring"
            | "lxml.etree.XML"
            | "lxml.etree.parse" => {
                let parser = arg(1, "parser");
                if let (
                    Some(data),
                    Some(Val {
                        shape: Shape::Parser(external),
                        ..
                    }),
                ) = (args.first(), parser)
                {
                    let t = if external {
                        data.t
                    } else {
                        data.t.sanitize(ALL)
                    };
                    self.hit(XXE, node, &callee, t);
                }
                return Val::unknown();
            }
            "configparser.ConfigParser"
            | "configparser.RawConfigParser"
            | "configparser.SafeConfigParser" => return Val::config(Vec::new()),
            "pathlib.Path" | "pathlib.PurePath" | "pathlib.PosixPath" | "pathlib.WindowsPath" => {
                return Val {
                    t: all_t,
                    lit: None,
                    shape: Shape::FsPath,
                };
            }
            _ => {}
        }

        // Methods of values.
        if qual.is_empty() {
            let r = recv.clone().unwrap_or_else(Val::unknown);
            match method.as_str() {
                "execute" | "executemany" | "executescript" | "raw" => {
                    if let Some(v) = args.first() {
                        self.hit(SQL, node, &callee, v.t);
                    }
                    return Val::taint(Taint::unknown());
                }
                "xpath" => {
                    if let Some(v) = arg(0, "_path") {
                        self.hit(XPATH, node, &callee, v.t);
                    }
                    return Val::unknown();
                }
                "search" if args.len() >= 2 || kw("search_filter").is_some() => {
                    if let Some(v) = arg(1, "search_filter") {
                        self.hit(LDAP, node, &callee, v.t);
                    }
                    return Val::unknown();
                }
                "search_s" | "search_st" | "search_ext" | "search_ext_s" => {
                    if let Some(v) = arg(2, "filterstr") {
                        self.hit(LDAP, node, &callee, v.t);
                    }
                    return Val::unknown();
                }
                "parse" | "parseString" | "feed" => {
                    if let Shape::Parser(external) = r.shape {
                        if let Some(data) = args.first() {
                            let t = if external {
                                data.t
                            } else {
                                data.t.sanitize(ALL)
                            };
                            self.hit(XXE, node, &callee, t);
                        }
                        return Val::unknown();
                    }
                }
                "open" | "read_text" | "read_bytes" | "write_text" | "write_bytes" | "exists"
                | "is_file" | "is_dir" | "unlink" | "rmdir" | "mkdir" | "touch" | "iterdir"
                | "stat" | "rename" | "glob" | "rglob" | "chmod" => {
                    if r.shape == Shape::FsPath {
                        self.hit(PATH, node, &format!("Path.{method}"), r.t);
                        return Val::unknown();
                    }
                }
                "resolve" | "absolute" | "expanduser" | "joinpath" | "with_name"
                | "with_suffix" | "relative_to"
                    if r.shape == Shape::FsPath =>
                {
                    return Val {
                        t: r.t.or(all_t),
                        lit: None,
                        shape: Shape::FsPath,
                    };
                }
                _ => {}
            }
        }

        // ---- sanitisers and value-producing functions ----
        let name_for_heuristic = if qual.is_empty() {
            method.to_lowercase()
        } else {
            last.to_lowercase()
        };
        match qual.as_str() {
            "html.escape"
            | "markupsafe.escape"
            | "flask.escape"
            | "cgi.escape"
            | "xml.sax.saxutils.escape"
            | "bleach.clean"
            | "django.utils.html.escape" => {
                return args
                    .first()
                    .cloned()
                    .unwrap_or_else(Val::clean)
                    .opaque()
                    .sanitized(XSS);
            }
            "shlex.quote" | "pipes.quote" => {
                return args
                    .first()
                    .cloned()
                    .unwrap_or_else(Val::clean)
                    .opaque()
                    .sanitized(CMD)
            }
            "os.path.basename" | "werkzeug.utils.secure_filename" | "werkzeug.secure_filename" => {
                return args
                    .first()
                    .cloned()
                    .unwrap_or_else(Val::clean)
                    .opaque()
                    .sanitized(PATH);
            }
            "ldap3.utils.conv.escape_filter_chars"
            | "ldap.filter.escape_filter_chars"
            | "ldap.dn.escape_dn_chars"
            | "ldap.filter.filter_format" => {
                return Val::taint(all_t).sanitized(LDAP);
            }
            "int" | "float" | "bool" | "len" | "hash" | "ord" | "abs" | "round" | "isinstance"
            | "hasattr" | "id" | "type" | "callable" => {
                return match (qual.as_str(), args.first().and_then(|a| a.lit.clone())) {
                    ("len", Some(Lit::Str(s))) => Val::lit(Lit::Int(s.chars().count() as i64)),
                    ("int", Some(Lit::Str(s))) => s
                        .trim()
                        .parse()
                        .map(|i| Val::lit(Lit::Int(i)))
                        .unwrap_or_else(|_| Val::clean()),
                    ("int", Some(Lit::Int(i))) => Val::lit(Lit::Int(i)),
                    ("len", _) => match args.first().map(|a| &a.shape) {
                        Some(Shape::Seq(items)) => Val::lit(Lit::Int(items.len() as i64)),
                        _ => Val::clean(),
                    },
                    _ => Val::clean(),
                };
            }
            "str" | "bytes" | "repr" | "format" => {
                return match args.first() {
                    Some(Val {
                        lit: Some(Lit::Int(i)),
                        ..
                    }) if qual == "str" => Val::lit(Lit::Str(i.to_string())),
                    Some(v) if v.lit.is_some() && qual == "str" => v.clone(),
                    Some(v) => {
                        if v.shape == Shape::FsPath {
                            Val::taint(v.t)
                        } else {
                            v.opaque()
                        }
                    }
                    None => Val::lit(Lit::Str(String::new())),
                };
            }
            "list" | "tuple" => {
                return match args.first() {
                    Some(
                        v @ Val {
                            shape: Shape::Seq(_),
                            ..
                        },
                    ) => v.clone(),
                    Some(v) => v.opaque(),
                    None => Val::seq(Vec::new()),
                };
            }
            "dict" if args.is_empty() && kwargs.is_empty() => return Val::map(Vec::new()),
            "dict" if args.is_empty() => {
                return Val::map(
                    kwargs
                        .iter()
                        .map(|(k, v)| (Lit::Str(k.clone()), v.clone()))
                        .collect(),
                );
            }
            "os.getenv" | "os.environ.get" | "input" | "sys.stdin.read" | "sys.stdin.readline" => {
                return Val::unknown()
            }
            _ => {}
        }
        if name_for_heuristic.contains("escape")
            && (name_for_heuristic.contains("html") || name_for_heuristic.contains("xml"))
        {
            return Val::taint(all_t.or(recv_t)).sanitized(XSS);
        }

        // String methods with constant folding.
        if qual.is_empty() {
            if let Some(r) = &recv {
                if let Some(v) = string_method(&method, r, &args) {
                    return v;
                }
            }
        }

        // Pure library functions compute their result from their inputs only.
        if !qual.is_empty() && PURE_MODULES.iter().any(|m| qual.starts_with(m)) {
            return Val::taint(all_t);
        }
        // A mutating method of an object in a variable (buf.write(x),
        // items.add(x)): the object now holds what was passed in.
        if let (Some(var), Some(r)) = (&recv_var, &recv) {
            if MUTATORS.contains(&method.as_str()) && all_t.src != 0 {
                let mut held = r.clone();
                held.t = held.t.or(all_t);
                held.shape = match held.shape {
                    s @ (Shape::Parser(_) | Shape::FsPath | Shape::Module(_)) => s,
                    _ => Shape::Opaque,
                };
                env.vars.insert(var.clone(), held);
                return Val::lit(Lit::None);
            }
        }

        // Anything else passes on what went in (the receiver included: a
        // module carries nothing, except the request object and what is
        // read from it). A result computed only from known values is still
        // unknown, since the function may return anything.
        let t = all_t.or(recv_t);
        if t.src != 0 {
            Val::taint(t)
        } else {
            Val::taint(t.or(Taint::unknown()))
        }
    }

    /// Methods that change a list, dict, configparser object or XML parser
    /// held in a variable. Returns the call's value when it was handled.
    fn container_method(
        &mut self,
        var: &str,
        r: &Val,
        method: &str,
        args: &[Val],
        kwargs: &[(String, Val)],
        env: &mut Env,
    ) -> Option<Val> {
        let kw = |name: &str| {
            kwargs
                .iter()
                .find(|(k, _)| k == name)
                .map(|(_, v)| v.clone())
        };
        match (&r.shape, method) {
            (Shape::Seq(items), "append") => {
                let mut items = items.clone();
                let v = args.first().cloned().unwrap_or_else(Val::unknown);
                if items.len() < MAX_SEQ {
                    items.push(v);
                    env.vars.insert(var.to_string(), Val::seq(items));
                } else {
                    env.vars.insert(var.to_string(), Val::taint(r.t.or(v.t)));
                }
                Some(Val::lit(Lit::None))
            }
            (Shape::Seq(items), "insert") => {
                let mut items = items.clone();
                let v = args.get(1).cloned().unwrap_or_else(Val::unknown);
                match args.first().and_then(|a| a.lit.clone()) {
                    Some(Lit::Int(i)) if items.len() < MAX_SEQ => {
                        let at = if i < 0 {
                            (items.len() as i64 + i).max(0) as usize
                        } else {
                            (i as usize).min(items.len())
                        };
                        items.insert(at, v);
                        env.vars.insert(var.to_string(), Val::seq(items));
                    }
                    _ => {
                        env.vars.insert(var.to_string(), Val::taint(r.t.or(v.t)));
                    }
                }
                Some(Val::lit(Lit::None))
            }
            (Shape::Seq(items), "pop") => {
                let mut items = items.clone();
                let at = match args.first().map(|a| a.lit.clone()) {
                    None => (!items.is_empty()).then(|| items.len() - 1),
                    Some(Some(Lit::Int(i))) => index_of(items.len(), i),
                    _ => None,
                };
                match at {
                    Some(at) => {
                        let v = items.remove(at);
                        env.vars.insert(var.to_string(), Val::seq(items));
                        Some(v)
                    }
                    None => {
                        env.vars.insert(var.to_string(), r.opaque());
                        Some(r.opaque())
                    }
                }
            }
            (Shape::Seq(items), "remove") => {
                let mut items = items.clone();
                match args.first().and_then(|a| a.lit.clone()) {
                    Some(l) => {
                        if let Some(at) = items.iter().position(|i| i.lit.as_ref() == Some(&l)) {
                            items.remove(at);
                            env.vars.insert(var.to_string(), Val::seq(items));
                        } else if items.iter().any(|i| i.lit.is_none()) {
                            env.vars.insert(var.to_string(), r.opaque());
                        }
                    }
                    None => {
                        env.vars.insert(var.to_string(), r.opaque());
                    }
                }
                Some(Val::lit(Lit::None))
            }
            (Shape::Seq(_), "extend" | "sort" | "reverse") => {
                let t = args.iter().fold(r.t, |a, v| a.or(v.t));
                if method == "reverse" {
                    if let Shape::Seq(items) = &r.shape {
                        let mut items = items.clone();
                        items.reverse();
                        env.vars.insert(var.to_string(), Val::seq(items));
                        return Some(Val::lit(Lit::None));
                    }
                }
                env.vars.insert(var.to_string(), Val::taint(t));
                Some(Val::lit(Lit::None))
            }
            (Shape::Seq(_), "clear") => {
                env.vars.insert(var.to_string(), Val::seq(Vec::new()));
                Some(Val::lit(Lit::None))
            }
            (Shape::Map(es), "get") => {
                let key = args.first().and_then(|a| a.lit.clone());
                let default = args.get(1).cloned().unwrap_or(Val::lit(Lit::None));
                Some(match key {
                    Some(k) => es
                        .iter()
                        .find(|(k2, _)| *k2 == k)
                        .map(|(_, v)| v.clone())
                        .unwrap_or(default),
                    None => Val::taint(r.t.or(default.t)),
                })
            }
            (Shape::Map(es), "pop") => {
                let mut es = es.clone();
                let key = args.first().and_then(|a| a.lit.clone());
                let default = args.get(1).cloned().unwrap_or_else(Val::unknown);
                match key {
                    Some(k) => {
                        let v = es
                            .iter()
                            .position(|(k2, _)| *k2 == k)
                            .map(|at| es.remove(at).1)
                            .unwrap_or(default);
                        env.vars.insert(var.to_string(), Val::map(es));
                        Some(v)
                    }
                    None => Some(r.opaque()),
                }
            }
            (Shape::Map(es), "setdefault") => {
                let key = args.first().and_then(|a| a.lit.clone());
                let default = args.get(1).cloned().unwrap_or(Val::lit(Lit::None));
                match key {
                    Some(k) => {
                        let mut es = es.clone();
                        let v = match es.iter().find(|(k2, _)| *k2 == k) {
                            Some((_, v)) => v.clone(),
                            None => {
                                es.push((k, default.clone()));
                                default
                            }
                        };
                        env.vars.insert(var.to_string(), Val::map(es));
                        Some(v)
                    }
                    None => Some(r.opaque()),
                }
            }
            (Shape::Map(_), "update") => {
                let t = args
                    .iter()
                    .chain(kwargs.iter().map(|(_, v)| v))
                    .fold(r.t, |a, v| a.or(v.t));
                env.vars.insert(var.to_string(), Val::taint(t));
                Some(Val::lit(Lit::None))
            }
            (Shape::Config(es), "set") => {
                let (Some(s), Some(k)) = (
                    args.first().and_then(|a| a.lit.clone()),
                    args.get(1).and_then(|a| a.lit.clone()),
                ) else {
                    env.vars.insert(
                        var.to_string(),
                        Val::taint(args.iter().fold(r.t, |a, v| a.or(v.t))),
                    );
                    return Some(Val::lit(Lit::None));
                };
                let v = args.get(2).cloned().unwrap_or_else(Val::unknown);
                let mut es = es.clone();
                match es.iter_mut().find(|(s2, k2, _)| *s2 == s && *k2 == k) {
                    Some(e) => e.2 = v,
                    None => es.push((s, k, v)),
                }
                env.vars.insert(var.to_string(), Val::config(es));
                Some(Val::lit(Lit::None))
            }
            (Shape::Config(es), "get") => {
                let s = args.first().and_then(|a| a.lit.clone());
                let k = args.get(1).and_then(|a| a.lit.clone());
                let fallback = kw("fallback");
                Some(match (s, k) {
                    (Some(s), Some(k)) => {
                        match es.iter().find(|(s2, k2, _)| *s2 == s && *k2 == k) {
                            Some((_, _, v)) => v.clone(),
                            None => fallback.unwrap_or_else(Val::unknown),
                        }
                    }
                    _ => r.opaque(),
                })
            }
            (Shape::Config(_), "add_section" | "has_section" | "has_option" | "sections") => {
                Some(Val::clean())
            }
            (Shape::Config(_), "read" | "read_string" | "read_file" | "read_dict") => {
                let t = args.iter().fold(r.t.or(Taint::unknown()), |a, v| a.or(v.t));
                env.vars.insert(var.to_string(), Val::taint(t));
                Some(Val::clean())
            }
            (Shape::Parser(external), "setFeature") => {
                let feature = args
                    .first()
                    .map(|a| {
                        a.path()
                            .map(|p| p.to_string())
                            .or_else(|| a.lit_str().map(|s| s.to_string()))
                            .unwrap_or_default()
                    })
                    .unwrap_or_default();
                let on = args.get(1).and_then(|a| a.lit.clone()).map(|l| l.truthy());
                let external_feature = feature.ends_with("feature_external_ges")
                    || feature.ends_with("feature_external_pes")
                    || feature.contains("external-general-entities")
                    || feature.contains("external-parameter-entities");
                let now = match (external_feature, on) {
                    (true, Some(v)) => v || *external,
                    (true, None) => true,
                    _ => *external,
                };
                env.vars.insert(
                    var.to_string(),
                    Val {
                        t: r.t,
                        lit: None,
                        shape: Shape::Parser(now),
                    },
                );
                Some(Val::lit(Lit::None))
            }
            _ => None,
        }
    }
}

// ---- helpers -----------------------------------------------------------------

/// Calls in a body that were not evaluated, not counting nested functions,
/// classes and lambdas (they are analysed separately or not run here).
fn unevaluated_calls(
    n: Node,
    evaluated: &std::collections::HashSet<usize>,
    out: &mut Vec<(usize, usize)>,
    depth: u32,
) {
    if depth > MAX_DEPTH {
        return;
    }
    for c in named_children(n) {
        match c.kind() {
            "function_definition" | "class_definition" | "decorated_definition" | "lambda" => {}
            "call" => {
                if !evaluated.contains(&c.start_byte()) {
                    out.push((c.start_byte(), c.end_byte()));
                }
                unevaluated_calls(c, evaluated, out, depth + 1);
            }
            _ => unevaluated_calls(c, evaluated, out, depth + 1),
        }
    }
}

/// Modules whose functions compute their result from their arguments only.
const PURE_MODULES: &[&str] = &[
    "base64.",
    "binascii.",
    "urllib.parse.",
    "urllib.request.url2pathname",
    "urllib.request.pathname2url",
    "codecs.encode",
    "codecs.decode",
    "json.loads",
    "html.unescape",
    "string.",
    "textwrap.",
    "re.sub",
    "re.split",
    "os.path.join",
    "os.path.normpath",
    "os.path.abspath",
    "os.path.dirname",
    "os.path.splitext",
    "posixpath.",
    "ntpath.",
    "zlib.",
    "unicodedata.",
];

/// Methods that store their arguments in the object they are called on.
const MUTATORS: &[&str] = &[
    "write",
    "writelines",
    "append",
    "appendleft",
    "extend",
    "extendleft",
    "insert",
    "add",
    "update",
    "put",
    "push",
];

/// A value for an imported name. The Flask request object carries user input.
fn module_val(path: String, line: u32) -> Val {
    path_val(path, Taint::default(), line)
}

/// The value of a dotted name: user input for the request's data, nothing
/// for its routing attributes, and the base's taint otherwise.
fn path_val(path: String, base: Taint, line: u32) -> Val {
    if path == "flask.request" {
        return Val::module(path, Taint::source("request", line));
    }
    if let Some(rest) = path.strip_prefix("flask.request.") {
        let attr = rest.split('.').next().unwrap_or("");
        let origin = match attr {
            "args" => Some("request.args"),
            "form" => Some("request.form"),
            "values" => Some("request.values"),
            "cookies" => Some("request.cookies"),
            "headers" => Some("request.headers"),
            "data" | "get_data" | "stream" | "input_stream" => Some("request.data"),
            "json" | "get_json" => Some("request.json"),
            "files" => Some("request.files"),
            "query_string" | "full_path" | "url" | "args_string" => Some("request.query_string"),
            "environ" | "host" | "referrer" | "user_agent" | "authorization" => {
                Some("request headers")
            }
            _ => None,
        };
        // The request's attributes are values (strings, dicts), not
        // modules: their methods are value methods.
        if let Some(o) = origin {
            return Val::taint(Taint::source(o, line));
        }
        if matches!(
            attr,
            "path"
                | "method"
                | "endpoint"
                | "blueprint"
                | "base_url"
                | "url_root"
                | "host_url"
                | "script_root"
                | "url_rule"
                | "is_json"
                | "is_secure"
                | "scheme"
                | "mimetype"
                | "content_length"
                | "remote_addr"
                | "view_args"
        ) {
            return Val::clean();
        }
        return Val::taint(base);
    }
    Val::module(path, base)
}

/// `/user/<name>` and `/<int:id>` declare the parameters name and id.
fn route_variables(s: &str) -> Vec<String> {
    let mut out = Vec::new();
    let mut rest = s;
    while let Some(i) = rest.find('<') {
        let after = &rest[i + 1..];
        let Some(j) = after.find('>') else { break };
        let inner = &after[..j];
        let name = inner.rsplit(':').next().unwrap_or(inner).trim();
        if !name.is_empty() {
            out.push(name.to_string());
        }
        rest = &after[j + 1..];
    }
    out
}

/// The taint that decides a command-execution sink: the whole command with a
/// shell; otherwise the program name, or the arguments when the program is a
/// shell or unknown.
fn command_taint(v: &Val, shell: Option<bool>) -> Taint {
    if shell == Some(true) {
        return v.t;
    }
    match &v.shape {
        Shape::Seq(items) if !items.is_empty() => {
            let program = &items[0];
            if program.t.src != 0 {
                return program.t;
            }
            let shells = [
                "sh",
                "bash",
                "zsh",
                "dash",
                "cmd",
                "cmd.exe",
                "powershell",
                "pwsh",
                "/bin/sh",
                "/bin/bash",
                "/usr/bin/bash",
            ];
            let is_shell = match program.lit_str() {
                Some(p) => shells.contains(&p),
                None => true,
            };
            if is_shell {
                items.iter().fold(Taint::default(), |a, i| a.or(i.t))
            } else {
                // A fixed program with arguments: no shell parses them.
                items
                    .iter()
                    .fold(Taint::default(), |a, i| a.or(i.t))
                    .sanitize(CMD)
            }
        }
        _ => {
            if v.lit.is_some() {
                Taint::default()
            } else {
                v.t
            }
        }
    }
}

fn binary(op: &str, a: &Val, b: &Val) -> Val {
    let t = a.t.or(b.t);
    let lit = match (op, &a.lit, &b.lit) {
        ("+", Some(Lit::Str(x)), Some(Lit::Str(y))) if x.len() + y.len() <= MAX_STR => {
            Some(Lit::Str(format!("{x}{y}")))
        }
        ("+", Some(Lit::Int(x)), Some(Lit::Int(y))) => x.checked_add(*y).map(Lit::Int),
        ("-", Some(Lit::Int(x)), Some(Lit::Int(y))) => x.checked_sub(*y).map(Lit::Int),
        ("*", Some(Lit::Int(x)), Some(Lit::Int(y))) => x.checked_mul(*y).map(Lit::Int),
        ("*", Some(Lit::Str(x)), Some(Lit::Int(y)))
            if *y >= 0 && x.len() * (*y as usize) <= MAX_STR =>
        {
            Some(Lit::Str(x.repeat(*y as usize)))
        }
        ("//", Some(Lit::Int(x)), Some(Lit::Int(y))) if *y != 0 => Some(Lit::Int(x.div_euclid(*y))),
        ("%", Some(Lit::Int(x)), Some(Lit::Int(y))) if *y != 0 => Some(Lit::Int(x.rem_euclid(*y))),
        ("**", Some(Lit::Int(x)), Some(Lit::Int(y))) if (0..=62).contains(y) => {
            x.checked_pow(*y as u32).map(Lit::Int)
        }
        _ => None,
    };
    // A path joined with anything is still a path.
    let shape = if op == "/" && (a.shape == Shape::FsPath || b.shape == Shape::FsPath) {
        Shape::FsPath
    } else {
        Shape::Opaque
    };
    let t = if op == "%" && a.lit_str().is_some() {
        // String formatting: the format and its arguments.
        a.t.or(b.t)
    } else {
        t
    };
    Val { t, lit, shape }
}

/// str methods: taint passes from the string and the arguments; constant
/// strings are folded for the common ones.
fn string_method(method: &str, r: &Val, args: &[Val]) -> Option<Val> {
    let t = args.iter().fold(r.t, |a, v| a.or(v.t));
    let s = r.lit_str();
    let a0 = args.first().and_then(|a| a.lit_str());
    let lit = match (method, s) {
        ("lower" | "casefold", Some(s)) => Some(Lit::Str(s.to_lowercase())),
        ("upper", Some(s)) => Some(Lit::Str(s.to_uppercase())),
        ("strip", Some(s)) if args.is_empty() => Some(Lit::Str(s.trim().to_string())),
        ("lstrip", Some(s)) if args.is_empty() => Some(Lit::Str(s.trim_start().to_string())),
        ("rstrip", Some(s)) if args.is_empty() => Some(Lit::Str(s.trim_end().to_string())),
        ("replace", Some(s)) => match (a0, args.get(1).and_then(|a| a.lit_str())) {
            (Some(x), Some(y)) if !x.is_empty() => Some(Lit::Str(s.replace(x, y))),
            _ => None,
        },
        ("startswith", Some(s)) => a0.map(|x| Lit::Bool(s.starts_with(x))),
        ("endswith", Some(s)) => a0.map(|x| Lit::Bool(s.ends_with(x))),
        ("find", Some(s)) => a0.map(|x| {
            Lit::Int(
                s.find(x)
                    .map(|i| s[..i].chars().count() as i64)
                    .unwrap_or(-1),
            )
        }),
        ("join", Some(sep)) => match args.first().map(|a| &a.shape) {
            Some(Shape::Seq(items)) if items.iter().all(|i| i.lit_str().is_some()) => {
                Some(Lit::Str(
                    items
                        .iter()
                        .filter_map(|i| i.lit_str())
                        .collect::<Vec<_>>()
                        .join(sep),
                ))
            }
            _ => None,
        },
        ("encode" | "decode", Some(s)) => Some(Lit::Str(s.to_string())),
        _ => None,
    };
    let known = matches!(
        method,
        "lower"
            | "casefold"
            | "upper"
            | "strip"
            | "lstrip"
            | "rstrip"
            | "replace"
            | "startswith"
            | "endswith"
            | "find"
            | "rfind"
            | "index"
            | "join"
            | "encode"
            | "decode"
            | "format"
            | "format_map"
            | "split"
            | "rsplit"
            | "splitlines"
            | "partition"
            | "rpartition"
            | "title"
            | "capitalize"
            | "zfill"
            | "center"
            | "ljust"
            | "rjust"
            | "expandtabs"
            | "removeprefix"
            | "removesuffix"
            | "translate"
            | "swapcase"
    );
    if !known {
        return None;
    }
    if matches!(
        method,
        "startswith" | "endswith" | "find" | "rfind" | "index"
    ) {
        return Some(match lit {
            Some(l) => Val::lit(l),
            None => Val::clean(),
        });
    }
    let mut v = Val {
        t,
        lit,
        shape: Shape::Opaque,
    };
    // Escaping quotes keeps a value inside a quoted XPath or SQL literal.
    if method == "replace" {
        if let Some(x) = a0 {
            let y = args.get(1).and_then(|a| a.lit_str()).unwrap_or("");
            if (x.contains('\'') && !y.contains('\'')) || (x.contains('"') && !y.contains('"')) {
                v = v.sanitized(XPATH);
            }
        }
    }
    Some(v)
}

fn index_of(len: usize, i: i64) -> Option<usize> {
    let at = if i < 0 { len as i64 + i } else { i };
    (at >= 0 && (at as usize) < len).then_some(at as usize)
}

/// Constant slice bounds, or None when one is not constant. Missing bounds
/// are None inside.
fn slice_bounds(parts: &[Option<Val>]) -> Option<(Option<i64>, Option<i64>)> {
    if parts.len() > 2 {
        // A step: only the default step is folded.
        match &parts[2] {
            None => {}
            Some(Val {
                lit: Some(Lit::Int(1)),
                ..
            }) => {}
            _ => return None,
        }
    }
    let bound = |p: Option<&Option<Val>>| -> Option<Option<i64>> {
        match p {
            None | Some(None) => Some(None),
            Some(Some(Val {
                lit: Some(Lit::Int(i)),
                ..
            })) => Some(Some(*i)),
            Some(Some(Val {
                lit: Some(Lit::None),
                ..
            })) => Some(None),
            _ => None,
        }
    };
    Some((bound(parts.first())?, bound(parts.get(1))?))
}

fn resolve_slice(len: usize, (from, to): (Option<i64>, Option<i64>)) -> (usize, usize) {
    let fix = |b: i64| -> usize {
        let v = if b < 0 { len as i64 + b } else { b };
        v.clamp(0, len as i64) as usize
    };
    let f = from.map(fix).unwrap_or(0);
    let t = to.map(fix).unwrap_or(len);
    (f, t.max(f))
}

/// Alternatives of a case pattern (`'a' | 'b'`).
fn pattern_alternatives(p: Node) -> Vec<Node> {
    let mut out = Vec::new();
    let mut cursor = p.walk();
    for c in p.children(&mut cursor) {
        match c.kind() {
            "union_pattern" => out.extend(pattern_alternatives(c)),
            "case_pattern" => out.extend(pattern_alternatives(c)),
            "|" => {}
            _ => out.push(c),
        }
    }
    out
}

fn literal(n: Node, src: &[u8]) -> Option<Lit> {
    let text = n.utf8_text(src).ok()?;
    match n.kind() {
        "integer" => {
            let t = text.replace('_', "");
            let v = if let Some(h) = t.strip_prefix("0x").or_else(|| t.strip_prefix("0X")) {
                i64::from_str_radix(h, 16).ok()
            } else if let Some(o) = t.strip_prefix("0o").or_else(|| t.strip_prefix("0O")) {
                i64::from_str_radix(o, 8).ok()
            } else if let Some(b) = t.strip_prefix("0b").or_else(|| t.strip_prefix("0B")) {
                i64::from_str_radix(b, 2).ok()
            } else {
                t.parse().ok()
            };
            v.map(Lit::Int)
        }
        "true" => Some(Lit::Bool(true)),
        "false" => Some(Lit::Bool(false)),
        "none" => Some(Lit::None),
        "string" => {
            let mut s = String::new();
            for c in named_children(n) {
                match c.kind() {
                    "string_content" => s.push_str(c.utf8_text(src).ok()?),
                    "escape_sequence" => s.push_str(&unescape(c.utf8_text(src).ok()?)),
                    "interpolation" => return None,
                    _ => {}
                }
            }
            Some(Lit::Str(s))
        }
        _ => None,
    }
}

/// Whether a node is a literal or a collection of literals.
fn literalish(n: Node) -> bool {
    match n.kind() {
        "string" => !named_children(n)
            .iter()
            .any(|c| c.kind() == "interpolation"),
        "integer" | "true" | "false" | "none" => true,
        "list" | "tuple" | "set" => named_children(n).into_iter().all(literalish),
        _ => false,
    }
}

fn unescape(s: &str) -> String {
    match s {
        "\\n" => "\n".into(),
        "\\t" => "\t".into(),
        "\\r" => "\r".into(),
        "\\\\" => "\\".into(),
        "\\'" => "'".into(),
        "\\\"" => "\"".into(),
        "\\0" => "\0".into(),
        _ => s.to_string(),
    }
}

fn message(rule: &str, sink: &str, t: Taint) -> String {
    let from = if t.line > 0 {
        format!("{} (line {})", t.origin, t.line)
    } else {
        t.origin.to_string()
    };
    match rule {
        "sql-injection" => format!("`{sink}` receives SQL built from user input from {from}. Use query parameters instead."),
        "command-injection" => format!("`{sink}` runs a command built from user input from {from}."),
        "code-injection" => format!("`{sink}` executes code built from user input from {from}."),
        "untrusted-deserialization" => format!("`{sink}` deserializes user input from {from}, which can run code."),
        "path-traversal" => format!("`{sink}` uses a file path built from user input from {from} without checking it stays inside a base directory."),
        "open-redirect" => format!("`{sink}` redirects to a URL from user input from {from} that is not checked against an allow-list."),
        "reflected-xss" => format!("The response contains user input from {from} that is not HTML-escaped."),
        "ldap-injection" => format!("`{sink}` runs an LDAP filter built from user input from {from} without escaping it."),
        "xpath-injection" => format!("`{sink}` evaluates an XPath expression built from user input from {from}."),
        "trust-boundary-violation" => format!("User input from {from} is stored in the session without validation."),
        "xml-external-entities" => format!("`{sink}` parses user input from {from} with external entities enabled."),
        _ => format!("`{sink}` receives user input from {from}."),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn run(code: &str) -> Outcome {
        let mut p = tree_sitter::Parser::new();
        p.set_language(&tree_sitter_python::LANGUAGE.into())
            .unwrap();
        let tree = p.parse(code, None).unwrap();
        analyze(tree.root_node(), code.as_bytes(), &|r, c| {
            format!("{r}:{c}")
        })
    }

    fn rules(code: &str) -> Vec<String> {
        let mut r: Vec<String> = run(code).findings.into_iter().map(|f| f.rule).collect();
        r.sort();
        r
    }

    const HEAD: &str = "from flask import request, make_response\nimport flask\n\n@app.route('/x', methods=['POST'])\ndef h():\n";

    fn handler(body: &str) -> String {
        let mut s = HEAD.to_string();
        for line in body.lines() {
            s.push_str("    ");
            s.push_str(line);
            s.push('\n');
        }
        s
    }

    #[test]
    fn source_to_sql_sink() {
        let code = handler("p = request.args.get('q')\nsql = f\"SELECT * FROM t WHERE n = '{p}'\"\ncur.execute(sql)\nreturn 'ok'");
        assert_eq!(rules(&code), vec!["sql-injection"]);
        let f = &run(&code).findings[0];
        assert!(f.message.contains("request.args (line 6)"), "{}", f.message);
    }

    #[test]
    fn constant_branch_and_parameterized_query_are_safe() {
        let code = handler("p = request.cookies.get('c', 'x')\nnum = 106\nbar = 'safe' if 7 * 18 + num > 200 else p\nsql = f\"SELECT * FROM t WHERE n = '{bar}'\"\ncur.execute(sql)\ncur.execute('SELECT 1 WHERE n = ?', (p,))\nreturn 'ok'");
        let out = run(&code);
        assert!(
            out.findings.is_empty(),
            "{:?}",
            out.findings.iter().map(|f| &f.message).collect::<Vec<_>>()
        );
        assert_eq!(out.suppress.len(), 2);
    }

    #[test]
    fn containers_with_constant_keys() {
        let code = handler(
            "p = request.form.get('a')\nlst = []\nlst.append('safe')\nlst.append(p)\nlst.append('moresafe')\nlst.pop(0)\nbar = lst[1]\nopen(bar)\nm = {}\nm['a'] = 'x'\nm['b'] = p\nopen(m['a'])\nconf = configparser.ConfigParser()\nconf.add_section('s')\nconf.set('s', 'a', 'v')\nconf.set('s', 'b', p)\neval(conf.get('s', 'b'))\nreturn 'ok'",
        );
        let code = code.replace("import flask\n", "import flask\nimport configparser\n");
        assert_eq!(rules(&code), vec!["code-injection"]);
    }

    #[test]
    fn match_on_constant_and_guard() {
        let code = handler(
            "p = request.headers.get('h')\npossible = 'ABC'\nguess = possible[1]\nmatch guess:\n    case 'A':\n        bar = p\n    case 'B':\n        bar = 'safe'\n    case _:\n        bar = p\nopen(bar)\nif \"'\" in p:\n    return 'no'\nnodes = root.xpath(f\"//u[@n='{p}']\")\nreturn 'ok'",
        );
        assert!(rules(&code).is_empty(), "{:?}", rules(&code));
    }

    #[test]
    fn reflected_xss_and_escaping() {
        let vuln = handler(
            "p = request.args.get('q')\nRESPONSE = ''\nRESPONSE += f'<p>{p}</p>'\nreturn RESPONSE",
        );
        assert_eq!(rules(&vuln), vec!["reflected-xss"]);
        let safe = handler("import html\np = request.args.get('q')\nRESPONSE = ''\nRESPONSE += f'<p>{html.escape(p)}</p>'\nreturn make_response((RESPONSE, {'X-Value': p}))");
        assert!(rules(&safe).is_empty(), "{:?}", rules(&safe));
    }

    #[test]
    fn commands_redirects_session_xxe() {
        let code = handler(
            "import subprocess, xml.sax, xml.sax.handler, xml.dom.minidom\np = request.args.get('q')\nsubprocess.run(f'echo {p}', shell=True)\nsubprocess.run(['ls', p])\nflask.session['k'] = p\nparser = xml.sax.make_parser()\nparser.setFeature(xml.sax.handler.feature_external_ges, True)\nxml.dom.minidom.parseString(p, parser)\nreturn flask.redirect(p)",
        );
        assert_eq!(
            rules(&code),
            vec![
                "command-injection",
                "open-redirect",
                "trust-boundary-violation",
                "xml-external-entities"
            ]
        );
    }

    #[test]
    fn parameters_are_unknown_not_tainted() {
        let out =
            run("def q(cur, name):\n    cur.execute(f\"SELECT * FROM t WHERE n = '{name}'\")\n");
        assert!(out.findings.is_empty());
        // Unknown origin: the syntactic rule decides.
        assert!(out.suppress.is_empty());
    }

    #[test]
    fn route_parameters_are_user_input() {
        let out = run("@app.route('/f/<path:name>')\ndef f(name):\n    return open(name).read()\n");
        assert_eq!(out.findings.len(), 1);
        assert_eq!(out.findings[0].rule, "path-traversal");
    }
}
