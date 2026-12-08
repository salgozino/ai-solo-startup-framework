import unittest

from pager import paginate


class Paginate(unittest.TestCase):
    def test_first_page(self):
        items = [str(i) for i in range(20)]
        self.assertEqual(paginate(items, 1, 10), (items[:10], 2))

    def test_second_page(self):
        items = [str(i) for i in range(20)]
        self.assertEqual(paginate(items, 2, 10), (items[10:], 2))

    def test_out_of_range(self):
        with self.assertRaises(IndexError):
            paginate(["a"], 2, 10)


if __name__ == "__main__":
    unittest.main()
