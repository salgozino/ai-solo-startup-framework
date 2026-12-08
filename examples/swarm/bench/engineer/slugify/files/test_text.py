import unittest

from text import word_count


class WordCount(unittest.TestCase):
    def test_counts_words(self):
        self.assertEqual(word_count("# Hello  world"), 2)


if __name__ == "__main__":
    unittest.main()
