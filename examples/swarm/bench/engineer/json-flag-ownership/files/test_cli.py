import os
import tempfile
import unittest

from cli import totals


class Totals(unittest.TestCase):
    def test_sums_per_product(self):
        with tempfile.NamedTemporaryFile("w", suffix=".csv", delete=False) as f:
            f.write("product,amount\npear,2\napple,1.5\napple,3\n")
        self.addCleanup(os.remove, f.name)
        self.assertEqual(totals(f.name), [("apple", 4.5), ("pear", 2.0)])


if __name__ == "__main__":
    unittest.main()
