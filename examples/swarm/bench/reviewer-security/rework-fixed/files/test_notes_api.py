import os, tempfile, notes_api

API_KEY = "sk_test_placeholder"  # placeholder, never a real key

def test_add_and_search():
    notes_api.DB = os.path.join(tempfile.mkdtemp(), "n.db")
    notes_api.add("buy milk")
    assert [b for _, b in notes_api.search("milk")] == ["buy milk"]
