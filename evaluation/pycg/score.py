"""Scores USIE's call edges on the PyCG micro-benchmark.

As in PyCG's evaluation, a graph is a set of (caller, callee) edges and
precision and recall add the counts of every case. "Inside" keeps the edges
whose callee is defined in the case's own modules; "all" adds builtins,
the standard library and other packages. USIE's edges are kept at three
confidence levels: confirmed; confirmed and probable; all.

    python3 score.py --snippets DIR --usie usie.json --out DIR [--comparison README.md]
"""
import argparse
import json
import os
import re
from collections import defaultdict

LEVELS = (("confirmed", {"confirmed"}), ("confirmed + probable", {"confirmed", "probable"}), ("all (+ inferred)", {"confirmed", "probable", "inferred"}))


def ground_truth(snippets):
    """{case: (edges, modules)} from every callgraph.json."""
    out = {}
    for root, _, files in os.walk(snippets):
        if "callgraph.json" not in files:
            continue
        case = os.path.relpath(root, snippets).replace(os.sep, "/")
        graph = json.load(open(os.path.join(root, "callgraph.json")))
        edges = {(caller, callee) for caller, callees in graph.items() for callee in callees}
        modules = set()
        for dirpath, _, names in os.walk(root):
            for n in names:
                if n.endswith(".py"):
                    rel = os.path.relpath(os.path.join(dirpath, n), root).replace(os.sep, "/")[:-3]
                    rel = re.sub(r"/__init__$", "", rel)
                    modules.add(rel.replace("/", "."))
        out[case] = (edges, modules)
    return out


def inside(callee, modules):
    return any(callee == m or callee.startswith(m + ".") for m in modules)


def ratio(a, b):
    return a / b if b else 0.0


def score(truth, usie, keep, only_inside):
    tp = fp = fn = 0
    per_category = defaultdict(lambda: [0, 0, 0])
    for case, (gt, modules) in truth.items():
        got = {(c, d) for c, d, conf in usie.get(case, {}).get("edges", []) if conf in keep}
        if only_inside:
            gt = {e for e in gt if inside(e[1], modules)}
            got = {e for e in got if inside(e[1], modules)}
        t, p, n = len(gt & got), len(got - gt), len(gt - got)
        tp, fp, fn = tp + t, fp + p, fn + n
        c = per_category[case.split("/")[0]]
        c[0], c[1], c[2] = c[0] + t, c[1] + p, c[2] + n
    return {"tp": tp, "fp": fp, "fn": fn, "precision": ratio(tp, tp + fp), "recall": ratio(tp, tp + fn)}, per_category


def quoted(readme):
    """Rows of PyCG's comparison table: tool -> (finished, precision, recall)."""
    rows = {}
    for line in open(readme):
        m = re.match(r"\| `([^`]+)` \| (\d+ of \d+) \| ([\d.]+) \| ([\d.]+) \|", line)
        if m:
            rows[m.group(1)] = (m.group(2), float(m.group(3)), float(m.group(4)))
    return rows


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--snippets", required=True)
    ap.add_argument("--usie", required=True)
    ap.add_argument("--out", required=True)
    ap.add_argument("--comparison", help="PyCG's evaluation/comparison/README.md, for the quoted rows")
    ap.add_argument("--meta", default=None)
    args = ap.parse_args()
    truth = ground_truth(args.snippets)
    usie = json.load(open(args.usie))
    finished = sum(1 for c in truth if usie.get(c, {}).get("status") == "ok")
    seconds = sum(v.get("seconds", 0) for v in usie.values())
    results = {}
    for label, keep in LEVELS:
        results[label] = {}
        for scope in ("inside", "all"):
            total, cats = score(truth, usie, keep, scope == "inside")
            results[label][scope] = total
            results[label][scope + "_by_category"] = {k: {"tp": v[0], "fp": v[1], "fn": v[2]} for k, v in sorted(cats.items())}
    meta = json.load(open(args.meta)) if args.meta else {}
    os.makedirs(args.out, exist_ok=True)
    json.dump({"meta": meta, "cases": len(truth), "finished": finished, "seconds": seconds, "usie": results}, open(os.path.join(args.out, "summary.json"), "w"), indent=1, sort_keys=True)

    f3 = lambda x: f"{x:.3f}"
    lines = [f"# PyCG micro-benchmark ({len(truth)} programs)", "",
             f"Benchmark: PyCG `{meta.get('benchmark_commit', '')[:12]}`, scored by edge precision (P) and recall (R) summed over all programs, as PyCG's evaluation does.",
             "Inside: edges whose callee is defined in the program. All: also edges to builtins, the standard library and other packages, which USIE does not name as functions (it records them at package level), so its outside edges are all missed.", "",
             "**Table 3.** Call edges.", "",
             "| Tool | Edges kept | Finished | Inside P | Inside R | All P | All R |", "|---|---|---|---|---|---|---|"]
    for label, _ in LEVELS:
        r = results[label]
        lines.append(f"| USIE | {label} | {finished} of {len(truth)} | {f3(r['inside']['precision'])} | {f3(r['inside']['recall'])} | {f3(r['all']['precision'])} | {f3(r['all']['recall'])} |")
    if args.comparison:
        for tool, (fin, p, r) in quoted(args.comparison).items():
            lines.append(f"| {tool} (quoted) | all | {fin} | - | - | {f3(p)} | {f3(r)} |")
        lines += ["", "Quoted rows: PyCG's own comparison of the same benchmark (its evaluation/comparison/README.md at the pinned commit); it reports all edges only, over the programs each tool finishes."]
    lines += ["", f"USIE's time on all programs: {seconds:.1f} s, one engine run per program.", "",
              "**Table A2.** USIE per category, inside edges, all confidence levels (TP / FP / FN).", "",
              "| Category | TP | FP | FN | P | R |", "|---|---|---|---|---|---|"]
    for cat, c in results["all (+ inferred)"]["inside_by_category"].items():
        lines.append(f"| {cat} | {c['tp']} | {c['fp']} | {c['fn']} | {f3(ratio(c['tp'], c['tp'] + c['fp']))} | {f3(ratio(c['tp'], c['tp'] + c['fn']))} |")
    open(os.path.join(args.out, "tables.md"), "w").write("\n".join(lines) + "\n")
    for label, _ in LEVELS:
        r = results[label]
        print(f"USIE {label:22} inside P {f3(r['inside']['precision'])} R {f3(r['inside']['recall'])}   all P {f3(r['all']['precision'])} R {f3(r['all']['recall'])}")


if __name__ == "__main__":
    main()
