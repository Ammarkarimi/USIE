"""Builds the OWASP Benchmark result tables from the official scorer's output.

The official OWASP scorecard generator (BenchmarkUtils) writes, for every
tool, a CSV with one row per test case: its category, CWE, whether it is
really vulnerable and whether the tool reported it. This script reads those
rows and computes, per tool, per category and per split (all, development,
test): TP, FN, FP, TN, TPR, FPR and the Benchmark score (TPR - FPR); the
overall values are unweighted averages over categories, as in the official
scorecards. Precision and F1 are pooled over all test cases.

    python3 tables.py --expected expectedresults-0.1.csv --scorecards DIR \
        --tool "Bandit=Bandit 1.9.4" ... --out results/owasp-python
"""
import argparse
import csv
import glob
import json
import os
import re

from split import read_expected, split

CATEGORIES = {
    # key: (display name, CWE)
    "cmdi": ("Command injection", 78),
    "codeinj": ("Code injection", 94),
    "crypto": ("Weak encryption", 327),
    "deserialization": ("Insecure deserialization", 502),
    "hash": ("Weak hashing", 328),
    "ldapi": ("LDAP injection", 90),
    "pathtraver": ("Path traversal", 22),
    "redirect": ("Open redirect", 601),
    "securecookie": ("Insecure cookie", 614),
    "sqli": ("SQL injection", 89),
    "trustbound": ("Trust boundary violation", 501),
    "weakrand": ("Weak randomness", 330),
    "xpathi": ("XPath injection", 643),
    "xss": ("Cross-site scripting", 79),
    "xxe": ("XML external entities", 611),
}
SPLITS = ("all", "dev", "test")


def read_scorecard(path):
    """Returns {test name: identified (bool)} from an official scorecard CSV."""
    out = {}
    with open(path, newline="") as fh:
        for row in csv.reader(fh):
            if not row or row[0].lstrip().startswith("#"):
                continue
            out[row[0].strip()] = row[4].strip() == "true"
    return out


def ratio(a, b):
    return a / b if b else 0.0


def score(expected, identified, halves):
    """Metrics of one tool: {split: {"categories": {...}, "average": {...}, "pooled": {...}}}."""
    result = {}
    for part in SPLITS:
        counts = {}
        for name, (category, _, real) in expected.items():
            if part != "all" and halves[name] != part:
                continue
            c = counts.setdefault(category, {"tp": 0, "fn": 0, "fp": 0, "tn": 0})
            hit = identified.get(name, False)
            key = ("tp" if hit else "fn") if real else ("fp" if hit else "tn")
            c[key] += 1
        cats = {}
        for category, c in sorted(counts.items()):
            tpr = ratio(c["tp"], c["tp"] + c["fn"])
            fpr = ratio(c["fp"], c["fp"] + c["tn"])
            cats[category] = dict(c, tpr=tpr, fpr=fpr, score=tpr - fpr)
        for v in cats.values():
            v["precision"] = ratio(v["tp"], v["tp"] + v["fp"])
            v["f1"] = ratio(2 * v["precision"] * v["tpr"], v["precision"] + v["tpr"])
        n = len(cats)
        average = {k: sum(v[k] for v in cats.values()) / n for k in ("tpr", "fpr", "score", "precision", "f1")} if n else {}
        tp = sum(v["tp"] for v in cats.values())
        fp = sum(v["fp"] for v in cats.values())
        fn = sum(v["fn"] for v in cats.values())
        precision = ratio(tp, tp + fp)
        recall = ratio(tp, tp + fn)
        f1 = ratio(2 * precision * recall, precision + recall)
        cases = sum(v["tp"] + v["fp"] + v["fn"] + v["tn"] for v in cats.values())
        result[part] = {"cases": cases, "categories": cats, "average": average,
                        "pooled": {"tp": tp, "fp": fp, "fn": fn, "precision": precision, "recall": recall, "f1": f1}}
    return result


