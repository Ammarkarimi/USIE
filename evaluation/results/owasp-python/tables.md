# OWASP Benchmark for Python v0.1

Scored with the official OWASP scorecard generator (BenchmarkUtils `95344dde3531`).
Each cell is TPR / FPR / score in %. The average row is the Benchmark score: the unweighted mean over categories.

**Table 1.** All test cases.

| Category | CWE | Vulnerable / safe | Bandit 1.9.4 | Semgrep CE 1.187.0 (p/default) | USIE, rules before this work | USIE, syntactic rules | USIE, data-flow |
|---|---|---|---|---|---|---|---|
| Code injection | 94 | 20 / 33 | 0.0 / 0.0 / **0.0** | 0.0 / 0.0 / **0.0** | 100.0 / 100.0 / **0.0** | 100.0 / 100.0 / **0.0** | 100.0 / 18.2 / **81.8** |
| Command injection | 78 | 13 / 7 | 100.0 / 100.0 / **0.0** | 53.8 / 100.0 / **-46.2** | 53.8 / 100.0 / **-46.2** | 53.8 / 100.0 / **-46.2** | 100.0 / 14.3 / **85.7** |
| Cross-site scripting | 79 | 31 / 58 | 0.0 / 0.0 / **0.0** | 0.0 / 27.6 / **-27.6** | 0.0 / 0.0 / **0.0** | 0.0 / 0.0 / **0.0** | 100.0 / 5.2 / **94.8** |
| Insecure cookie | 614 | 24 / 15 | 0.0 / 0.0 / **0.0** | 100.0 / 100.0 / **0.0** | 0.0 / 0.0 / **0.0** | 100.0 / 0.0 / **100.0** | 100.0 / 0.0 / **100.0** |
| Insecure deserialization | 502 | 18 / 36 | 72.2 / 19.4 / **52.8** | 100.0 / 33.3 / **66.7** | 100.0 / 33.3 / **66.7** | 100.0 / 33.3 / **66.7** | 100.0 / 5.6 / **94.4** |
| LDAP injection | 90 | 16 / 13 | 0.0 / 0.0 / **0.0** | 0.0 / 0.0 / **0.0** | 0.0 / 0.0 / **0.0** | 0.0 / 0.0 / **0.0** | 100.0 / 15.4 / **84.6** |
| Open redirect | 601 | 13 / 21 | 0.0 / 0.0 / **0.0** | 7.7 / 4.8 / **2.9** | 0.0 / 0.0 / **0.0** | 0.0 / 0.0 / **0.0** | 100.0 / 4.8 / **95.2** |
| Path traversal | 22 | 65 / 103 | 0.0 / 0.0 / **0.0** | 3.1 / 1.9 / **1.1** | 0.0 / 0.0 / **0.0** | 0.0 / 0.0 / **0.0** | 100.0 / 3.9 / **96.1** |
| SQL injection | 89 | 5 / 11 | 100.0 / 100.0 / **0.0** | 100.0 / 0.0 / **100.0** | 100.0 / 0.0 / **100.0** | 100.0 / 0.0 / **100.0** | 100.0 / 0.0 / **100.0** |
| Trust boundary violation | 501 | 18 / 19 | 0.0 / 0.0 / **0.0** | 0.0 / 0.0 / **0.0** | 0.0 / 0.0 / **0.0** | 0.0 / 0.0 / **0.0** | 100.0 / 10.5 / **89.5** |
| Weak hashing | 328 | 71 / 80 | 0.0 / 0.0 / **0.0** | 0.0 / 0.0 / **0.0** | 100.0 / 0.0 / **100.0** | 100.0 / 0.0 / **100.0** | 100.0 / 0.0 / **100.0** |
| Weak randomness | 330 | 99 / 227 | 77.8 / 0.0 / **77.8** | 0.0 / 0.0 / **0.0** | 0.0 / 0.0 / **0.0** | 100.0 / 0.0 / **100.0** | 100.0 / 0.0 / **100.0** |
| XML external entities | 611 | 8 / 20 | 0.0 / 0.0 / **0.0** | 0.0 / 0.0 / **0.0** | 0.0 / 0.0 / **0.0** | 0.0 / 0.0 / **0.0** | 100.0 / 0.0 / **100.0** |
| XPath injection | 643 | 51 / 135 | 0.0 / 0.0 / **0.0** | 0.0 / 0.0 / **0.0** | 0.0 / 0.0 / **0.0** | 0.0 / 0.0 / **0.0** | 100.0 / 0.7 / **99.3** |
| **Average (Benchmark score)** | | 452 / 778 | 25.0 / 15.7 / **9.3** | 26.0 / 19.1 / **6.9** | 32.4 / 16.7 / **15.8** | 46.7 / 16.7 / **30.0** | 100.0 / 5.6 / **94.4** |
| Precision / F1 (category average, as in the official scorecards) | | | 18.7 / 20.2 | 26.5 / 23.0 | 24.8 / 27.3 | 39.1 / 41.5 | 93.9 / 96.8 |
| Precision / F1 (pooled over all test cases) | | | 81.2 / 36.9 | 51.8 / 20.3 | 69.9 / 38.7 | 82.4 / 65.2 | 95.4 / 97.6 |

**Table 2.** Development and test halves (Benchmark score, %). Only development cases were inspected while building USIE's data-flow analysis.

| Tool | Development | Test | All |
|---|---|---|---|
| Bandit 1.9.4 | 10.6 | 8.1 | 9.3 |
| Semgrep CE 1.187.0 (p/default) | 5.1 | 8.9 | 6.9 |
| USIE, rules before this work | 14.3 | 17.5 | 15.8 |
| USIE, syntactic rules | 28.6 | 31.7 | 30.0 |
| USIE, data-flow | 97.1 | 91.2 | 94.4 |

Test cases: all 1230, dev 624, test 606

**Table A1.** Semgrep CE with each registry ruleset tried (all test cases, %). Table 1 uses the ruleset with the highest score.

| Configuration | Rules | TPR | FPR | Score |
|---|---|---|---|---|
| p/default | 1073 | 26.0 | 19.1 | 6.9 |
| p/python | 151 | 7.6 | 8.5 | -0.8 |
| p/security-audit | 225 | 25.8 | 24.1 | 1.7 |
| p/owasp-top-ten | 559 | 7.6 | 8.5 | -0.8 |
| p/flask | 18 | 1.1 | 0.0 | 1.1 |

**Table 4.** Analysis time on the whole benchmark (wall clock, seconds).

| Tool | Time |
|---|---|
| Bandit 1.9.4 | 3.3 |
| Semgrep CE 1.187.0 (p/default) | 30.7 |
| USIE, rules before this work | 5.5 |
| USIE, syntactic rules | 3.7 |
| USIE, data-flow | 3.6 |

Machine: 4 x Intel(R) Xeon(R) Processor @ 2.10GHz, 15 GiB RAM, Linux 6.18.44-fc-v1098.
