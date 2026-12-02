"""The fixed development/test split of the OWASP Benchmark test cases.

Within each group of test cases with the same category and the same expected
result, the cases are ordered by SHA-256("usie-split-v1:" + name) and the
first half (rounded up) is the development split. The split is stratified,
deterministic and independent of any tool's results.

    python3 split.py expectedresults.csv    # prints name,category,real,split
"""
import csv
import hashlib
import sys
from collections import defaultdict

SALT = "usie-split-v1:"


def read_expected(path):
    """Returns {test name: (category, cwe, real)} from an expectedresults CSV."""
    out = {}
    with open(path, newline="") as fh:
        for row in csv.reader(fh):
            if not row or row[0].lstrip().startswith("#"):
                continue
            name, category, real, cwe = (c.strip() for c in row[:4])
            out[name] = (category, int(cwe), real == "true")
    return out


def split(expected):
    """Returns {test name: "dev" or "test"}."""
    groups = defaultdict(list)
    for name, (category, _, real) in expected.items():
        groups[(category, real)].append(name)
    out = {}
    for names in groups.values():
        names.sort(key=lambda n: hashlib.sha256((SALT + n).encode()).hexdigest())
        cut = (len(names) + 1) // 2
        for i, name in enumerate(names):
            out[name] = "dev" if i < cut else "test"
    return out


if __name__ == "__main__":
    exp = read_expected(sys.argv[1])
    halves = split(exp)
    w = csv.writer(sys.stdout)
    w.writerow(["name", "category", "real", "split"])
    for name in sorted(exp):
        w.writerow([name, exp[name][0], str(exp[name][2]).lower(), halves[name]])
