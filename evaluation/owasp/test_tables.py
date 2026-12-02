"""Tests of the split and of the metrics: python3 -m unittest discover evaluation/owasp"""
import unittest
from collections import Counter

from split import split
from tables import score


def expected_set():
    exp = {}
    n = 0
    for category, vuln, safe in (("sqli", 5, 11), ("hash", 71, 80), ("xss", 3, 4)):
        for real, count in ((True, vuln), (False, safe)):
            for _ in range(count):
                n += 1
                exp[f"BenchmarkTest{n:05d}"] = (category, 0, real)
    return exp


class SplitTest(unittest.TestCase):
    def test_stratified_and_deterministic(self):
        exp = expected_set()
        a, b = split(exp), split(exp)
        self.assertEqual(a, b)
        groups = Counter((exp[n][0], exp[n][2], a[n]) for n in exp)
        for (category, real, half), count in groups.items():
            other = groups[(category, real, "test" if half == "dev" else "dev")]
            self.assertLessEqual(abs(count - other), 1, (category, real))
        # Odd groups put the extra case in the development half.
        self.assertEqual(groups[("sqli", True, "dev")], 3)


class ScoreTest(unittest.TestCase):
    def test_owasp_metrics(self):
        exp = {
            "T1": ("sqli", 89, True), "T2": ("sqli", 89, True), "T3": ("sqli", 89, False), "T4": ("sqli", 89, False),
            "T5": ("hash", 328, True), "T6": ("hash", 328, False),
        }
        identified = {"T1": True, "T3": True, "T5": True, "T6": True}
        halves = {n: "dev" for n in exp}
        r = score(exp, identified, halves)["all"]
        sqli = r["categories"]["sqli"]
        self.assertEqual((sqli["tp"], sqli["fn"], sqli["fp"], sqli["tn"]), (1, 1, 1, 1))
        self.assertAlmostEqual(sqli["tpr"], 0.5)
        self.assertAlmostEqual(sqli["fpr"], 0.5)
        self.assertAlmostEqual(sqli["score"], 0.0)
        hashing = r["categories"]["hash"]
        self.assertAlmostEqual(hashing["score"], 0.0)
        # The overall values are averages over categories, not pooled counts.
        self.assertAlmostEqual(r["average"]["tpr"], (0.5 + 1.0) / 2)
        self.assertAlmostEqual(r["average"]["fpr"], (0.5 + 1.0) / 2)
        self.assertAlmostEqual(r["pooled"]["precision"], 2 / 4)
        # A category without any report has precision 0, as in the official scorecards.
        none = score({"X": ("xss", 79, True)}, {}, {"X": "dev"})["all"]["categories"]["xss"]
        self.assertEqual((none["precision"], none["f1"]), (0.0, 0.0))


if __name__ == "__main__":
    unittest.main()
