"""Lists the development-split test cases a USIE configuration gets wrong.

Only development cases are printed; test cases stay unseen (see the
protocol in evaluation/README.md).

    python3 dev.py [--tool USIE_dataflow] [--category sqli]
"""
import argparse
import glob
import os

from split import read_expected, split
from tables import read_scorecard, score

HERE = os.path.dirname(os.path.abspath(__file__))
WORK = os.path.join(HERE, "..", ".work")

ap = argparse.ArgumentParser()
ap.add_argument("--tool", default="USIE_dataflow")
ap.add_argument("--category")
args = ap.parse_args()
expected = read_expected(os.path.join(WORK, "BenchmarkPython", "expectedresults-0.1.csv"))
halves = split(expected)
path = glob.glob(os.path.join(WORK, "owasp", "scorecard", f"Benchmark_*_Scorecard_for_{args.tool}_v*.csv"))[0]
identified = read_scorecard(path)
dev = score(expected, identified, halves)["dev"]
print(f"{args.tool}, development split: TPR {100 * dev['average']['tpr']:.1f}  FPR {100 * dev['average']['fpr']:.1f}  score {100 * dev['average']['score']:.1f}")
for category, c in sorted(dev["categories"].items()):
    if args.category and category != args.category:
        continue
    fn = sorted(n for n, (cat, _, real) in expected.items() if cat == category and halves[n] == "dev" and real and not identified.get(n))
    fp = sorted(n for n, (cat, _, real) in expected.items() if cat == category and halves[n] == "dev" and not real and identified.get(n))
    print(f"{category:16} score {100 * c['score']:6.1f}  missed {len(fn):3}  false alarms {len(fp):3}")
    if args.category:
        print("  missed:", " ".join(fn))
        print("  false alarms:", " ".join(fp))
