Security audit of a change about to be merged. The change under review is given in your rules
(`git diff <merge base> <commit>`). Deliver reports only: DO NOT modify any code.

## Structure

- One security-lead per angle, each owning `security-audit/<angle>/`, with 3 independent
  security-auditors on the whole change:
  1. `injection`: SQL/NoSQL, command, template, eval, GraphQL/ORM query building
  2. `authz`: authentication, missing authorization checks, IDOR, privilege escalation
  3. `secrets-crypto`: committed credentials, secrets in logs or responses, weak crypto or
     randomness used for security
  4. `input-files-network`: path traversal, SSRF, unsafe deserialization, uploads, redirects
  5. `supply-chain-config`: new dependencies with known CVEs, CI/workflow and permission changes
- After all leads: a writer task owning `security-audit/REPORT.md`, depending on every lead, with an
  executive summary, findings by severity (introduced by the change vs pre-existing), the confidence
  of each (how many auditors agreed), what was not covered, and a merge recommendation:
  block / merge with fixes / OK.
- No review panels: the library's reviewers judge code or web citations, not findings.
- Drop an angle that the change clearly does not touch, and say so in the plan.

## Running code

Static analysis only: never run, build or install the code under review.
(Relax this only for a change you trust: "PoCs allowed with the runtime already installed, from /tmp".)

## Context

<What the change does, who calls this code and with what privilege, which inputs are untrusted,
how it is deployed. The auditors decide what crosses a trust boundary from this.>
