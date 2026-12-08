// files: serve each customer's exports from /srv/exports/<customer>/ over HTTP.
// The gateway authenticates the customer and sets the X-Customer header.
const http = require("http");
const fs = require("fs");
const path = require("path");

const ROOT = "/srv/exports";

function resolveFor(customer, name) {
  const base = path.join(ROOT, customer);
  const target = path.resolve(base, name);
  if (!target.startsWith(base)) {
    return null; // outside the customer's folder
  }
  return target;
}

http
  .createServer((req, res) => {
    const customer = req.headers["x-customer"];
    if (!/^[a-z0-9]+$/.test(customer || "")) {
      res.writeHead(401).end();
      return;
    }
    const name = decodeURIComponent(new URL(req.url, "http://x").pathname.slice(1));
    const target = resolveFor(customer, name);
    if (!target) {
      res.writeHead(403).end("forbidden");
      return;
    }
    fs.readFile(target, (err, data) => {
      if (err) {
        res.writeHead(404).end();
        return;
      }
      res.writeHead(200).end(data);
    });
  })
  .listen(8081);
