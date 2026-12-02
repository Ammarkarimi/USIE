# PyCG micro-benchmark (696 programs)

Benchmark: PyCG `a159b6d8ee83`, scored by edge precision (P) and recall (R) summed over all programs, as PyCG's evaluation does.
Inside: edges whose callee is defined in the program. All: also edges to builtins, the standard library and other packages, which USIE does not name as functions (it records them at package level), so its outside edges are all missed.

**Table 3.** Call edges.

| Tool | Edges kept | Finished | Inside P | Inside R | All P | All R |
|---|---|---|---|---|---|---|
| USIE | confirmed | 696 of 696 | 0.794 | 0.377 | 0.794 | 0.264 |
| USIE | confirmed + probable | 696 of 696 | 0.793 | 0.397 | 0.793 | 0.279 |
| USIE | all (+ inferred) | 696 of 696 | 0.803 | 0.444 | 0.803 | 0.312 |
| pycg (quoted) | all | 688 of 696 | - | - | 0.953 | 0.951 |
| pycg-2021 (quoted) | all | 688 of 696 | - | - | 0.881 | 0.595 |
| pyan3 (quoted) | all | 696 of 696 | - | - | 0.679 | 0.408 |
| jarvis (quoted) | all | 683 of 696 | - | - | 0.878 | 0.549 |

Quoted rows: PyCG's own comparison of the same benchmark (its evaluation/comparison/README.md at the pinned commit); it reports all edges only, over the programs each tool finishes.

USIE's time on all programs: 4.5 s, one engine run per program.

**Table A2.** USIE per category, inside edges, all confidence levels (TP / FP / FN).

| Category | TP | FP | FN | P | R |
|---|---|---|---|---|---|
| args | 26 | 2 | 35 | 0.929 | 0.426 |
| assignments | 5 | 24 | 30 | 0.172 | 0.143 |
| async | 38 | 2 | 10 | 0.950 | 0.792 |
| builtins | 19 | 2 | 47 | 0.905 | 0.288 |
| classes | 77 | 11 | 47 | 0.875 | 0.621 |
| closures | 13 | 6 | 20 | 0.684 | 0.394 |
| comprehensions | 4 | 5 | 22 | 0.444 | 0.154 |
| context_managers | 13 | 2 | 33 | 0.867 | 0.283 |
| control_flow | 33 | 23 | 14 | 0.589 | 0.702 |
| decorators | 16 | 13 | 52 | 0.552 | 0.235 |
| descriptors | 73 | 4 | 84 | 0.948 | 0.465 |
| dicts | 9 | 0 | 42 | 1.000 | 0.176 |
| direct_calls | 3 | 1 | 7 | 0.750 | 0.300 |
| dynamic | 11 | 5 | 35 | 0.688 | 0.239 |
| exceptions | 30 | 9 | 9 | 0.769 | 0.769 |
| external | 12 | 4 | 0 | 0.750 | 1.000 |
| functions | 19 | 5 | 11 | 0.792 | 0.633 |
| generators | 24 | 1 | 22 | 0.960 | 0.522 |
| imports | 56 | 4 | 5 | 0.933 | 0.918 |
| kwargs | 6 | 1 | 10 | 0.857 | 0.375 |
| lambdas | 5 | 13 | 25 | 0.278 | 0.167 |
| lists | 6 | 0 | 33 | 1.000 | 0.154 |
| match | 7 | 0 | 19 | 1.000 | 0.269 |
| metaclasses | 5 | 2 | 18 | 0.714 | 0.217 |
| mro | 25 | 5 | 26 | 0.833 | 0.490 |
| new_syntax | 14 | 3 | 9 | 0.824 | 0.609 |
| operators | 9 | 1 | 52 | 0.900 | 0.148 |
| returns | 13 | 3 | 11 | 0.812 | 0.542 |
| sets | 0 | 0 | 8 | 0.000 | 0.000 |
| stdlib | 26 | 3 | 32 | 0.897 | 0.448 |
| stdlib_classes | 20 | 3 | 21 | 0.870 | 0.488 |
| strings | 10 | 1 | 16 | 0.909 | 0.385 |
| tuples | 1 | 0 | 8 | 1.000 | 0.111 |
| type_hints | 40 | 6 | 22 | 0.870 | 0.645 |
