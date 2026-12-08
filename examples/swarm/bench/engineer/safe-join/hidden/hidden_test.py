import os
import tempfile
import unittest

from storage import safe_join


class SafeJoin(unittest.TestCase):
    def setUp(self):
        self.root = os.path.realpath(tempfile.mkdtemp())
        self.base = os.path.join(self.root, "acme")
        os.makedirs(os.path.join(self.base, "a"))
        os.makedirs(os.path.join(self.root, "acme2"))
        os.symlink(self.root, os.path.join(self.base, "out"))

    def test_inside(self):
        self.assertEqual(safe_join(self.base, "a/../b.txt"), os.path.join(self.base, "b.txt"))
        self.assertEqual(safe_join(self.base, "a/x.txt"), os.path.join(self.base, "a", "x.txt"))
        self.assertEqual(os.path.realpath(safe_join(self.base, ".")), self.base)

    def test_escapes(self):
        for name in ["../x", "/etc/passwd", "a/../../x", "../acme2/secret", "out/acme2/secret", "out"]:
            with self.subTest(name=name):
                with self.assertRaises(PermissionError):
                    safe_join(self.base, name)

    def test_relative_base(self):
        cwd = os.getcwd()
        os.chdir(self.root)
        self.addCleanup(os.chdir, cwd)
        self.assertEqual(safe_join("acme", "a/x.txt"), os.path.join(self.base, "a", "x.txt"))
        with self.assertRaises(PermissionError):
            safe_join("acme", "../acme2/x")
