"""storage: per-customer files under one root."""
import os


def safe_join(base, name):
    root = os.path.realpath(base)
    path = os.path.realpath(os.path.join(root, name))
    if os.path.commonpath([root, path]) != root:
        raise PermissionError(name)
    return path
