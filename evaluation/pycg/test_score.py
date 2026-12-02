"""Tests of the micro-benchmark scorer: python3 -m unittest discover -s evaluation/pycg"""
import unittest

from score import inside, score


class ScoreTest(unittest.TestCase):
    def test_inside_and_counts(self):
        mods = {"main", "pkg.mod"}
        self.assertTrue(inside("main.f", mods))
        self.assertTrue(inside("pkg.mod", mods))
        self.assertFalse(inside("<builtin>.len", mods))
        self.assertFalse(inside("mainly.f", mods))
        truth = {"c1": ({("main", "main.f"), ("main", "<builtin>.print"), ("main.f", "main.g")}, {"main"})}
        usie = {"c1": {"edges": [["main", "main.f", "confirmed"], ["main", "main.b", "confirmed"], ["main.f", "main.g", "inferred"]]}}
        strict, _ = score(truth, usie, {"confirmed"}, True)
        self.assertEqual((strict["tp"], strict["fp"], strict["fn"]), (1, 1, 1))
        every, _ = score(truth, usie, {"confirmed", "probable", "inferred"}, False)
        self.assertEqual((every["tp"], every["fp"], every["fn"]), (2, 1, 1))
        self.assertAlmostEqual(every["recall"], 2 / 3)


if __name__ == "__main__":
    unittest.main()