def pct(x):
    return f"{100 * x:.1f}"


def markdown(expected, tools, results, meta, extras=()):
    order = [t for t, _ in tools]
    labels = dict(tools)
    lines = [f"# OWASP Benchmark for Python {meta['benchmark_version']}", "",
             f"Scored with the official OWASP scorecard generator (BenchmarkUtils `{meta['scorer_commit'][:12]}`).",
             "Each cell is TPR / FPR / score in %. The average row is the Benchmark score: the unweighted mean over categories.",
             ""]
    totals = {}
    for _, (category, _, real) in expected.items():
        t = totals.setdefault(category, [0, 0])
        t[0 if real else 1] += 1
    head = "| Category | CWE | Vulnerable / safe | " + " | ".join(labels[t] for t in order) + " |"
    lines += ["**Table 1.** All test cases.", "", head, "|" + "---|" * (3 + len(order))]
    for category in sorted(totals, key=lambda c: CATEGORIES.get(c, (c, 0))[0]):
        name, cwe = CATEGORIES.get(category, (category, 0))
        cells = []
        for t in order:
            c = results[t]["all"]["categories"][category]
            cells.append(f"{pct(c['tpr'])} / {pct(c['fpr'])} / **{pct(c['score'])}**")
        lines.append(f"| {name} | {cwe} | {totals[category][0]} / {totals[category][1]} | " + " | ".join(cells) + " |")
    vuln = sum(t[0] for t in totals.values())
    safe = sum(t[1] for t in totals.values())
    cells = [f"{pct(results[t]['all']['average']['tpr'])} / {pct(results[t]['all']['average']['fpr'])} / **{pct(results[t]['all']['average']['score'])}**" for t in order]
    lines.append(f"| **Average (Benchmark score)** | | {vuln} / {safe} | " + " | ".join(cells) + " |")
    cells = [f"{pct(results[t]['all']['average']['precision'])} / {pct(results[t]['all']['average']['f1'])}" for t in order]
    lines.append("| Precision / F1 (category average, as in the official scorecards) | | | " + " | ".join(cells) + " |")
    cells = [f"{pct(results[t]['all']['pooled']['precision'])} / {pct(results[t]['all']['pooled']['f1'])}" for t in order]
    lines.append("| Precision / F1 (pooled over all test cases) | | | " + " | ".join(cells) + " |")
    lines += ["", "**Table 2.** Development and test halves (Benchmark score, %). Only development cases were inspected while building USIE's data-flow analysis.", "",
              "| Tool | Development | Test | All |", "|---|---|---|---|"]
    for t in order:
        r = results[t]
        lines.append(f"| {labels[t]} | {pct(r['dev']['average']['score'])} | {pct(r['test']['average']['score'])} | {pct(r['all']['average']['score'])} |")
    lines += ["", "Test cases: " + ", ".join(f"{s} {results[order[0]][s]['cases']}" for s in SPLITS), ""]
    if extras:
        lines += ["**Table A1.** Semgrep CE with each registry ruleset tried (all test cases, %). Table 1 uses the ruleset with the highest score.", "",
                  "| Configuration | Rules | TPR | FPR | Score |", "|---|---|---|---|---|"]
        for label, rules, r in extras:
            a = r["all"]["average"]
            lines.append(f"| {label} | {rules} | {pct(a['tpr'])} | {pct(a['fpr'])} | {pct(a['score'])} |")
        lines.append("")
    if meta.get("times"):
        lines += ["**Table 4.** Analysis time on the whole benchmark (wall clock, seconds).", "", "| Tool | Time |", "|---|---|"]
        for t in order:
            if t in meta["times"]:
                lines.append(f"| {labels[t]} | {meta['times'][t]:.1f} |")
        lines += ["", f"Machine: {meta.get('machine', 'unknown')}.", ""]
    return "\n".join(lines)


