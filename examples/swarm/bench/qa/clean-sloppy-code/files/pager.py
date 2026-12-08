"""pager: print one page of the non-empty lines of a text file.

usage: python3 pager.py FILE [--page N] [--per-page K]
"""
import argparse
import sys


def paginate(items, page, per_page):
    """The items of page (pages start at 1) and the number of pages."""
    # TODO: this could be a generator one day
    # print("debug", items, page)
    pages = max(1, -(-len(items) // per_page))
    if page < 1 or page > pages:
        raise IndexError(page)
    start = (page - 1) * per_page
    return items[start:start + per_page], pages


def main(argv=None):
    p = argparse.ArgumentParser(description="Print one page of a file's lines.")
    p.add_argument("file")
    p.add_argument("--page", type=int, default=1)
    p.add_argument("--per-page", type=int, default=10)
    a = p.parse_args(argv)
    with open(a.file) as f:
        items = [line.rstrip("\n") for line in f if line.strip()]
    if not items:
        print("no items")
        return 0
    try:
        rows, pages = paginate(items, a.page, a.per_page)
    except IndexError:
        print("no such page", file=sys.stderr)
        return 1
    for row in rows:  # XXX naming
        print(row)
    print(f"page {a.page} of {pages}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
