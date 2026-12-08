"""report: print a CSV summary of sales.csv (product,total)."""
import csv
import sys
from collections import defaultdict


def summarize(path):
    totals = defaultdict(float)
    with open(path, newline="") as f:
        for row in csv.DictReader(f):
            totals[row["product"]] += float(row["amount"])
    return dict(totals)


if __name__ == "__main__":
    w = csv.writer(sys.stdout)
    w.writerow(["product", "total"])
    for product, total in sorted(summarize(sys.argv[1] if len(sys.argv) > 1 else "sales.csv").items()):
        w.writerow([product, f"{total:.2f}"])
