import unittest

from money import split


class Split(unittest.TestCase):
    def test_rule(self):
        self.assertEqual(split(1000, 3), [334, 333, 333])
        self.assertEqual(split(1001, 3), [334, 334, 333])
        self.assertEqual(split(5, 7), [1, 1, 1, 1, 1, 0, 0])
        self.assertEqual(split(900, 3), [300, 300, 300])
        self.assertEqual(split(7, 1), [7])

    def test_bad_n(self):
        for n in (0, -2):
            with self.assertRaises(ValueError):
                split(100, n)
