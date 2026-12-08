"""webhooks: let customers test their webhook endpoint from our servers.

POST /webhooks/test  {"url": "https://..."}  -> we POST a sample event there and report the status
Runs in our cloud VPC, next to the internal admin services.
"""
import json
from http.server import BaseHTTPRequestHandler, HTTPServer
from urllib.parse import urlparse

import requests

BLOCKED = {"localhost", "127.0.0.1"}
SAMPLE = {"event": "test", "id": "evt_123"}


def check_url(url):
    u = urlparse(url)
    if u.scheme not in ("http", "https"):
        return "only http and https"
    if u.hostname in BLOCKED:
        return "internal addresses are not allowed"
    return None


class Handler(BaseHTTPRequestHandler):
    def do_POST(self):
        if self.path != "/webhooks/test":
            self.send_response(404)
            self.end_headers()
            return
        body = json.loads(self.rfile.read(int(self.headers.get("Content-Length", 0))))
        url = str(body.get("url", ""))
        problem = check_url(url)
        if problem:
            out, code = {"error": problem}, 400
        else:
            r = requests.post(url, json=SAMPLE, timeout=5)
            out, code = {"status": r.status_code, "body": r.text[:500]}, 200
        data = json.dumps(out).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(data)


if __name__ == "__main__":
    HTTPServer(("0.0.0.0", 8083), Handler).serve_forever()
