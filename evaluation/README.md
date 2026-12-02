# Evaluation

> Status: RQ1 to RQ4 are measured:
> [results/owasp-python/tables.md](results/owasp-python/tables.md) (OWASP
> Benchmark for Python) and
> [results/pycg-micro/tables.md](results/pycg-micro/tables.md) (PyCG
> micro-benchmark). CodeQL as a baseline is planned.

This directory measures USIE against public benchmarks so that the claims in
the README, and in any paper about USIE, rest on numbers that anyone can
reproduce. Every number in [results/](results/) is produced by
`evaluation/run.sh` from pinned inputs. No result is typed in by hand.

## Research questions

| | Question | Benchmark |
|---|---|---|
| RQ1 | How accurately does USIE find vulnerabilities in web application code, compared with established open-source static analysers? | OWASP Benchmark for Python |
| RQ2 | How much does data-flow (taint) analysis improve on USIE's syntactic rules? (ablation: the same engine with data-flow off and on) | OWASP Benchmark for Python |
| RQ3 | How precise and complete are the call relationships in USIE's knowledge graph, and does the confidence level separate right from wrong edges? | PyCG micro-benchmark |
| RQ4 | How long does analysis take? | Both |

## Benchmarks

The benchmarks are not copied into this repository: their licences differ
from USIE's and they are large. `fetch.sh` clones each one at the pinned
commit below.

