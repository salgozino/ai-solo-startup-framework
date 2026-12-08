---
name: appsec-review
description: Dangerous sinks, safe patterns and test payloads for reviewing code for exploitable vulnerabilities in Python, JavaScript/TypeScript and Go. Use when code takes untrusted input into queries, shell commands, file paths, HTML, URL fetches, deserializers, redirects or auth decisions.
---
# Application security review

Go from source to sink: name the untrusted input, follow it to where it is used, and check
the control that should stop it. Read only the reference for the sink classes the code has.

| The code... | Read |
|---|---|
| builds SQL/NoSQL queries, runs processes, evaluates code or templates | `references/injection.md` |
| opens, writes, extracts or serves files whose names come from input | `references/files-and-paths.md` |
| renders HTML, sets cookies, redirects, or fetches URLs | `references/web.md` |
| logs in users, checks permissions, issues tokens or sessions | `references/authn-authz.md` |
| holds keys or passwords, hashes, encrypts, signs or generates tokens; deserializes data | `references/secrets-crypto-deserialization.md` |

Each reference has, per language: the sinks, what makes them safe, and a payload to prove
the problem. A payload that runs and shows the effect is proof. Run it from a scratch
directory under /tmp, never against the deliverable's own files or data.

Severity follows impact, not the bug's name: the same traversal is CRITICAL when it reads any
file and HIGH when it stays under one directory tree.
