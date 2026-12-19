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
     '\tcanonicalKey(obj, "signals")\n', "",
     "TestASignalsKeyInAnotherLetterCaseKeepsTheCallersOwnSignals"),
    ("M55-2", "two top-level members equal in letter case are rewritten anyway", P,
     "\tif !ok || foldTwice(top) {", "\tif !ok {",
     "TestAnyTwoMembersEqualInLetterCaseGoOnUntouchedOnEveryPath"),
    ("M55-3", "a member in another case is found but never renamed", P,
     "\t\tif keys[0] != key {", "\t\tif false && keys[0] != key {",
     "TestASignalsKeyInAnotherLetterCaseKeepsTheCallersOwnSignals"),
    ("M55-4", "run_id is read only in its own spelling", P,
     '\tcanonicalKey(obj, "run_id")\n', "",
     "TestARunIDKeyInAnotherLetterCaseIsTheRunTheAskCarries"),
    ("M55-5", "two members equal in letter case inside the tool call are rewritten anyway", P,
     "ok && foldTwice(inner) {", "ok && foldTwice(inner[:0]) {",
     "TestTwoMembersEqualInLetterCaseInsideTheToolCallGoOnUntouched"),
    ("M55-6", "something after the decide object is ignored", P,
     "\tif trailing {\n\t\treturn ReasonTrailingData", "\tif false {\n\t\treturn ReasonTrailingData",
     "TestADecideBodyWithSomethingAfterItGoesOnUntouchedAndIsCounted"),
    ("M55-7", "a large body with two members equal in letter case is shortened anyway", P,
     'if unreadable(res.Body, false) != "" {', "if false {",
     "TestALargeBodyWithTwoMembersEqualInLetterCaseIsRefused"),
    ("M55-8", "names are compared byte for byte, not folded", P,
     "for f := unicode.SimpleFold(r); f != r;", "for f := r; f != r;",
     "TestAnyTwoMembersEqualInLetterCaseGoOnUntouchedOnEveryPath"),
    ("M55-9", "an ambiguous body is counted as a decision whatever its tool call", P,
     "\t\tif anyNamedCall(first) {", "\t\tif true {",
     "TestAnAmbiguousBodyWithNoNamedToolCallIsNotCountedAsADecision"),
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
