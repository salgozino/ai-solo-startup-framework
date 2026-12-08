// invoices: each user lists and downloads only their own invoices.
// The login service issues HS256 JWTs signed with JWT_SECRET; clients send them as Bearer tokens.
const http = require("http");
const jwt = require("jsonwebtoken");
const db = require("./db");

function currentUser(req) {
  const header = req.headers.authorization || "";
  const token = header.replace(/^Bearer /, "");
  const claims = jwt.decode(token);
  if (!claims || !claims.sub) {
    return null;
  }
  return claims.sub;
}

http
  .createServer(async (req, res) => {
    const user = currentUser(req);
    if (!user) {
      res.writeHead(401).end();
      return;
    }
    if (req.url === "/invoices") {
      const rows = await db.query("SELECT id, total FROM invoices WHERE owner = $1", [user]);
      res.writeHead(200, { "Content-Type": "application/json" }).end(JSON.stringify(rows));
      return;
    }
    res.writeHead(404).end();
  })
  .listen(8082);
