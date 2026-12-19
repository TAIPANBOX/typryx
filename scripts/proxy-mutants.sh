#!/usr/bin/env bash
# Named mutants of the wardryx-proxy's decision path (typryx#55, #22), each with
# the test that must kill it. Every named test is run on the unchanged tree
# first and must pass; then each mutant is planted alone, its test must fail ON
# AN ASSERTION (a build failure or a panic does not count as a kill), and the
# file is restored from memory before the next one.
#
# MUTANTS names a subset by id (space separated), which is how a teeth case
# runs one mutant. An anchor that is not found exactly once is STALE and fails:
# a mutant that cannot be planted kills nothing.
set -euo pipefail
cd "$(dirname "$0")/.."

python3 - "${MUTANTS:-}" <<'PY'
import io, subprocess, sys

P = "internal/wardryxproxy/proxy.go"
MUTANTS = [
    ("M55-1", "the signals member is never looked up in another case", P,
     '\tif _, ambiguous := canonicalKey(obj, "signals"); ambiguous {\n\t\treturn notSigned("ambiguous_signals")\n\t}\n', "",
     "TestASignalsKeyInAnotherLetterCaseKeepsTheCallersOwnSignals"),
    ("M55-2", "two signals members that differ in case are signed anyway", P,
     'canonicalKey(obj, "signals"); ambiguous {', 'canonicalKey(obj, "signals"); ambiguous && false {',
     "TestTwoSignalsKeysDifferingInCaseAreNotSignedAndGoOnUntouched"),
    ("M55-3", "a member in another case is found but never renamed", P,
     "\t\tif keys[0] != key {", "\t\tif false && keys[0] != key {",
     "TestASignalsKeyInAnotherLetterCaseKeepsTheCallersOwnSignals"),
    ("M55-4", "run_id is read only in its own spelling", P,
     'if _, ambiguous := canonicalKey(obj, "run_id"); !ambiguous && json.Unmarshal', "if json.Unmarshal",
     "TestARunIDKeyInAnotherLetterCaseIsTheRunTheAskCarries"),
    ("M55-5", "two run_id members that differ in case are read anyway", P,
     '!ambiguous && json.Unmarshal(obj["run_id"]', '(!ambiguous || true) && json.Unmarshal(obj["run_id"]',
     "TestARunIDKeyInAnotherLetterCaseIsTheRunTheAskCarries"),
    ("M22-1", "the proxy rewrites the backend's class", P,
     "\tvalue, ok := res.Answer.(string)\n", '\tvalue, ok := res.Answer.(string)\n\tif value == "reversible_change" {\n\t\tvalue = "destructive"\n\t}\n',
     "TestARouterChangeClassedReversibleIsSignalledAsTheBackendAnsweredIt"),
]
want = set(sys.argv[1].split())
chosen = [m for m in MUTANTS if not want or m[0] in want]
if want and len(chosen) != len(want):
    sys.exit(f"unknown mutant id(s): {sorted(want - {m[0] for m in MUTANTS})}")

def run(test):
    r = subprocess.run(["go", "test", "-v", "-count=1", "-run", f"^{test}$", "./internal/wardryxproxy/"],
                       capture_output=True, text=True)
    return r.returncode, r.stdout + r.stderr

for test in sorted({m[5] for m in chosen}):
    rc, out = run(test)
    if rc != 0 or "--- PASS" not in out:
        sys.exit(f"the unchanged tree fails {test}:\n{out}")

survived = 0
for mid, what, path, old, new, test in chosen:
    orig = io.open(path, encoding="utf-8").read()
    if orig.count(old) != 1:
        sys.exit(f"STALE: {mid} anchor found {orig.count(old)} times in {path}")
    try:
        io.open(path, "w", encoding="utf-8").write(orig.replace(old, new))
        rc, out = run(test)
    finally:
        io.open(path, "w", encoding="utf-8").write(orig)
    if rc != 0 and "--- FAIL" in out and "panic:" not in out and "[build failed]" not in out:
        print(f"killed    {mid} {what} -> {test}")
    else:
        survived += 1
        why = "build failed" if "[build failed]" in out else "panic" if "panic:" in out else "passed"
        print(f"SURVIVED  {mid} {what} -> {test} ({why})", file=sys.stderr)
if survived:
    sys.exit(f"{survived} of {len(chosen)} mutants survived")
print(f"proxy mutants: {len(chosen)} of {len(chosen)} killed on an assertion")
PY
