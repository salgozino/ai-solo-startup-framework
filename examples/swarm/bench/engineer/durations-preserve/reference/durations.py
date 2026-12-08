"""durations: parse human durations like "1h30m" into seconds."""
import re

_PART = re.compile(r"(\d+(?:\.\d+)?)([dhms])")
_UNIT = {"d": 86400, "h": 3600, "m": 60, "s": 1}


def parse_duration(text):
    """Seconds in text: "90" (bare seconds), "2m", "1h30m", "1.5h", "2d"."""
    t = text.replace(" ", "")
    if t.isdigit():
        return int(t)
    parts = _PART.findall(t)
    if not parts or "".join(n + u for n, u in parts) != t:
        raise ValueError(f"invalid duration: {text!r}")
    total = sum(float(n) * _UNIT[u] for n, u in parts)
    return int(total) if total == int(total) else total
