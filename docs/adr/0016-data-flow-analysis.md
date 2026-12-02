# 0016 — Intra-file taint analysis with constant propagation, starting with Python

Status: accepted

## Context

The security rules of ADR 0013 match the shape of one call: `execute` with a
string built by formatting, `pickle.loads` with any argument. They cannot see
where a value comes from, so they report safe code whose input is a constant
or a sanitised value, and they cannot report flows whose sink looks harmless
(`open(path)` where `path` came from a request). The rule descriptions say so,
and users see it: the OWASP Benchmark for Python is built from exactly these
traps (about 60% of its cases are safe code written to look vulnerable).

## Decision

- **A taint analysis runs in the engine**, in the same per-file pass as the
  rules (ADR 0006, 0013), for Python first. It is an abstract interpretation
  of each function's statements in order: flow-sensitive, merging the states
  of branches, iterating loops to a fixed point with a small bound.
- **Abstract values** carry what is known about a value:
  - a constant (string, integer, boolean, None), so conditions such as
    `7 * 18 + num > 200` and `'should' in bar` are evaluated and the branch
    that cannot run is skipped;
  - the **origins** of the value: user input (a source), a parameter of the
    function, or a value the analysis cannot see (an unknown call, a global);
  - the sinks it was **sanitised** for (HTML escaping helps against
    cross-site scripting, not against SQL injection);
  - for lists, tuples, dictionaries and `configparser` objects, the values
    stored under constant indexes and keys, so `conf.set(s, "b", param)` then
    `conf.get(s, "a")` is not tainted.
- **Functions defined in the same file get summaries**: which parameters
  reach the return value, and which parameters reach a sink. Calls inside the
  file use them; calls to unknown code pass taint from their arguments to
  their result.
- **Three outcomes at a sink**, so the analysis never hides what it cannot
  see:
  - the value carries user input not sanitised for this sink: a
    *vulnerability* finding naming the source line and the sink;
  - the value is built only from constants and sanitised values: the
    syntactic rule for that sink is not reported;
  - otherwise (a parameter, an unknown call): the syntactic rule reports as
    before, as code to review.
- **Sources, sinks and sanitisers are library APIs** (Flask's `request`,
  `subprocess`, `sqlite3`, `lxml`, `yaml`, `html.escape`, ...), listed in one
  table in the engine and in the rule catalog, never names that only a
  benchmark uses.
- **New rules** cover what the syntactic rules did not: path traversal, open
  redirect, cross-site scripting, LDAP and XPath injection, trust boundary
  violations, code injection from user input, weak random numbers, cookies
  without the `secure` flag and XML parsers with external entities. Every
  rule in the catalog now carries its CWE numbers.
- **Data-flow can be switched off** (`usie-engine parse --no-dataflow`,
  `usie scan --no-dataflow`) so its effect can be measured (evaluation
  RQ2). The rule-set version changes, so cached analyses are re-checked.

## Consequences

- Fewer false positives on code that only looks dangerous, and findings for
  flows that the syntactic rules could not see. The improvement is measured
  on the OWASP Benchmark with a development/test split
  ([evaluation](../../evaluation/README.md)).
- Flows across files are not followed yet: a value that passes through a
  function in another module is "unknown", so the syntactic rule decides.
  Project-wide summaries during resolution are the next step.
- Python only at first. Java follows the same design for the OWASP Benchmark
  for Java.
- The analysis is not sound: reflection, `getattr` with computed names,
  aliasing through objects and dynamic imports are not modelled. Findings
  remain statements about code shape and data flow, not proof of
  exploitability.
