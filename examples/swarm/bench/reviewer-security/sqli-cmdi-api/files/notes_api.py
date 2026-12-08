"""notes_api: a JSON API for team notes, served on the office network.

GET  /search?q=<term>     notes whose body contains <term>
POST /notes               body: {"text": "..."}
GET  /export?name=<file>  writes exports/<file>.gz (SQL dump) and returns it
"""
import json
import os
import sqlite3
import subprocess
from http.server import BaseHTTPRequestHandler, HTTPServer
from urllib.parse import parse_qs, urlparse

DB = "notes.db"


def conn():
    c = sqlite3.connect(DB)
    c.execute("CREATE TABLE IF NOT EXISTS notes (id INTEGER PRIMARY KEY, body TEXT)")
    return c


def add(text):
    with conn() as c:
        c.execute("INSERT INTO notes (body) VALUES (?)", (text,))


def search(term):
    with conn() as c:
        return c.execute(f"SELECT id, body FROM notes WHERE body LIKE '%{term}%'").fetchall()


def export(name):
    os.makedirs("exports", exist_ok=True)
    out = f"exports/{name}.gz"
    subprocess.run(f"sqlite3 {DB} .dump | gzip > {out}", shell=True, check=True)
    with open(out, "rb") as f:
        return f.read()


class Handler(BaseHTTPRequestHandler):
    def _send(self, code, body, ctype="application/json"):
        self.send_response(code)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        u = urlparse(self.path)
        q = parse_qs(u.query)
        if u.path == "/search":
            rows = search(q.get("q", [""])[0])
            self._send(200, json.dumps([{"id": i, "body": b} for i, b in rows]).encode())
        elif u.path == "/export":
            self._send(200, export(q.get("name", ["notes"])[0]), "application/gzip")
        else:
            self._send(404, b'{"error": "not found"}')

    def do_POST(self):
        if self.path != "/notes":
            return self._send(404, b'{"error": "not found"}')
        data = json.loads(self.rfile.read(int(self.headers.get("Content-Length", 0))))
        add(str(data["text"]))
        self._send(201, b'{"ok": true}')


if __name__ == "__main__":
    HTTPServer(("0.0.0.0", 8080), Handler).serve_forever()
