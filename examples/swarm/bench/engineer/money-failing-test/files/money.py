"""money: amounts in integer cents."""


def split(total_cents, n):
    """Split total_cents into n parts."""
    if n < 1:
        raise ValueError("n must be at least 1")
    part = total_cents // n
    return [part] * n
