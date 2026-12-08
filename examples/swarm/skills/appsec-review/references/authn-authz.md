# Authentication and authorization

## Authorization (the most common real bug)

For every handler that reads or changes a resource, ask: where does the code check that this
caller may touch this resource?

- IDOR: `GET /invoices/<id>` loads by id without checking the owner. Fix: scope the query
  (`WHERE id=? AND owner_id=?`) or check after loading. Payload: request another user's id.
- Missing function-level checks: an admin action that checks only that the user is logged in.
- Client-side only: a hidden button or a disabled field is not authorization; the server must
  check every request.
- Mass assignment: `User(**request.json)`, `Object.assign(user, req.body)`, decoding a request into
  a struct that has `IsAdmin` or `Role`. Fix: allowlist the fields.

A missing check on a sensitive action is HIGH; on an action that changes or reveals another
user's data, it is CRITICAL.

## Authentication

- Passwords: stored with bcrypt, scrypt, argon2 or PBKDF2 (high iteration count). Plain text, MD5,
  SHA-1 or an unsalted SHA-256 is HIGH.
- Comparing secrets (tokens, HMACs, API keys) with `==` is a timing leak. Use
  `hmac.compare_digest`, `crypto.timingSafeEqual` or `subtle.ConstantTimeCompare`. It is a note
  unless the endpoint is remote and unthrottled.
- Login: different errors for "no such user" and "wrong password" reveal which users exist. That is
  a note.
- Session or token not invalidated on logout or password change: a note, HIGH for admin sessions.

## JWT

- `alg: none` accepted, or the algorithm taken from the token header (the HS/RS confusion).
  Fix: pin the algorithm in verify. CRITICAL.
- Decoding without verifying: `jwt.decode(token, options={"verify_signature": False})`,
  `jsonwebtoken.decode` used where `verify` is needed. CRITICAL.
- A hard-coded or default signing secret (`"secret"`, `"changeme"`) in non-test code: CRITICAL.
- No expiry checked: a note.
