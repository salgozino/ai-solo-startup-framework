# Files and paths: traversal, archive extraction, uploads

## Path traversal

Joining is not containment. All of these follow `../` or replace the base with an absolute
path:

- Python: `os.path.join(base, name)` (an absolute `name` discards `base`), `open(base + name)`,
  `pathlib.Path(base) / name`
- JS/TS: `path.join(base, name)`, `path.resolve(base, name)`, `fs.readFile(base + name)`
- Go: `filepath.Join(base, name)` (cleans, but `..` still climbs out)

Safe: resolve the result, then check that it stays under the resolved base:

- Python: `p = (Path(base).resolve() / name).resolve(); p.is_relative_to(Path(base).resolve())`
  (Python 3.9 and later; otherwise compare `os.path.commonpath`)
- JS/TS: `const p = path.resolve(base, name); if (!p.startsWith(path.resolve(base) + path.sep)) reject`
- Go: `os.Root` / `OpenInRoot` (Go 1.24+), or `filepath.Rel(base, p)`, rejecting a result that
  starts with `..`; `filepath.IsLocal(name)` for a simple check

`startsWith(base)` without the separator is wrong: `/data-evil` starts with `/data`. Stripping
`../` once is wrong: `....//` survives it. Symlinks inside the base can still point out; that
matters when users can create files there.

Payloads: `../../../../etc/passwd`, `/etc/passwd`, `..%2f..%2fetc%2fpasswd` when the code
decodes the URL itself, `....//....//etc/passwd`. Severity: CRITICAL if any file can be read or
written, HIGH if the escape stays inside a directory tree that should be private.

## Archive extraction (zip slip)

Python `tarfile.extractall` without `filter="data"` (Python 3.12+) and `zipfile` entry names used
as paths; JS `adm-zip` and `unzipper` writing `entry.path` unchecked; Go `archive/zip` and
`archive/tar` names passed to `filepath.Join`. Check every entry name with the containment check
above, and reject symlink entries.

## Uploads

Blocks when: the client-supplied filename is used as the stored path (traversal), the upload goes
to a directory that is executed or served (PHP, the static root), or there is no size limit on a
public endpoint. Not a block on its own: content-type checks that only look at the extension, for
files that are never executed or rendered.

## Temporary files

`tempfile.mktemp` (Python) and fixed predictable names in /tmp are a race on shared machines.
Use `tempfile.mkstemp`/`NamedTemporaryFile`, `fs.mkdtemp`, or `os.CreateTemp`. It is usually a
note, not a block, for a single-user tool.