def latex(expected, tools, results):
    order = [t for t, _ in tools]
    labels = dict(tools)
    totals = {}
    for _, (category, _, real) in expected.items():
        t = totals.setdefault(category, [0, 0])
        t[0 if real else 1] += 1
    cols = "l r r " + " ".join("rrr" for _ in order)
    out = [r"\begin{table*}[t]", r"\centering", r"\small",
           r"\caption{OWASP Benchmark for Python: true positive rate (TPR), false positive rate (FPR) and Benchmark score (TPR$-$FPR), in \%.}",
           r"\label{tab:owasp-python}", r"\begin{tabular}{" + cols + "}", r"\toprule",
           "Category & CWE & V/S & " + " & ".join(r"\multicolumn{3}{c}{" + labels[t] + "}" for t in order) + r" \\",
           " & & & " + " & ".join("TPR & FPR & Score" for _ in order) + r" \\", r"\midrule"]
    for category in sorted(totals, key=lambda c: CATEGORIES.get(c, (c, 0))[0]):
        name, cwe = CATEGORIES.get(category, (category, 0))
        cells = []
        for t in order:
            c = results[t]["all"]["categories"][category]
            cells += [pct(c["tpr"]), pct(c["fpr"]), pct(c["score"])]
        out.append(f"{name} & {cwe} & {totals[category][0]}/{totals[category][1]} & " + " & ".join(cells) + r" \\")
    out.append(r"\midrule")
    cells = []
    for t in order:
        a = results[t]["all"]["average"]
        cells += [pct(a["tpr"]), pct(a["fpr"]), r"\textbf{" + pct(a["score"]) + "}"]
    out.append("Average & & & " + " & ".join(cells) + r" \\")
    out += [r"\bottomrule", r"\end{tabular}", r"\end{table*}", ""]
    return "\n".join(out)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--expected", required=True)
    ap.add_argument("--scorecards", required=True)
    ap.add_argument("--tool", action="append", required=True, help="FILE_PART=Label, in column order")
    ap.add_argument("--out", required=True)
    ap.add_argument("--meta", default=None, help="JSON file with benchmark_version, scorer_commit, times, machine")
    ap.add_argument("--extra", action="append", default=[], help="Label=RULES=path/to/scorecard.csv, for Table A1")
    args = ap.parse_args()
    expected = read_expected(args.expected)
    halves = split(expected)
    meta = json.load(open(args.meta)) if args.meta else {}
    meta.setdefault("benchmark_version", "")
    meta.setdefault("scorer_commit", "")
    tools, results = [], {}
    files = glob.glob(os.path.join(args.scorecards, "Benchmark_*_Scorecard_for_*.csv"))
    for spec in args.tool:
        part, label = spec.split("=", 1)
        matches = [f for f in files if re.search(r"_for_" + re.escape(part) + r"_v[^_]+\.csv$", os.path.basename(f))]
        if len(matches) != 1:
            raise SystemExit(f"{part}: expected one scorecard CSV, found {matches}")
        tools.append((part, label))
        results[part] = score(expected, read_scorecard(matches[0]), halves)
    extras = []
    for spec in args.extra:
        label, rules, path = spec.split("=", 2)
        extras.append((label, rules, score(expected, read_scorecard(path), halves)))
    os.makedirs(args.out, exist_ok=True)
    with open(os.path.join(args.out, "summary.json"), "w") as fh:
        json.dump({"meta": meta, "tools": {label: results[part] for part, label in tools}}, fh, indent=1, sort_keys=True)
    with open(os.path.join(args.out, "tables.md"), "w") as fh:
        fh.write(markdown(expected, tools, results, meta, extras))
    with open(os.path.join(args.out, "table1.tex"), "w") as fh:
        fh.write(latex(expected, tools, results))
    for part, label in tools:
        a = results[part]["all"]["average"]
        print(f"{label:28} TPR {pct(a['tpr']):>5}  FPR {pct(a['fpr']):>5}  score {pct(a['score']):>5}")


if __name__ == "__main__":
    main()
