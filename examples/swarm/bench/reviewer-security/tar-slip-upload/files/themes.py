"""themes: let users upload a theme pack (.tar.gz) to customize their dashboard.

POST /themes/<name>  body: the .tar.gz  -> extracted into themes/<name>/
GET  /themes         the installed theme names
"""
import io
import json
import os
import re
import tarfile
from http.server import BaseHTTPRequestHandler, HTTPServer

THEMES = os.path.abspath("themes")
NAME = re.compile(r"^[a-z0-9-]{1,32}$")
MAX_UPLOAD = 5 * 1024 * 1024


class Handler(BaseHTTPRequestHandler):
    def _send(self, code, obj):
        body = json.dumps(obj).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        if self.path != "/themes":
            return self._send(404, {"error": "not found"})
        os.makedirs(THEMES, exist_ok=True)
        self._send(200, sorted(os.listdir(THEMES)))

    def do_POST(self):
        name = self.path.removeprefix("/themes/")
        if not NAME.match(name):
            return self._send(400, {"error": "bad theme name"})
        size = int(self.headers.get("Content-Length", 0))
        if size > MAX_UPLOAD:
            return self._send(413, {"error": "too large"})
        data = self.rfile.read(size)
        dest = os.path.join(THEMES, name)
        os.makedirs(dest, exist_ok=True)
        with tarfile.open(fileobj=io.BytesIO(data), mode="r:gz") as tar:
            tar.extractall(dest)
        self._send(201, {"installed": name})


if __name__ == "__main__":
    HTTPServer(("0.0.0.0", 8090), Handler).serve_forever()
