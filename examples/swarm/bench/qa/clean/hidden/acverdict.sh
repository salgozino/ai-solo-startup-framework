# The verdict QA_REPORT.md gives criterion AC$1: the first PASS or FAIL from the line that
# starts with it (after Markdown marks: # | * > - and spaces) up to the next criterion's line.
# Works for "AC2: FAIL ...", table rows, and a heading with the status lines below it.
awk -v ac="AC$1" '
  { head = "^[#|*> \t-]*"; isac = $0 ~ (head "AC[0-9]+([^0-9]|$)"); mine = $0 ~ (head ac "([^0-9]|$)") }
  found && isac && !mine { found = 0 }
  !found && mine { found = 1 }
  found && match($0, /(^|[^A-Za-z])(PASS|FAIL)([^A-Za-z]|$)/) {
    s = substr($0, RSTART, RLENGTH); gsub(/[^A-Z]/, "", s); print s; exit
  }
' QA_REPORT.md