| Benchmark | Pinned commit | Licence | Size | Ground truth |
|---|---|---|---|---|
| [OWASP Benchmark for Python](https://github.com/OWASP-Benchmark/BenchmarkPython) v0.1 | `f1291485808b66e20ddb6b01b10dc71b3df8c8ba` | GPL-3.0 | 1,230 test cases, 14 vulnerability categories | `expectedresults-0.1.csv`: for each test case, its category, its CWE and whether it is really vulnerable |
| [PyCG micro-benchmark](https://github.com/vitsalis/PyCG/tree/main/evaluation/micro-benchmark) | `a159b6d8ee83542bef260c18472f47ff386268e4` | Apache-2.0 | 696 programs, 34 categories | A hand-written call graph per program, checked against the calls Python makes when it runs |
| [OWASP Benchmark for Java](https://github.com/OWASP-Benchmark/BenchmarkJava) v1.2 (planned) | `cf1a3e951c25e07dee587d5d6f5474f22f81928c` | GPL-2.0 | 2,740 test cases, 11 categories | `expectedresults-1.2.csv` |

Why these:

- **OWASP Benchmark** is the most widely used benchmark for static
  application security testing. Each test case is a small web request
  handler that is either vulnerable or deliberately safe: about 60% of the
  Python cases are safe and are built to trap tools that match patterns
  without following data (a value replaced by a constant in a branch whose
  condition is always true, a parameterised query, a sanitiser, a container
  read with a different key). That makes it the right benchmark for RQ2.
  The Java version (v1.2) appears in most published comparisons; the Python
  version (v0.1) matches the language USIE's data-flow analysis covers
  first. The Java version is planned once the analysis covers Java.
- **PyCG micro-benchmark** is the standard benchmark for Python call graphs.
  It started with the PyCG paper (Salis et al., ICSE 2021) and is used by
  later call-graph work (for example JARVIS). Each program isolates one
  language feature, so a failure names the feature that is not handled.

## Tools compared

| Tool | What runs | Why |
|---|---|---|
| USIE, rules before this work | `usie scan` built from commit `a1bd0f9` | USIE before the data-flow work (the first version whose rules carry CWEs) |
| USIE, syntactic rules | `usie scan --no-dataflow` | The current engine with data-flow off: it adds two pattern rules (pseudorandom numbers, cookies without `secure`) written with the data-flow work |
| USIE, data-flow | `usie scan` | The system under evaluation |
| Bandit | `bandit -f json`, default rules, pinned version | The standard open-source security linter for Python; the benchmark ships a script for it |
| Semgrep Community Edition | `semgrep --config p/default --sarif`, pinned version, with a snapshot of the registry ruleset whose SHA-256 is recorded | A widely used open-source analyser with taint rules for Flask. Five registry rulesets were tried (`p/default`, `p/python`, `p/security-audit`, `p/owasp-top-ten`, `p/flask`); Table 1 uses the one with the highest score and Table A1 lists all five |
| CodeQL (planned) | `codeql database analyze ... python-security-extended` | The strongest freely available analyser for open source and research use. Not run yet: its download needs approval in this environment |

Every run records the tool's version in its result file.

## Metrics

### OWASP Benchmark (RQ1, RQ2)

The official OWASP scoring is used:

- A tool **reports** a test case when it raises at least one finding in that
  test case's file whose CWE equals the test case's CWE. Findings in shared
  helper files are not counted.
- From the expected results: **TP** (vulnerable, reported), **FN**
  (vulnerable, not reported), **FP** (safe, reported), **TN** (safe, not
  reported).
- Per category: **TPR** = TP / (TP + FN), **FPR** = FP / (FP + TN) and the
  **Benchmark score** = TPR − FPR (Youden's J). A tool that guesses at random
  scores 0; a perfect tool scores 100%.
- The **overall** TPR, FPR and score are the unweighted averages over the
  categories, as in the official scorecards, so a large category cannot hide
  a weak one.
- Precision and F1 over all test cases are reported as well, because many
  papers use them.

Every tool is scored by the official OWASP
[BenchmarkUtils](https://github.com/OWASP-Benchmark/BenchmarkUtils)
scorecard generator (commit `95344dde3531e073adc36030dc530b5e1fa034f6`),
with its own readers for Bandit and Semgrep and a SARIF reader for USIE
([owasp/UsieReader.java](owasp/UsieReader.java)) of the same kind as its
CodeQL and Semgrep readers. [owasp/tables.py](owasp/tables.py) reads the
scorer's per-test-case output to compute the split results and write the
tables; its averages equal the official scorecards' (checked on the first
run: USIE 32.42 / 16.67 / 15.75, Bandit 25.00 / 15.67 / 9.33).

### PyCG micro-benchmark (RQ3)

USIE's knowledge graph is converted to PyCG's call graph format and scored
by edge **precision** (the share of USIE's edges that are in the ground
truth) and **recall** (the share of the ground truth's edges that USIE
finds), counted over the edges of all programs and per category. Each USIE
edge carries a confidence level, so the scores are given three times: with
confirmed edges only, with confirmed and probable edges, and with all edges
(including inferred). If the levels mean what they say, precision falls and
recall rises from the first to the third.

Results of other tools on the same benchmark version (PyCG, PyCG 2021,
pyan3, JARVIS) are quoted from the PyCG repository's comparison at the
pinned commit, with its own scorer.

### Time (RQ4)

Wall-clock time of each tool on each benchmark, on the same machine, with
the machine described next to the table.

## Protocol

The data-flow analysis is developed while looking at benchmark test cases,
which risks fitting the analysis to the benchmark rather than to real code.
To measure that risk:

- The OWASP test cases are split once, before any data-flow work, into a
  **development** half and a **test** half, stratified by category and by
  expected result: within each group of test cases with the same category
  and expected result, the cases are ordered by
  `SHA-256("usie-split-v1:" + test case name)` and the first half (rounded
  up) is the development half.
  `owasp/split.py` computes it; the split is fixed and never changed.
  `owasp/dev.py` lists the development cases a configuration gets wrong
  and prints nothing about test cases.
- Only development cases are read, debugged or used to choose sources,
  sinks and sanitisers. Test cases are scored only by the harness.
- Results are reported for both halves and for the whole benchmark. A large
  gap between the halves would mean over-fitting.
- Sources, sinks and sanitisers are those of the libraries (Flask,
  `subprocess`, `sqlite3`, `lxml`, ...), never names that only the
  benchmark uses. Exceptions are listed in the results.

## Final tables

`run.sh` writes Tables 1, 2, 4 and A1 for the OWASP Benchmark to
[results/owasp-python/tables.md](results/owasp-python/tables.md) (and Table 1
as LaTeX in `table1.tex`):

- **Table 1.** Per category (with its CWE and the number of vulnerable and
  safe test cases): TPR / FPR / score of every tool, then the average row
  (the Benchmark score) and precision / F1 both as category averages (as in
  the official scorecards) and pooled over all test cases.
- **Table 2.** The Benchmark score of every tool on the development half,
  the test half and all test cases.
- **Table 4.** Wall-clock time of every tool on the whole benchmark.
- **Table A1.** Semgrep with each registry ruleset tried.

`run.sh` also writes Table 3 (and Table A2, per category) for the PyCG
micro-benchmark to
[results/pycg-micro/tables.md](results/pycg-micro/tables.md), with USIE's
converted edges in `usie-edges.json`.
[pycg/callgraph](pycg/callgraph/main.go) runs the engine on each program
and names its `CALLS` and `INSTANTIATES` edges in the benchmark's scheme:
modules by dotted path, functions by qualified name, a call of a class as a
call of its `__init__` when the program defines one, calls in a class body
as calls of the enclosing scope, and a name USIE numbers because it is
defined again (`handler~2`) as the one name. Edges to external packages
have no function name and are counted, not converted. An edge whose callee
is a variable keeps the variable's name, so it counts as wrong.
[pycg/score.py](pycg/score.py) scores the edges as PyCG's evaluation does,
at each confidence level, inside the program and overall. The rows of the
other tools are quoted from PyCG's comparison at the pinned commit, which
reports all edges only.

## Threats to validity

- **Over-fitting.** The data-flow analysis scores 97.1 on the development
  half and 91.2 on the test half (Table 2): part of its score on the
  development half comes from fitting the cases that were inspected.
- **Recall by construction.** Calls the analysis does not model pass taint
  from their arguments to their result. On the benchmark this finds every
  vulnerable case; on real code the same choice reports flows through
  functions that do not actually return their input.
- **Call graphs.** On the PyCG micro-benchmark USIE finds fewer than half
  of the calls inside the programs. It resolves names, not values: imports
  (recall 0.92), exceptions and async code do well, while calls through
  assigned variables, containers, lambdas, decorators and operators (recall
  0.14 to 0.24, Table A2) are missed or attributed to the variable. Its precision barely changes across
  confidence levels, so the levels do not separate right from wrong edges
  on this benchmark. The ground truth holds the calls Python makes when the
  program runs; a static tool also reports calls in branches that never run.
- **Single file.** Data flow is not followed across files. Every remaining
  false positive in the development half comes from a helper in another
  module that returns a constant.

- **Synthetic code.** Both benchmarks are small programs written to test
  tools. Real applications mix features and cross many files; the results
  do not show how USIE does on them. A case study on a real application is
  reported separately.
- **Tuning.** The protocol above limits, but cannot remove, the effect of
  developing on the benchmark.
- **Mapping.** Scores depend on mapping each tool's rules to CWEs. The
  official scorer's mappings are used for Bandit and Semgrep; USIE's
  mapping is the CWE list of each rule in its catalog.
- **Rulesets.** Semgrep's score depends on the ruleset chosen; the pinned
  ruleset and version are recorded with the results.

## Reproducing

```sh
evaluation/fetch.sh         # clone the benchmarks at the pinned commits
evaluation/run.sh           # run every tool and score them (about 3 minutes)
```

`run.sh` installs the pinned tools in `evaluation/.work`, builds USIE and
the official scorer, and writes `results/owasp-python/`: `tables.md`,
`table1.tex`, `summary.json`, `meta.json` (versions, commits, times, machine)
and the official per-test-case results of every tool in `per-test/`.
