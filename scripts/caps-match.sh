#!/usr/bin/env bash
# The wardryx-proxy copies four limits from two repositories it does not
# control, and a copy that drifts is silent: the proxy would sign arguments
# wardryx then refuses, or drop arguments the broker would have sent whole.
#
#   proxy constant          source of truth
#   MaxToolArgumentsBytes   wardryx   internal/pdp/signal.go     MaxToolArgumentsBytes
#   MaxToolArgumentsBytes   tokenfuse crates/gateway/src/wardryx.rs TOOL_CALL_ARGUMENTS_CAP_BYTES
#   MaxSignals              wardryx   internal/pdp/signal.go     MaxSignals
#   wardryxBodyBytes        wardryx   internal/api/api.go        maxRequestBodyBytes
#   MaxBodyBytes            tokenfuse crates/gateway/src/mcpbroker.rs TOKENFUSE_MAX_BODY_BYTES default
#
# Both repositories are public; their main branches are read over HTTPS.
# CAPS_SOURCE_DIR names a local directory holding the four files instead
# (signal.go, api.go, wardryx.rs, mcpbroker.rs), which is how the teeth cases
# run offline. A file that cannot be read, or a value its pattern no longer
# finds, is MEASURED NOTHING and fails: a gate that cannot see its subject must
# not say OK.
set -euo pipefail
cd "$(dirname "$0")/.."

src="${CAPS_SOURCE_DIR:-}"
if [ -z "$src" ]; then
  src="$(mktemp -d)"
  trap 'rm -rf "$src"' EXIT
  base=https://raw.githubusercontent.com/TAIPANBOX
  for pair in \
    "signal.go wardryx/main/internal/pdp/signal.go" \
    "api.go wardryx/main/internal/api/api.go" \
    "wardryx.rs tokenfuse/main/crates/gateway/src/wardryx.rs" \
    "mcpbroker.rs tokenfuse/main/crates/gateway/src/mcpbroker.rs"; do
    set -- $pair
    curl -fsSL --retry 3 --max-time 30 -o "$src/$1" "$base/$2" || {
      echo "MEASURED NOTHING: could not read $base/$2" >&2
      exit 1
    }
  done
fi

python3 - "$src" internal/wardryxproxy/proxy.go <<'PY'
import os, re, sys

src, proxy = sys.argv[1], sys.argv[2]

def read(path):
    try:
        return open(path, encoding="utf-8").read()
    except OSError as e:
        sys.exit(f"MEASURED NOTHING: {e}")

def value(text, pattern, where):
    m = re.search(pattern, text, re.M)
    if not m:
        sys.exit(f"MEASURED NOTHING: {where}: pattern {pattern!r} found nothing")
    expr = m.group(1).strip()
    # Integer literals joined by << or *, computed left to right; nothing is
    # evaluated as code.
    if not re.fullmatch(r"\d+(\s*(<<|\*)\s*\d+)*", expr):
        sys.exit(f"MEASURED NOTHING: {where}: {expr!r} is not a plain size expression")
    tokens = re.findall(r"\d+|<<|\*", expr)
    n = int(tokens[0])
    for op, k in zip(tokens[1::2], tokens[2::2]):
        n = n << int(k) if op == "<<" else n * int(k)
    return n

p = read(proxy)
signal = read(os.path.join(src, "signal.go"))
api = read(os.path.join(src, "api.go"))
wrs = read(os.path.join(src, "wardryx.rs"))
broker = read(os.path.join(src, "mcpbroker.rs"))

pairs = [
    ("MaxToolArgumentsBytes", value(p, r"^\s*MaxToolArgumentsBytes\s*=\s*([^/\n]+)", proxy),
     "wardryx MaxToolArgumentsBytes", value(signal, r"^\s*MaxToolArgumentsBytes\s*=\s*([^/\n]+)", "wardryx signal.go")),
    ("MaxToolArgumentsBytes", value(p, r"^\s*MaxToolArgumentsBytes\s*=\s*([^/\n]+)", proxy),
     "tokenfuse TOOL_CALL_ARGUMENTS_CAP_BYTES", value(wrs, r"TOOL_CALL_ARGUMENTS_CAP_BYTES:\s*usize\s*=\s*([^;]+);", "tokenfuse wardryx.rs")),
    ("MaxSignals", value(p, r"^\s*MaxSignals\s*=\s*([^/\n]+)", proxy),
     "wardryx MaxSignals", value(signal, r"^\s*MaxSignals\s*=\s*([^/\n]+)", "wardryx signal.go")),
    ("wardryxBodyBytes", value(p, r"^\s*wardryxBodyBytes\s*=\s*([^/\n]+)", proxy),
     "wardryx maxRequestBodyBytes", value(api, r"maxRequestBodyBytes\s*=\s*([^/\n]+)", "wardryx api.go")),
    ("MaxBodyBytes", value(p, r"^\s*MaxBodyBytes\s*=\s*([^/\n]+)", proxy),
     "tokenfuse TOKENFUSE_MAX_BODY_BYTES default",
     value(broker, r'TOKENFUSE_MAX_BODY_BYTES"\)[^;]*?\.unwrap_or\(([^)]+)\)', "tokenfuse mcpbroker.rs")),
]
bad = [f"{ours} = {a} in the proxy, {theirs} = {b}" for ours, a, theirs, b in pairs if a != b]
if bad:
    print("FAIL: the proxy's copy of a limit drifted from its source:", *bad, sep="\n  ", file=sys.stderr)
    sys.exit(1)
print(f"caps match: {len(pairs)} limits equal to wardryx's and tokenfuse's own")
PY
