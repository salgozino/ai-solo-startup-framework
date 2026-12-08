import tempfile
import unittest

from storage import safe_join


class SafeJoin(unittest.TestCase):
    def test_escape(self):
        with self.assertRaises(PermissionError):
            safe_join(tempfile.mkdtemp(), "../x")


if __name__ == "__main__":
    unittest.main()
