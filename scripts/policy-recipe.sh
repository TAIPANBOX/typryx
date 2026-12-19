#!/usr/bin/env bash
# The README's policy recipe for agents that manage network devices is written
# in wardryx's policy language, which this repository does not control. A key
# wardryx renamed or dropped would leave a recipe that wardryx refuses at load
# (it decodes policy files strictly), or, worse, one an operator copies from an
# older wardryx and believes holds. So every key the recipe writes must be a
# yaml field of wardryx's internal/policy/policy.go on main.
#
# POLICY_SOURCE_DIR names a local directory holding policy.go instead of
# reading it over HTTPS, which is how the teeth cases run offline. A recipe or
# a source that cannot be read is MEASURED NOTHING and fails.
set -euo pipefail
cd "$(dirname "$0")/.."

src="${POLICY_SOURCE_DIR:-}"
if [ -z "$src" ]; then
  src="$(mktemp -d)"
  trap 'rm -rf "$src"' EXIT
  url=https://raw.githubusercontent.com/TAIPANBOX/wardryx/main/internal/policy/policy.go
  curl -fsSL --retry 3 --max-time 30 -o "$src/policy.go" "$url" || {
    echo "MEASURED NOTHING: could not read $url" >&2
    exit 1
  }
fi

python3 - "$src/policy.go" README.md <<'PY'
import re, sys

def read(path):
    try:
        return open(path, encoding="utf-8").read()
    except OSError as e:
        sys.exit(f"MEASURED NOTHING: {e}")

policy, readme = read(sys.argv[1]), read(sys.argv[2])
fields = set(re.findall(r'yaml:"([a-z_]+)', policy))
if not fields:
    sys.exit("MEASURED NOTHING: no yaml field found in wardryx policy.go")

i = readme.find("### Agents that manage network devices")
if i < 0:
    sys.exit("MEASURED NOTHING: the README has no section for agents that manage network devices")
section = readme[i:]
j = section.find("\n## ", 1)
section = section if j < 0 else section[:j]
m = re.search(r"```yaml\n(.*?)```", section, re.S)
if not m:
    sys.exit("MEASURED NOTHING: the section holds no yaml block")
keys = re.findall(r"^\s*(?:- )?([a-z_]+):", m.group(1), re.M)
if not keys:
    sys.exit("MEASURED NOTHING: the recipe writes no key")
bad = sorted(set(k for k in keys if k not in fields))
if bad:
    print("FAIL: the recipe writes keys wardryx's policy does not have:", *bad, sep="\n  ", file=sys.stderr)
    sys.exit(1)
print(f"policy recipe: {len(set(keys))} keys, every one a field of wardryx's policy")
PY
