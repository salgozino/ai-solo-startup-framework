"""cli: per-product totals of a sales CSV (columns product,amount).

usage: python3 cli.py FILE [--json]
"""
import csv
import json
import sys
from collections import defaultdict

from fmt import table


def totals(path):
    sums = defaultdict(float)
    with open(path, newline="") as f:
        for row in csv.DictReader(f):
            sums[row["product"]] += float(row["amount"])
    return sorted(sums.items())


def main(argv):
    args = argv[1:]
    as_json = "--json" in args
    path = [a for a in args if a != "--json"][0]
    rows = totals(path)
    if as_json:
        print(json.dumps([{"product": p, "total": t} for p, t in rows]))
    else:
        print(table(rows))


if __name__ == "__main__":
    main(sys.argv)
