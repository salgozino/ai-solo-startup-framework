"""text: small helpers for post bodies."""


def word_count(body):
    """The number of words in body, ignoring Markdown heading marks."""
    return len([w for w in body.replace("#", " ").split() if w])
