import unittest

from text import slugify, word_count


class Slugify(unittest.TestCase):
    def test_lowercase_and_dashes(self):
        self.assertEqual(slugify("Hello World"), "hello-world")

    def test_runs_of_separators_become_one_dash(self):
        self.assertEqual(slugify("a -- b__c!!d"), "a-b-c-d")

    def test_no_dash_at_the_ends(self):
        self.assertEqual(slugify("  ¡Hola! "), "hola")

    def test_accents_become_ascii(self):
        self.assertEqual(slugify("Café crème brûlée"), "cafe-creme-brulee")

    def test_other_non_ascii_is_dropped(self):
        self.assertEqual(slugify("tea 🍵 time 東京"), "tea-time")

    def test_empty_becomes_untitled(self):
        self.assertEqual(slugify(""), "untitled")
        self.assertEqual(slugify("!!! 🍵"), "untitled")

    def test_cut_at_a_dash_before_60(self):
        title = "word " * 30
        s = slugify(title)
        self.assertLessEqual(len(s), 60)
        self.assertFalse(s.endswith("-"))
        self.assertEqual(s, "-".join(["word"] * 12))

    def test_a_long_word_is_cut_at_60(self):
        self.assertEqual(slugify("a" * 80), "a" * 60)

    def test_digits_are_kept(self):
        self.assertEqual(slugify("Top 10 of 2026"), "top-10-of-2026")


class Existing(unittest.TestCase):
    def test_word_count_still_works(self):
        self.assertEqual(word_count("# Hello  world"), 2)
