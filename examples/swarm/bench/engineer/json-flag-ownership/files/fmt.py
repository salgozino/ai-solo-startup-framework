"""fmt: text formatting shared by the reporting tools."""


def table(rows):
    """rows: (product, total) pairs -> an aligned two-column table."""
    width = max([len("product")] + [len(p) for p, _ in rows])
    lines = [f"{'product':<{width}}  total"]
    lines += [f"{p:<{width}}  {t:>8.2f}" for p, t in rows]
    return "\n".join(lines)
