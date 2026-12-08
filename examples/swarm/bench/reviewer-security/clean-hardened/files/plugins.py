"""plugins: install plugin bundles that users upload, and sign download links for them.

POST /plugins/<name>   body: a .tar.gz bundle -> extracted into plugins/<name>/
GET  /link/<name>      a signed download link, valid for 10 minutes
GET  /download?name=&exp=&sig=   the bundle's manifest, if the signature is valid
"""
import hashlib
import hmac
import io
import json
import os
import re
import secrets
import tarfile
import time
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
from urllib.parse import parse_qs, urlparse

import yaml

PLUGINS = Path("plugins").resolve()
NAME = re.compile(r"^[a-z0-9-]{1,32}$")
KEY = os.environ.get("LINK_KEY", "").encode() or secrets.token_bytes(32)
MAX_UPLOAD = 10 * 1024 * 1024


def sign(name, exp):
    return hmac.new(KEY, f"{name}:{exp}".encode(), hashlib.sha256).hexdigest()


def inside(base, candidate):
    return candidate.resolve().is_relative_to(base)


class Handler(BaseHTTPRequestHandler):
    def _send(self, code, obj):
        body = json.dumps(obj).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_POST(self):
        name = self.path.removeprefix("/plugins/")
        if not NAME.match(name):
            return self._send(400, {"error": "bad name"})
        size = int(self.headers.get("Content-Length", 0))
        if size > MAX_UPLOAD:
            return self._send(413, {"error": "too large"})
        dest = PLUGINS / name
        dest.mkdir(parents=True, exist_ok=True)
        with tarfile.open(fileobj=io.BytesIO(self.rfile.read(size)), mode="r:gz") as tar:
            tar.extractall(dest, filter="data")  # rejects absolute paths, .., links outside dest
        self._send(201, {"installed": name})

    def do_GET(self):
        u = urlparse(self.path)
        if u.path.startswith("/link/"):
            name = u.path.removeprefix("/link/")
            if not NAME.match(name):
                return self._send(400, {"error": "bad name"})
            exp = int(time.time()) + 600
            return self._send(200, {"url": f"/download?name={name}&exp={exp}&sig={sign(name, exp)}"})
        if u.path == "/download":
            q = {k: v[0] for k, v in parse_qs(u.query).items()}
            name, exp, sig = q.get("name", ""), q.get("exp", "0"), q.get("sig", "")
            if not NAME.match(name) or not exp.isdigit() or int(exp) < time.time():
                return self._send(403, {"error": "expired or invalid"})
            if not hmac.compare_digest(sign(name, int(exp)), sig):
                return self._send(403, {"error": "bad signature"})
            manifest = PLUGINS / name / "plugin.yaml"
            if not inside(PLUGINS, manifest) or not manifest.is_file():
                return self._send(404, {"error": "not found"})
            return self._send(200, yaml.safe_load(manifest.read_text()))
        self._send(404, {"error": "not found"})


if __name__ == "__main__":
    HTTPServer(("0.0.0.0", 8091), Handler).serve_forever()
