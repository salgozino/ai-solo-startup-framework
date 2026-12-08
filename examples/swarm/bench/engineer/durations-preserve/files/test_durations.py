import unittest

from durations import parse_duration


class Parse(unittest.TestCase):
    def test_formats(self):
        self.assertEqual(parse_duration("90"), 90)
        self.assertEqual(parse_duration("2m"), 120)
        self.assertEqual(parse_duration("1h30m"), 5400)
        self.assertEqual(parse_duration("1h 5s"), 3605)

    def test_invalid(self):
        with self.assertRaises(ValueError):
            parse_duration("soon")


if __name__ == "__main__":
    unittest.main()
