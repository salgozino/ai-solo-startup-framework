# Injection: SQL/NoSQL, OS commands, code and templates

The rule: data must never become code. Untrusted data can safely travel as a bound parameter,
as one argv element, or as template data. It is never safe concatenated into the code.

## SQL

| Language | Vulnerable | Safe |
|---|---|---|
| Python (sqlite3, psycopg, pymysql) | `cur.execute(f"... WHERE id={x}")`, `"..." + x`, `"... %s" % x`, `.format(x)` | `cur.execute("... WHERE id=?", (x,))` (sqlite3) / `%s` placeholder with a params tuple (psycopg) |
| Python (SQLAlchemy) | `text(f"...{x}")`, `session.execute("..." + x)` | `text("... :id")` with `{"id": x}`, ORM filters |
| JS/TS (pg, mysql2, sqlite) | `` query(`... ${x}`) ``, `"..." + x` | `query("... $1", [x])` / `?` with an array |
| JS/TS (knex, sequelize, prisma) | `knex.raw(`...${x}`)`, `sequelize.query("..."+x)`, `$queryRawUnsafe` | `knex.raw("?", [x])`, replacements, `$queryRaw` tagged template |
| Go (database/sql) | `db.Query("... " + x)`, `fmt.Sprintf` into the query | `db.Query("... WHERE id = $1", x)` / `?` |

Identifiers (table and column names, ORDER BY direction) cannot be bound. Checking them
against a fixed allowlist is safe; quoting or escaping by hand is not.

Payload: `' OR '1'='1` (rows that should not match come back), `1; DROP TABLE t--`, or
`' UNION SELECT ...`. Prove it against a scratch copy of the database.

## NoSQL (MongoDB)

Vulnerable: passing a request object straight into a filter (`find({user: req.body.user})`
when `user` can be `{"$ne": null}`), `$where` with strings. Safe: coerce to the expected type
(`String(x)`), reject objects, or use a schema validator. Payload: `{"user": {"$ne": null}}`.

## OS commands

| Language | Vulnerable | Safe |
|---|---|---|
| Python | `os.system(cmd)`, `subprocess.*(..., shell=True)` with input in the string, `os.popen` | `subprocess.run(["prog", x])` (list, no shell); `shlex.quote` only if a shell is unavoidable |
| JS/TS | `child_process.exec(\`prog ${x}\`)`, `execSync` with a string, `spawn(..., {shell: true})` | `execFile("prog", [x])`, `spawn("prog", [x])` |
| Go | `exec.Command("sh", "-c", "prog " + x)` | `exec.Command("prog", x)` |

Even in list form, input that begins with `-` can become an option (`git` with `--upload-pack=...`).
Add `--` before positional arguments or reject a leading `-`.

Payload: `x; id`, `$(id)`, `` `id` ``, `| id`. Check for the output of `id`.

## Code and templates

Sinks: Python `eval`, `exec`, `compile`, `pickle` (see deserialization), `yaml.load` without
`SafeLoader`, and Jinja2 `Template(user_string)` (server-side template injection, payload
`{{7*7}}` then `{{cycler.__init__.__globals__.os.popen('id').read()}}`). JS: `eval`,
`new Function`, `vm.runInContext` (not a sandbox), a string passed to `setTimeout`, and template
engines compiling user strings. Go: `text/template` with a user-controlled template; a
user-controlled `template.HTML` in `html/template`.

Safe: user input only as template data, never as the template; `ast.literal_eval` for Python
literals; `json.loads` for data.
