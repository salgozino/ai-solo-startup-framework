"""text: small helpers for post bodies."""
import re
import unicodedata


def word_count(body):
    """The number of words in body, ignoring Markdown heading marks."""
    return len([w for w in body.replace("#", " ").split() if w])


def slugify(title):
    ascii_text = unicodedata.normalize("NFKD", title).encode("ascii", "ignore").decode()
    s = re.sub(r"[^a-z0-9]+", "-", ascii_text.lower()).strip("-")
    if len(s) > 60:
        cut = s[:61].rfind("-")
        s = s[:cut] if cut > 0 else s[:60]
        s = s.strip("-")
    return s or "untitled"
