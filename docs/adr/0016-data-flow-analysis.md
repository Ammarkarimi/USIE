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
- **Calls the analysis does not model pass taint through**: the result of
  an unknown function or method carries the taint of its arguments and its
  receiver, and is "unknown" when none of them carries user input. Pure
  library functions (base64, urllib.parse, json, ...) are not unknown.
  Methods that store their arguments (`write`, `append`, `add`, ...) taint
  the object they are called on. Functions defined in the same file are
  analysed on their own but not summarised yet, so calls to them are treated
  the same way.
- **Unreachable code is not reported**: a sink call the analysis never
  reaches (behind a constant condition, after a return) does not get the
  syntactic finding it replaces.
- **Three outcomes at a sink**, so the analysis never hides what it cannot
  see:
  - the value carries user input not sanitised for this sink: a
    *vulnerability* finding naming the source line and the sink;
  - the value is built only from constants and sanitised values: the
    syntactic rule for that sink is not reported;
  - otherwise (a parameter, an unknown call): the syntactic rule reports as
    before, as code to review.
- **Sources, sinks and sanitisers are library APIs** (Flask's `request`,
  `subprocess`, `sqlite3`, `lxml`, `yaml`, `html.escape`, ...), listed in the
  engine and described in the rule catalog, never names that only a
  benchmark uses. The Flask request object itself counts as user input when
  it is passed to other code; its routing attributes (`request.path`,
  `request.method`, ...) do not, since the matched route fixes them. A
  function whose name contains "escape" and "html" (or "xml") is taken as an
  HTML escaper. An early return guarded by a content check of a value (a
  membership test against a string or a list of constants, an equality with
  a constant, `startswith`, `isalnum`, a regular expression match) validates
  that value and the values it was computed from for what follows.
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
  flows that the syntactic rules could not see. On the OWASP Benchmark for
  Python the Benchmark score goes from 15.8 (the rules before this work) and
  30.0 (with the two new pattern rules, data-flow off) to 94.4, with 97.1 on
  the development half used to build the analysis and 91.2 on the test half
  it was never tuned on ([results](../../evaluation/results/owasp-python/tables.md),
  [protocol](../../evaluation/README.md)). It adds about 12% to the time of a
  scan.
- Flows across files are not followed yet: a value that passes through a
  function in another module keeps the taint of its arguments, so a helper
  that returns a constant (`get_safe_value(request)`) is still reported.
  All 8 false positives left in the benchmark's development half are of
  this kind (the test half was not inspected).
  Function summaries, first within a file and then project-wide during
  resolution, are the next step.
- Python only at first. Java follows the same design for the OWASP Benchmark
  for Java.
- The analysis is not sound: reflection, `getattr` with computed names,
  aliasing through objects and dynamic imports are not modelled. Findings
  remain statements about code shape and data flow, not proof of
  exploitability.
