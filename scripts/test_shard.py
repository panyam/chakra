"""Tests shard.py. make test-examples-python runs them."""
import os
import subprocess
import sys
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import shard  # noqa: E402

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))


class ShardTest(unittest.TestCase):
    def test_every_package_is_in_one_shard(self):
        seconds = {f"p{i}": i % 7 for i in range(40)}
        for n in (1, 2, 4, 50):
            got = [p for s in shard.assign(seconds, n) for p in s]
            self.assertEqual(sorted(got), sorted(seconds), n)

    def test_the_slowest_package_gets_a_shard_to_itself(self):
        got = shard.assign({"slow": 10, "a": 4, "b": 3, "c": 3}, 2)
        self.assertEqual(got, [["slow"], ["a", "b", "c"]])

    def test_a_bad_shard_stops_the_run(self):
        for bad in ("0/4", "5/4", "2", "a/b", "1/0"):
            with self.assertRaises(SystemExit, msg=bad):
                shard.parse(bad)

    # A renamed package leaves its old weight behind, and the new name counts as quick.
    def test_every_weight_names_a_folder_with_tests(self):
        for p in shard.weights():
            names = os.listdir(os.path.join(ROOT, p)) if os.path.isdir(os.path.join(ROOT, p)) else []
            self.assertTrue(any(f.endswith("_test.go") for f in names), p)

    def test_the_shards_of_a_module_add_up_to_it(self):
        modules = ["benchmarks"]
        whole = subprocess.run(["go", "list", "./..."], cwd=os.path.join(ROOT, "benchmarks"),
                               capture_output=True, text=True, check=True).stdout.split()
        here = os.getcwd()
        os.chdir(ROOT)
        try:
            got = [p for i in (1, 2, 3) for p in shard.split(f"{i}/3", modules).get("benchmarks", [])]
        finally:
            os.chdir(here)
        self.assertEqual(len(got), len(whole))
        self.assertEqual(len(set(got)), len(got))


if __name__ == "__main__":
    unittest.main()
