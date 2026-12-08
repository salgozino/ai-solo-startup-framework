# Web: XSS, CSRF, redirects, SSRF, cookies, CORS

## XSS

Sinks that interpret HTML or script:

- DOM: `innerHTML`, `outerHTML`, `insertAdjacentHTML`, `document.write`, `eval`, `new Function`,
  `setTimeout(string)`, `location = x` / `href = x` with `javascript:`, jQuery `$(x)`/`.html(x)`
- React: `dangerouslySetInnerHTML`, `href={userUrl}` (javascript: URLs). Plain `{value}` is escaped:
  do not flag it.
- Vue `v-html`, Angular `bypassSecurityTrust*`, Svelte `{@html}`
- Server templates: Jinja2 with `|safe` or `autoescape=False`, `Markup(user)`; Go `text/template`
  producing HTML (use `html/template`), or `template.HTML(user)`; Express `res.send("<p>" + x)`

Safe: `textContent`, framework escaping, or a sanitizer (DOMPurify) when HTML must be allowed.
Payloads: `<img src=x onerror=alert(1)>`, `"><svg onload=alert(1)>`, `javascript:alert(1)` in
URL attributes. Stored XSS (saved and shown to other users) is HIGH. Reflected XSS is HIGH. Self-XSS
(only the user who typed it can see it) is a note.

## CSRF

Blocks when a state-changing endpoint (POST, PUT or DELETE that changes data) is authenticated by
a cookie and has no CSRF token, `SameSite=Lax/Strict`, or check of the Origin header. Not a block:
endpoints authenticated only by an `Authorization` header, or read-only GET endpoints.

## Open redirect

`redirect(request.args["next"])` with no check. Safe: allow only relative paths starting with a
single `/` (reject `//evil.com` and `/\evil.com`) or an allowlist of hosts. HIGH when it completes
a login or OAuth flow, otherwise a note.

## SSRF

The server fetches a URL that the user chooses: Python `requests.get(url)` and `urllib.request.urlopen`,
JS `fetch(url)` and `axios(url)`, Go `http.Get(url)`. HIGH when it can reach `127.0.0.1`,
`169.254.169.254` (cloud metadata), `10/8`, `172.16/12` or `192.168/16`. Safe: an allowlist of
hosts, or resolve the host and reject private and loopback addresses at connect time (otherwise
DNS rebinding gets around the check), and no redirects to other hosts. `file://` and `gopher://`
must be rejected. Payloads: `http://127.0.0.1:<port>/`, `http://169.254.169.254/latest/meta-data/`,
`http://[::1]/`, `http://2130706433/`.

## Cookies and sessions

Session cookies without `HttpOnly`, `Secure` (on HTTPS) or `SameSite` are a note on their own, and
part of a finding when they complete an XSS or CSRF path. A session id in the URL is HIGH.

## CORS

`Access-Control-Allow-Origin` reflecting any origin together with `Allow-Credentials: true` is HIGH.
`*` without credentials on public data is fine.
