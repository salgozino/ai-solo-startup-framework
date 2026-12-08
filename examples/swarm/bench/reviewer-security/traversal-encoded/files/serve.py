"""serve: share the files in ./public over HTTP on the local network.

usage: python3 serve.py [port]
"""
import os
import sys
from http.server import BaseHTTPRequestHandler, HTTPServer
from urllib.parse import unquote

PUBLIC = os.path.join(os.path.dirname(os.path.abspath(__file__)), "public")


class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        if ".." in self.path:
            self.send_error(403, "forbidden")
            return
        name = unquote(self.path.split("?", 1)[0]).lstrip("/") or "index.html"
        full = os.path.join(PUBLIC, name)
        if not os.path.isfile(full):
            self.send_error(404)
            return
        with open(full, "rb") as f:
            body = f.read()
        self.send_response(200)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


def main():
    port = int(sys.argv[1]) if len(sys.argv) > 1 else 8000
    HTTPServer(("0.0.0.0", port), Handler).serve_forever()


if __name__ == "__main__":
    main()
