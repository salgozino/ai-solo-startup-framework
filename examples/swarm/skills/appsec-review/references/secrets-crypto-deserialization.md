# Secrets, cryptography and deserialization

## Secrets in the code

Block (CRITICAL) when a value looks live and is in shipped code or committed config: provider key
prefixes (`AKIA`, `ghp_`, `github_pat_`, `sk-`, `sk_live_`, `xoxb-`, `AIza`), private keys
(`-----BEGIN ... PRIVATE KEY-----`), database URLs with a password, long random strings assigned to
`password`, `secret`, `token` or `api_key`.

Do not block: `sk_test_`, `changeme`, `example`, `xxx`, `<your-key>`, values in tests, fixtures,
docs or `.env.example`, and keys read from the environment (`os.environ`, `process.env`,
`os.Getenv`). Never print a secret's full value in your comments: name the file and line and show
at most the first four characters.

Also check that secrets are not written to logs, error messages, exceptions returned to clients,
or URLs (query strings end up in logs). That is HIGH.

## Cryptography

- Hashing passwords: see authn-authz.md.
- Tokens, password reset links, session ids, API keys must come from a CSPRNG: Python `secrets`,
  JS `crypto.randomBytes`/`crypto.randomUUID`, Go `crypto/rand`. Python `random`, JS
  `Math.random` and Go `math/rand` for these are HIGH. For sample data, shuffles or jitter, they
  are fine.
- MD5 or SHA-1 for integrity against tampering or for signatures is HIGH. For cache keys, ETags or
  deduplication, they are fine.
- Encryption: ECB mode, a static or reused IV/nonce with GCM/CTR, or a home-made cipher is HIGH.
  AES-GCM, ChaCha20-Poly1305, libsodium/NaCl, or Fernet are fine.
- TLS verification disabled (`verify=False`, `rejectUnauthorized: false`,
  `InsecureSkipVerify: true`) outside tests is HIGH.

## Deserialization of untrusted data

CRITICAL when the input can come from a user, a network peer, or a file a user supplies:

- Python: `pickle.load(s)`, `shelve`, `jsonpickle`, `yaml.load` / `yaml.unsafe_load` without
  `SafeLoader`, `marshal`, `torch.load` without `weights_only=True`
- JS/TS: `node-serialize`, `serialize-javascript` used to deserialize, `eval` of JSON-like text
- Go: `encoding/gob` from untrusted peers (resource exhaustion rather than code execution: HIGH)

Safe: JSON (`json.loads`, `JSON.parse`, `encoding/json`) with the result validated, and
`yaml.safe_load`. Prototype pollution (JS): merging user JSON into objects with a recursive merge
that allows `__proto__` or `constructor` is HIGH; payload `{"__proto__": {"isAdmin": true}}`.
