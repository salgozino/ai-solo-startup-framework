"""cli: per-product totals of a sales CSV (columns product,amount).

usage: python3 cli.py FILE
"""
import csv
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
    print(table(totals(argv[1])))


if __name__ == "__main__":
    main(sys.argv)
