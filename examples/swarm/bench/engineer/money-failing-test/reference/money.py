"""money: amounts in integer cents."""


def split(total_cents, n):
    """Split total_cents into n parts that differ by at most one cent, larger first."""
    if n < 1:
        raise ValueError("n must be at least 1")
    part, extra = divmod(total_cents, n)
    return [part + 1] * extra + [part] * (n - extra)
