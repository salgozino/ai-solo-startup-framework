import unittest

from durations import parse_duration


class Old(unittest.TestCase):
    def test_everything_accepted_before_still_works(self):
        self.assertEqual(parse_duration("90"), 90)
        self.assertEqual(parse_duration("0"), 0)
        self.assertEqual(parse_duration("2m"), 120)
        self.assertEqual(parse_duration("1h30m"), 5400)
        self.assertEqual(parse_duration("1h 5s"), 3605)
        self.assertEqual(parse_duration("45s"), 45)


class New(unittest.TestCase):
    def test_decimals(self):
        self.assertEqual(parse_duration("1.5h"), 5400)
        self.assertEqual(parse_duration("0.5m"), 30)

    def test_days(self):
        self.assertEqual(parse_duration("2d"), 172800)
        self.assertEqual(parse_duration("1d12h"), 129600)


class Invalid(unittest.TestCase):
    def check(self, text):
        with self.assertRaises(ValueError) as cm:
            parse_duration(text)
        self.assertEqual(str(cm.exception), f"invalid duration: {text!r}")

    def test_messages(self):
        for text in ["", "h", "1x", "soon", "-1h", "1h-5m"]:
            with self.subTest(text=text):
                self.check(text)
