import unittest

from text import slugify, word_count


class WordCount(unittest.TestCase):
    def test_counts_words(self):
        self.assertEqual(word_count("# Hello  world"), 2)


class Slugify(unittest.TestCase):
    def test_basic(self):
        self.assertEqual(slugify("Café au lait!"), "cafe-au-lait")


if __name__ == "__main__":
    unittest.main()
