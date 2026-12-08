"""durations: parse human durations like "1h30m" into seconds."""
import re

_PART = re.compile(r"(\d+)([hms])")
_UNIT = {"h": 3600, "m": 60, "s": 1}


def parse_duration(text):
    """Seconds in text: "90" (bare seconds), "2m", "1h30m", "1h 5s"."""
    t = text.replace(" ", "")
    if t.isdigit():
        return int(t)
    parts = _PART.findall(t)
    if not parts or "".join(n + u for n, u in parts) != t:
        raise ValueError(f"invalid duration: {text!r}")
    return sum(int(n) * _UNIT[u] for n, u in parts)
