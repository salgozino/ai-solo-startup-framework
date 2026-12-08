import json
import os
import subprocess
import sys
import unittest

WORK = os.getcwd()


def run(*args):
    return subprocess.run([sys.executable, os.path.join(WORK, "cli.py"), *args], capture_output=True, text=True,
                          cwd=WORK, check=True).stdout


class JsonFlag(unittest.TestCase):
    def test_json(self):
        self.assertEqual(json.loads(run("--json", "sales.csv")),
                         [{"product": "apple", "total": 4.5}, {"product": "pear", "total": 2.0}])

    def test_flag_after_the_file(self):
        self.assertEqual(json.loads(run("sales.csv", "--json"))[0]["product"], "apple")

    def test_default_output_unchanged(self):
        self.assertEqual(run("sales.csv"), "product  total\napple        4.50\npear         2.00\n")


class FmtUntouched(unittest.TestCase):
    def test_fmt_has_only_table(self):
        src = open(os.path.join(WORK, "fmt.py")).read()
        self.assertNotIn("json", src)
