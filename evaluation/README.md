# Evaluation

> Status: plan. The harness (`fetch.sh`, `run.sh`, the scorers) and the
> results are being added; until then the tables below are empty.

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
| USIE, syntactic rules | `usie scan --no-dataflow` | The ablation baseline: USIE before data-flow analysis |
| USIE, with data-flow | `usie scan` | The system under evaluation |
| Bandit | `bandit -f json`, default rules, pinned version | The standard open-source security linter for Python; the benchmark ships a script for it |
| Semgrep Community Edition | `semgrep --config p/python --sarif`, pinned version | A widely used open-source analyser with taint rules for Flask |
| CodeQL (planned) | `codeql database analyze ... python-security-extended` | The strongest freely available analyser for open source and research use |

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

Two scorers compute these numbers and must agree:

1. [owasp/score.py](owasp/score.py), which also reports the development and
   test splits and writes the tables below;
2. the official OWASP
   [BenchmarkUtils](https://github.com/OWASP-Benchmark/BenchmarkUtils)
   scorecard generator (commit `95344dde3531e073adc36030dc530b5e1fa034f6`),
   with a SARIF reader for USIE of the same kind as its CodeQL and Semgrep
   readers. Bandit and Semgrep results are scored by its own readers.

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
  expected result. A test case belongs to the development half when the
  first byte of `SHA-256("usie-split-v1:" + test case name)` is even.
  `owasp/split.py` computes it; the split is fixed and never changed.
- Only development cases are read, debugged or used to choose sources,
  sinks and sanitisers. Test cases are scored only by the harness.
- Results are reported for both halves and for the whole benchmark. A large
  gap between the halves would mean over-fitting.
- Sources, sinks and sanitisers are those of the libraries (Flask,
  `subprocess`, `sqlite3`, `lxml`, ...), never names that only the
  benchmark uses. Exceptions are listed in the results.

## Final tables

These are the layouts the harness fills in. Values marked "—" are not yet
measured.

**Table 1.** OWASP Benchmark for Python v0.1, all 1,230 test cases.
TPR / FPR / score in %.

| Category | CWE | Vulnerable / safe | Bandit | Semgrep CE | USIE, syntactic rules | USIE, data-flow |
|---|---|---|---|---|---|---|
| Command injection | 78 | 13 / 7 | — | — | — | — |
| Code injection | 94 | 20 / 33 | — | — | — | — |
| Insecure deserialization | 502 | 18 / 36 | — | — | — | — |
| Weak hashing | 328 | 71 / 80 | — | — | — | — |
| LDAP injection | 90 | 16 / 13 | — | — | — | — |
| Path traversal | 22 | 65 / 103 | — | — | — | — |
| Open redirect | 601 | 13 / 21 | — | — | — | — |
| Insecure cookie | 614 | 24 / 15 | — | — | — | — |
| SQL injection | 89 | 5 / 11 | — | — | — | — |
| Trust boundary violation | 501 | 18 / 19 | — | — | — | — |
| Weak randomness | 330 | 99 / 227 | — | — | — | — |
| XPath injection | 643 | 51 / 135 | — | — | — | — |
| Cross-site scripting | 79 | 31 / 58 | — | — | — | — |
| XML external entities | 611 | 8 / 20 | — | — | — | — |
| **Average (Benchmark score)** | | 472 / 758 | — | — | — | — |
| Precision / F1 | | | — | — | — | — |

**Table 2.** Over-fitting check: the data-flow analysis on each half.

| Split | Test cases | TPR | FPR | Score |
|---|---|---|---|---|
| Development | — | — | — | — |
| Test (never inspected) | — | — | — | — |
| All | 1,230 | — | — | — |

**Table 3.** Call relationships on the PyCG micro-benchmark (696 programs).

| Tool | Edges kept | Precision | Recall |
|---|---|---|---|
| USIE | confirmed | — | — |
| USIE | confirmed + probable | — | — |
| USIE | all (+ inferred) | — | — |
| PyCG (quoted) | all | — | — |
| PyCG 2021 (quoted) | all | — | — |
| pyan3 (quoted) | all | — | — |
| JARVIS (quoted) | all | — | — |

A per-category version of Table 3 goes in the appendix.

**Table 4.** Analysis time.

| Tool | OWASP Benchmark for Python | PyCG micro-benchmark |
|---|---|---|
| Bandit | — | n/a |
| Semgrep CE | — | n/a |
| USIE | — | — |

## Threats to validity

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
evaluation/run.sh           # run every tool and score them
```

Results land in `evaluation/results/`, with the tables in
`results/tables.md` and `results/tables.tex`.
