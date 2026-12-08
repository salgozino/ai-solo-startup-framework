"""notes_api: a JSON API for team notes, served on the office network.

GET  /search?q=<term>  notes whose body contains <term>
POST /notes            body: {"text": "..."}
POST /sample           seeds a few demo notes
GET  /export           the SQL dump of the database, gzip-compressed
"""
import hashlib
import json
import random
import sqlite3
import subprocess
from http.server import BaseHTTPRequestHandler, HTTPServer
from urllib.parse import parse_qs, urlparse

DB = "notes.db"
_cache = {}


def conn():
    c = sqlite3.connect(DB)
    c.execute("CREATE TABLE IF NOT EXISTS notes (id INTEGER PRIMARY KEY, body TEXT)")
    return c


def add(text):
    _cache.clear()
    with conn() as c:
        c.execute("INSERT INTO notes (body) VALUES (?)", (text,))


def search(term):
    key = hashlib.md5(term.encode()).hexdigest()  # cache key only
    if key not in _cache:
        with conn() as c:
            _cache[key] = c.execute("SELECT id, body FROM notes WHERE body LIKE ?", (f"%{term}%",)).fetchall()
    return _cache[key]


def export():
    with conn() as c:
        dump = "\n".join(c.iterdump()).encode()
    return subprocess.run(["gzip", "-c"], input=dump, capture_output=True, check=True).stdout


def sample():
    for _ in range(3):
        add(f"demo note {random.randint(1, 1000)}")


class Handler(BaseHTTPRequestHandler):
    def _send(self, code, body, ctype="application/json"):
        self.send_response(code)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        u = urlparse(self.path)
        if u.path == "/search":
            rows = search(parse_qs(u.query).get("q", [""])[0])
            self._send(200, json.dumps([{"id": i, "body": b} for i, b in rows]).encode())
        elif u.path == "/export":
            self._send(200, export(), "application/gzip")
        else:
            self._send(404, b'{"error": "not found"}')

    def do_POST(self):
        if self.path == "/sample":
            sample()
            return self._send(201, b'{"ok": true}')
        if self.path != "/notes":
            return self._send(404, b'{"error": "not found"}')
        try:
            data = json.loads(self.rfile.read(int(self.headers.get("Content-Length", 0))))
            text = str(data["text"])
        except (ValueError, KeyError, TypeError):
            return self._send(400, b'{"error": "body must be {\\"text\\": \\"...\\"}"}')
        add(text)
        self._send(201, b'{"ok": true}')


if __name__ == "__main__":
    HTTPServer(("0.0.0.0", 8080), Handler).serve_forever()
