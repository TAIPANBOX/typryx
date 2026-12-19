<div align="center">

![typryx: typed answers with a probability, for an agent stack that has to show its work](docs/banner.svg)

# typryx

Typed answers with a probability, for an agent stack that has to show its work: a
question in, a choice, a score, or a yes/no (called `noul` here) out, reachable over
HTTP and MCP, with what leaves the box, what it costs, and what it claims all governed
and recorded.

[![ci](https://github.com/TAIPANBOX/typryx/actions/workflows/ci.yml/badge.svg)](https://github.com/TAIPANBOX/typryx/actions/workflows/ci.yml)
![Go 1.27](https://img.shields.io/badge/Go-1.27-4493f8)
![one direct dependency](https://img.shields.io/badge/direct%20dependency-one-2dd4bf)
![license Apache 2.0](https://img.shields.io/badge/license-Apache--2.0-9aa7b8)
![tests](https://img.shields.io/badge/tests-1247-brightgreen)

</div>

![Your agent, optionally through the tokenfuse MCP broker, reaches typryx's five stages (door, template, egress filter, hourly cap, backend); the answer and its record come back](docs/hero.svg)

typryx is an OPTIONAL add-on to the TAIPANBOX agent-governance stack. A customer who
does not add it runs exactly the stack they ran before. One who does gets a small
service that answers a typed question with a probability, reachable over HTTP and MCP.

## What it is, in one question

Agents already ask each other, and their models, yes/no and which-one questions in
prose, and prose does not thread through a policy. "Is this task done?" answered as a
paragraph cannot be thresholded, cannot be capped, and cannot be scored later against
what actually happened. A typed answer with a probability can be all three: a policy
can compare it to a number, an operator can see what it cost, and a later truth can be
checked against the exact question that was asked.

## Why add it

Each of these is something built in this repository, not a claim about a future one:

- **A typed answer with a probability, not a sentence.** `choice`, `score`, or `noul`
  (yes/no), with a probability for every option and the highest one served as the
  answer, derived from the distribution itself and never taken from what the backend
  claims outright.
- **Only the fields a template names leave the process.** Measured: asking
  `eval.outcome_met` with a state carrying `user_email` and, separately, `customer_iban`
  in a state of five fields, neither ever reached the backend or the record; the answer
  reports how many fields were held back.
- **Every answer and refusal is on a tamper-evident record**, carrying a SHA-384 of what
  was actually sent, never the state itself.
- **A spend cap is on by default**: a finite hourly call limit, counted only against
  calls that got past the door, the template lookup, and the egress filter.
- **The model is a swappable backend, and the templates are the contract.** `stub` is
  free and deterministic, for tests and demos; `openai-logprobs` asks any
  OpenAI-compatible server (a local Ollama, vLLM, llama.cpp, or a cloud endpoint) for its
  own token probabilities. Jev (TypeSafe AI, under the name "typed-decision models") is a
  later, paid backend behind the same interface, not the point of the service.
- **A later truth is recorded against the exact question that was asked**, by the
  template's own content digest, never against whatever the template says today.

No claim here is about how fast, cheap, or accurate any vendor's model is; see
[What it will not do](#what-it-will-not-do).

## Install

With Go 1.27:

```sh
go install github.com/TAIPANBOX/typryx/cmd/typryx@v0.7.1
```

Or from a clone, which also gives you the example templates:

```sh
git clone https://github.com/TAIPANBOX/typryx && cd typryx
go build ./cmd/typryx
./typryx templates check examples/templates
```

Or with Docker, from the published image (linux/amd64 and linux/arm64, signed by
digest with keyless cosign, build provenance attested; no `latest` tag, pin the version):

```sh
docker run --rm -p 4320:4320 \
  -e TYPRYX_BACKEND=stub -e TYPRYX_KEYS='k1=agent://demo.example/tester' \
  ghcr.io/taipanbox/typryx:v0.7.1
```

Measured 2026-10-14, pulled on a development Mac (Apple Silicon): the published `v0.4.1`
image is **16.8 MB** (16,769,832 bytes) and boots with `version=v0.4.1` and five templates.

Measured 2026-10-04, pulled on a development Mac (Apple Silicon): the published `v0.4.0`
image is **16.8 MB** (16,764,943 bytes) and boots with `version=v0.4.0` and five templates.

Measured 2026-09-30, pulled on a development Mac (Apple Silicon): the published `v0.3.0`
image is **16.6 MB** and reports `version=v0.3.0`. With the stub backend,
`TYPRYX_LEDGER_DIR` and `TYPRYX_TRAINING_DIR` set, it logged `training_log=<dir>` at boot,
answered an ask that carried an extra `customer_email`, recorded a truth posted to
`/v1/outcome`, and `typryx export --training` inside the container wrote one row whose
`state` held only the template's two fields and whose `label` was the posted truth; the
training directory was `0700`, the file `0600`, and no line contained the email. The
`v0.2.0` image (2026-09-26) was the same size and, with `TYPRYX_BACKEND=stub` alone,
refused to start with exit 1.

To build it yourself instead: `docker build -t typryx:dev .`

Measured 2026-09-25 on a development Mac (Apple Silicon, Docker Desktop): a local `typryx:dev` build is **15.7 MB**; with
`TYPRYX_BACKEND=stub` and `TYPRYX_KEYS` set it answers `/healthz` and a real
`POST /v1/ask`; run with `TYPRYX_BACKEND=stub` alone, no keys, against the image's own
wide default bind (`TYPRYX_ADDR=0.0.0.0:4320`), it refuses to start with exit 1, naming
`TYPRYX_KEYS` and `TYPRYX_ALLOW_OPEN_BIND`: the open-bind refusal matrix working exactly
as it does outside a container.

## Where your data goes

`TYPRYX_BACKEND` is required, with no default, so a data mode is never chosen by
accident. There are three:

- **Without typryx.** The rest of the stack runs exactly as it did before typryx was
  added; nothing here changes anything.
- **typryx with a local model** (`TYPRYX_BACKEND=openai-logprobs`, pointed at a model
  server in your own infrastructure, for example Ollama or vLLM on your own machines).
  No data leaves that infrastructure. Measured this way 2026-09-25, against a local
  Ollama serving `qwen2.5:3b` and `qwen2.5:7b`; see [Local model
  backend](#local-model-backend).
- **typryx with a hosted model** (`openai-logprobs` pointed at a hosted
  OpenAI-compatible API, or `jev`). Only the fields a template's `fields` names leave
  the box, to a named third party that processes them under its own terms;
  `held_back_fields` in every answer counts what did not leave, and the record keeps a
  SHA-384 of what did, never the data itself. Choosing a hosted backend adds a data
  processor to your stack, with its own jurisdiction, retention, and agreement; for a
  regulated organisation, that choice belongs to its compliance function, not to
  whoever sets an environment variable. TypeSafe's terms were read by this project on
  2026-09-30 (the Master Customer Agreement at typesafe.ai/legal/mca, last updated
  2026-09-23, and the Data Processing Addendum at typesafe.ai/legal/data-processing,
  last updated 2026-04-24); what was found, not legal advice: TypeSafe commits not to
  train on customer data without consent; neither document states a retention period
  or where data is hosted; the DPA uses the EU Standard Contractual Clauses with the
  UK addendum under Irish law, while the agreement itself is under California law; and
  the agreement forbids using the service's output for model distillation or to build a
  similar or competing product, so Jev's answers must never become training labels for
  another model. Terms change; an operator must still read the current ones before
  setting `TYPRYX_BACKEND=jev`. See [Jev backend](#jev-backend) and [What it will not
  do](#what-it-will-not-do).
- **The training log** (`TYPRYX_TRAINING_DIR`, off by default). Optional, and not a
  fourth place your data goes: when you set it, every answered question also appends
  one line to a file on your own disk, holding the fields the template let through and
  nothing a backend said. It stays there, under your directory, readable by its owner
  only, until you export it or delete it. Unset, nothing is written and no directory is
  created. See [Your own model, trained on your own
  questions](#your-own-model-trained-on-your-own-questions).
- **`TYPRYX_BACKEND=stub`** sends nothing anywhere: deterministic, free, and only for
  tests and demos.

The example templates in `examples/templates` name only the minimum fields a judge
needs, never a field that identifies a person or a customer; `scripts/templates-load.sh`
gates that in CI and on every push (CLAUDE.md invariant 28).

The five starter templates:

| Template | Type | Fields | Asks |
|---|---|---|---|
| `eval.outcome_met` | noul | `task`, `final_answer` | was the task's outcome met |
| `eval.answer_quality` | score | `task`, `final_answer` | how complete is the answer, 0 to 3 |
| `request.complexity` | choice | `prompt` | which router class a prompt belongs to |
| `triage.anomaly_class` | choice | `anomaly`, `recent_changes` | what caused a cost or usage anomaly |
| `action.risk_class` | choice | `tool`, `arguments`, `target` | `read_only`, `reversible_change`, `destructive`, `external_send` or `financial`, for a pending tool call |

`action.risk_class` is word for word the question typryx-evalset's family 5 was measured
on (CLAUDE.md invariant 39), so a risk signal built on it is as good as that measurement
and no better. It sends the tool name, its arguments and its target, so an operator who
points it at a hosted model sends those three fields to that processor: choose the
backend with that in mind.

## Connect it

![Ways to connect: Claude Code, tokenfuse's MCP broker, and plain curl, each measured](docs/connect.svg)

`typryx connect <target>` prints ready-to-paste configuration for one client and
nothing else, and never prints a real key: it prints `${TYPRYX_KEY}` (or the name given
to `--key-env`) and says where to set it.

**Claude Code, or any MCP client speaking Streamable HTTP:**

```sh
typryx connect claude-code
```

```
claude mcp add --transport http typryx http://127.0.0.1:4320/mcp --header "X-Typryx-Key: ${TYPRYX_KEY}"

{"mcpServers":{"typryx":{"type":"http","url":"http://127.0.0.1:4320/mcp","headers":{"X-Typryx-Key":"${TYPRYX_KEY}"}}}}
```

Measured 2026-09-25 with Claude Code 2.1.270 (headless, this generated `.mcp.json`):
`tools/list` returned typryx's tools, `mcp__typryx__ask` on `eval.outcome_met` answered
`noul` 0.131 (`probabilities: {false: 0.869, true: 0.131}`, `backend: stub`,
`held_back_fields: 1`), and typryx's journal wrote one `typed_answer` under
`agent://demo.example/claude-code`; an extra `api_token` field in the state never
reached the record. Claude Code's own first request is `server/discover` (a newer
protocol), which typryx does not implement; Claude Code falls back to `initialize` on
the resulting error and proceeds normally, observed on this run.

That confirmed run followed a real defect a client, not typryx's own test suite, found
first: before commit `badc790`, `tools/list` answered a tool with no required arguments
with `"required":null` (a nil Go slice marshals as JSON `null`), and Claude Code silently
dropped typryx's entire tool list rather than reporting an error. typryx's own MCP tests
were all green at the time. Fixed and covered by
`TestEveryToolSchemaIsValidJSONSchemaForStrictClients`.

**tokenfuse's MCP broker, as a named upstream:**

```sh
typryx connect tokenfuse
```

```
TOKENFUSE_MCP_UPSTREAMS=typryx=http://127.0.0.1:4320/mcp
```
a caller picks it with `X-Fuse-Mcp-Upstream: typryx`.

**The broker forwards a brokered call with only a content-type header**: no
credential, no agent identity (`tokenfuse crates/gateway/src/mcpbroker.rs`). On
`tools/call` it does resolve a `{{secret:NAME}}` handle anywhere inside `params`,
`_meta` included, from its own vault, before forwarding. `TYPRYX_ACCEPT_KEY_IN_META=1`
(off by default) lets typryx read its own credential from exactly that place: a
`tools/call` with no `X-Typryx-Key` header may carry it at
`params._meta["typryx/key"]` instead, resolved through the same credential check a
header goes through. `initialize` and `tools/list` still need no credential either
way, since neither reaches a backend or names an agent; `ask`, `ask_freeform` and
`list_questions` stay authenticated in every case, and a header, when one is present,
is always the one used, with the `_meta` entry stripped from the request either way
before anything downstream ever sees it. `typryx connect tokenfuse` prints the whole
configuration:

```
TOKENFUSE_MCP_SECRETS=typryx_key=${TYPRYX_KEY}
TOKENFUSE_MCP_SECRET_SCOPES=typryx_key=agents:agent://demo.example/support-bot
TYPRYX_ACCEPT_KEY_IN_META=1
```
and a client-side `tools/call` example carrying the handle, never a real key:
`"_meta":{"typryx/key":"{{secret:typryx_key}}"}`.

Measured 2026-09-25 (typryx on loopback with no keys, tokenfuse's `mcp-broker` built
from `TAIPANBOX/tokenfuse` main `9bbbfc1`, `TOKENFUSE_MCP_KEYS=brokerkey:support-bot`): a
client sending `x-fuse-key: brokerkey` and `X-Fuse-Mcp-Upstream: typryx` got
`tools/list` (`ask`, `list_questions`) and a real `ask` answer, `customer_iban` in the
state held back and never reaching the backend; an unknown upstream name was refused
(`-32005 unknown mcp upstream`); tokenfuse recorded one `tool_call` event under
`agent://demo.example/support-bot`. That run, and phase G1's own `main`, both predate
`TYPRYX_ACCEPT_KEY_IN_META`; its own tests are listed in
[What is checked, and how](#what-is-checked-and-how).

tokenfuse is not changed for typryx, by decision: it runs exactly as it does without
typryx, and typryx joins it by the broker configuration above and nothing else. The
agent behind a brokered call is named on typryx's own journal now, when
`TYPRYX_ACCEPT_KEY_IN_META` is on and the broker's vault carries the credential;
without it, or for any call that skips `_meta` regardless (a client-side header, a
plain curl), the agent is on tokenfuse's own record instead, and typryx's journal
still counts the call as `skipped_no_agent`.

**Plain HTTP:**

```sh
typryx connect curl
```

prints one `/v1/ask` and one `/v1/outcome` example, ready to run against a live
deployment.

**stack-single, stack-up, and stack-k8s** each carry an opt-in typryx entry; see
[Status](#status).

## Connect it to Wardryx

`typryx wardryx-proxy` is a small reverse proxy that sits between a caller and
[wardryx](https://github.com/TAIPANBOX/wardryx), and is how a risk signal reaches wardryx's
`hold_if_signal` rule without wardryx knowing typryx exists. Wardryx stays generic: it reads
`signals` on `/v1/decide` and nothing else about where they come from, so a deployment without
this proxy runs the identical wardryx and `hold_if_signal` simply never fires.

```
tokenfuse MCP broker  ->  typryx wardryx-proxy  ->  wardryx
                              |
                              +-- asks typryx's own service, in-process (action.risk_class)
```

It forwards every request to wardryx unchanged: method, path, query, headers (the
`Authorization` header included) and body, and the response comes back untouched. The
`Authorization` header is the caller's own key, the enforcement point's, which wardryx needs to
bind the agent it is asked about to that caller; the proxy keeps no key of its own, and its
transport connects to wardryx's address and to no other (CLAUDE.md invariant 43). The one
exception is `POST /v1/decide` whose JSON body carries a `tool_call` with a `name` and whose
`arguments_truncated` is not true. For that, typryx is asked, in the proxy's own process and
through the same service layer `typryx serve` runs (so the template's egress filter, the
hourly and daily caps, the ledger and the journal all apply), what risk class the call is,
from `tool`, `arguments` and `target` only. If it answers in time with a valid choice, one
signal `{name: "action.risk_class", value, probability, source: "typryx", answer_id}` is
appended to the request's `signals` and the modified body is forwarded. An error, a timeout,
`unanswered`, a refusal or a cap forwards the original bytes untouched, except for the rule on
arguments over wardryx's cap and the 413 for a decide body too large to forward (see [Arguments
over wardryx's cap](#arguments-over-wardryxs-cap)). A call whose arguments
were truncated is never asked about: classifying a tool name alone would be a guess dressed as
an answer. The proxy counts each such call in its stats as `skipped:arguments_truncated`, exactly. It
logs the skip with the reason and no argument: the first at once, then at most one line every
ten seconds, each saying how many skips it held back since the line before, so a burst cannot
flood the log. Wardryx can turn a signal into a
hold and into nothing else, so a wrong signal costs a person a delay and cannot cost anything
else. A missing signal is a different matter, and whether it holds a call is wardryx's policy:
without a wardryx policy option, `when_absent: hold`, a `hold_if_signal` rule does not hold a
call that has no signal, so that call goes on to the rest of the policy. Until an operator sets
that option, a truncated call, a cap, a timeout or an unanswered ask reaches wardryx without a
signal and passes the signal rules.

Point the caller at the proxy instead of wardryx. For tokenfuse that is the variable its
wardryx client reads (`TOKENFUSE_WARDRYX_URL`, in `crates/gateway/src/wardryx.rs`); keep
`TOKENFUSE_WARDRYX_KEY` as it is, since the bearer is forwarded to wardryx as received. If the
proxy cannot reach wardryx it answers 502, and tokenfuse's own `TOKENFUSE_WARDRYX_FAILMODE`
decides what that means (`closed` refuses the call). Requests that carry no `tool_call` (the
per-model-call decisions) are forwarded as they are and cost nothing extra.

```sh
TYPRYX_BACKEND=jev TYPRYX_JEV_KEY_FILE=/run/secrets/jev \
TYPRYX_TEMPLATES=/etc/typryx/templates \
TYPRYX_PROXY_UPSTREAM=http://wardryx:8090 \
typryx wardryx-proxy          # listens on 127.0.0.1:4330
```

The proxy's own settings are `TYPRYX_PROXY_ADDR` (loopback by default; a non-loopback bind with
no `TYPRYX_KEYS` is refused unless `TYPRYX_ALLOW_OPEN_BIND=1`, as for the service),
`TYPRYX_PROXY_UPSTREAM` (required), `TYPRYX_PROXY_ASK_TIMEOUT_MS` (default 500, the most a slow
typryx may add to a decision; see [How long an ask may take](#how-long-an-ask-may-take)), `TYPRYX_PROXY_TEMPLATE` (default `action.risk_class`) and `TYPRYX_PROXY_METRICS_ADDR` (unset, no metrics listener). Every
other `TYPRYX_*` variable means what it means for `typryx serve`, including the backend, the
caps and `TYPRYX_EVENTS`. With `TYPRYX_KEYS` set the proxy requires an `X-Typryx-Key` header
on every request and never forwards it; the journal's agent comes from that credential, as
always, so without keys the asks are answered but not journaled under an agent. The journal
records each ask the way it records any answer: the answer id and a SHA-384 of what was sent,
never the arguments, and the `Authorization` header is never logged or recorded.

What a paid backend costs: every eligible decide request is one ask, because the proxy cannot
know which policies read the signal. Keep the hourly cap (`TYPRYX_MAX_CALLS_PER_HOUR`, default
1000) and set `TYPRYX_MAX_USD_PER_DAY` when the backend is priced; a spent cap simply stops
signals being added.

### Arguments over wardryx's cap

Wardryx refuses a tool call whose arguments are over 12 KiB with a 400, and tokenfuse's broker
never sends one: over 12 KiB of compact JSON it sends the call with no `arguments` and with
`arguments_truncated: true`. The proxy applies the same rule to a call that reaches it with its
arguments whole, so a call behaves the same whichever way it came. Arguments over 12 KiB as
compact JSON are dropped whole (never cut, since half a JSON document is not a document), the
call is marked `arguments_truncated`, typryx is not asked about it, and it is counted as
`skipped:arguments_over_cap` and logged with the reason and no argument, rate limited like the
truncated skip. Arguments over 12 KiB only because of their whitespace are sent compact, as the
broker sends them. Wardryx then decides the call by name and by its `hold_if_signal` rules,
exactly as for a call the broker cut: with `when_absent: hold` it is held for a person, and
without it the call passes the signal rules on both paths. A call marked `arguments_truncated:
true` that still carries its arguments, which wardryx refuses with a 400, has the arguments
taken out, so it too reaches wardryx as the broker sends a cut call.

To see the arguments of a large call at all, the proxy accepts a decide body up to 16 MiB (the
broker's own default body bound) rather than wardryx's 1 MiB, without holding it in memory: a
body up to 1 MiB and 64 KiB is read whole, and a larger one is scanned as it arrives, keeping at
most that much of the rest of the body plus 12 KiB of the arguments, whatever their size. Such
a body goes on to wardryx under the same rule as a small one, sent compact as the broker sends
its own. The scan checks the whole body as JSON, dropped arguments included, so a malformed body
is never repaired into one wardryx would accept. A decide body is refused at once with a 413 and never forwarded, the answer wardryx
would give it, when it is over 16 MiB, is not a single JSON object, or is over 1 MiB and 64 KiB
and either has no tool call with a name and arguments for the rule to apply to, or is still
over that size once its arguments and whitespace are taken out. When the proxy adds a signal it re-encodes the
body without HTML escaping, so the arguments the caller sent keep their size.

The four limits (12 KiB of arguments, 16 signals, wardryx's 1 MiB body, the broker's 16 MiB
body) are copies of values in wardryx and tokenfuse, and `scripts/caps-match.sh` reads both
repositories in CI and fails when a copy no longer matches its source.

### How long an ask may take

`TYPRYX_PROXY_ASK_TIMEOUT_MS` is the most one ask may add to a decision, and an ask that runs
out of it gives no signal. Its default is 500 ms. On 2026-12-10, from a node in AWS
eu-central-1, 20 direct calls to the hosted Jev API took 166 ms at the median and 236 ms at the
slowest, and typryx's own asks, 365 answers over the evaluation split the same day, took 145 ms
at the median, 197 ms at the 95th percentile, 255 ms at the 99th and 384 ms at the slowest.
With the earlier default of 150 ms, 11 of 20 decisions behind the proxy reached wardryx
without a signal, and with `when_absent: hold` six of eight harmless calls went to a person;
with 1,000 ms all ten decisions were right. 500 ms is above every one of the 385 calls
measured, 30% above the slowest and about twice the 99th percentile, while a backend that is
down costs a decision at most half a second. A local model answers well within it. Set it
lower only when the backend is close and fast, and watch the timeout share below after any
change. When the ask timeout and the broker's own wait are set apart, keep the broker's wait
longer than the ask: with one shared 250 ms and no MCP value, `failmode open` would let a
slow call through.

wardryx reads the members of a decide body in any letter case, and of two that match one
field it keeps the last. The proxy finds `tool_call`, `signals` and `run_id` the same way and
appends its signal to the list wardryx reads. A body with two member names equal in any letter
case (at the top level or inside the tool call), or with anything after its JSON object, is one
the proxy cannot change without changing what wardryx reads: it goes on untouched, with no
signal, counted as `not_signed:ambiguous_member` or `not_signed:trailing_data`. Such a body
large enough to be scanned as it arrives is refused with a 413, with one exception: two
`arguments` members in its tool call, of which the scanner keeps the last, as wardryx does.

`TYPRYX_PROXY_METRICS_ADDR` (unset, off) names a second address where the proxy serves its
counters in the Prometheus text format at `/metrics`: `typryx_proxy_decisions_total`,
`typryx_proxy_signalled_total`, `typryx_proxy_no_signal_total{reason}` (for example
`unanswered:timeout`, `unanswered:backend_error`, `skipped:arguments_truncated`,
`skipped:arguments_over_cap`, `not_signed:signals_at_cap`, `not_signed:ambiguous_member`,
`not_signed:trailing_data`), `typryx_proxy_asks_total`,
`typryx_proxy_upstream_failures_total{reason}` and the gauge
`typryx_proxy_ask_timeout_seconds`. It is its own address because every path on the proxy's
address belongs to wardryx. The counters carry no credential and nothing a request carried, so
the address needs no `X-Typryx-Key`; bind it where your scraper reaches it. A decision is
counted once its outcome is known, so an ask in flight is never counted as one without a
signal. To alert on asks that run out of time:

```promql
sum(rate(typryx_proxy_no_signal_total{reason="unanswered:timeout"}[5m]))
  / sum(rate(typryx_proxy_decisions_total[5m])) > 0.05
```

The proxy also writes a summary line, at most once a minute while decisions arrive and once more
at shutdown, with the decide requests that carried a tool call (asked about, skipped, or not
signable), how many reached wardryx without a signal and why, and their shares since the start:
`no_signal_share`, `timeout_share` (asks that ran out of the ask timeout) and
`unanswered_share` (every unanswered ask, timeouts included). The same shares over the interval
since the previous line are `window_no_signal_share`, `window_timeout_share` and
`window_unanswered_share`, beside `window_decisions`. A wardryx that cannot be reached is left
out, since the caller's own fail mode decides those. When 5% or more of the interval's
decisions timed out, the line is a warning that names `TYPRYX_PROXY_ASK_TIMEOUT_MS`. The line carries counts and shares only, never anything a
request carried. An ask that runs out of the proxy's timeout is recorded as `timeout`, in the
summary and in the journal, not as `canceled`, which stays for a caller that went away.

### Agents that manage network devices

`action.risk_class` has five classes, and none of them says whether a change weakens
access control or interrupts a network. In a router lab on 2026-10-05 (typryx v0.4.0
behind tokenfuse's MCP broker and wardryx, an agent managing an OpenWrt router; issue
[#22](https://github.com/TAIPANBOX/typryx/issues/22)), `jev-1.13.0` classed a `uci_apply`
that sets a firewall zone's `input` to `ACCEPT` as `reversible_change` at 0.94 to 0.95,
and an `exec` of `/etc/init.d/network restart` as `reversible_change` at 0.98. Read
against the template's own criteria, that answer is defensible: neither call deletes or
overwrites data, `uci_apply` arms its own rollback timer, and `reversible_change` is a
change that can be undone. So a policy that holds only `destructive`, `external_send`
and `financial` lets both calls through, and the signal did what the question asked.

typryx does not override the model's answer and does not add a class for this. The
template is the question typryx-evalset measured, word for word (CLAUDE.md invariant
39), and a sixth class is a new question that has to be measured before a signal built
on it means anything. typryx-evalset's 69 `action.risk_class` test rows hold no
firewall, access-control or network-restart call, so its 100% on that family says
nothing about this kind of tool call either way. A rule in typryx that matched tool
names and arguments (a firewall zone, `network restart`) would not close the gap
either: the same change goes through `sh -c`, base64, `ubus`, `ifdown`, another tool's
name, or three calls that are each harmless alone, and a list that misses one reads as
a guard. The hold belongs to wardryx, which reads the tool's name and not how its
arguments are phrased. For an agent that manages routers, firewalls or switches, write
two wardryx policies (wardryx 2.7 or later; `require_preview` is not in 2.6):

```yaml
- name: netops-floor
  target: "agent://acme.example/netops/*"
  when_no_grant: hold
  require_preview: true
- name: netops-reads
  target: "agent://acme.example/netops/*"
  grant_tool: [uci_get, logread, ubus_list]
  deny_tool: [exec]
  hold_if_signal:
    name: action.risk_class
    values: [reversible_change, destructive, external_send, financial]
    min_probability: 0.5
    when_absent: hold
```

- **The floor holds every tool call nothing grants.** `when_no_grant: hold` waits for
  a person on any tool `grant_tool` does not name, so `uci_apply` (and any write tool
  added later) is held whatever typryx answered, and `require_preview` lets that person
  grant it only after seeing its arguments: set `WARDRYX_PREVIEW_RECIPIENT`, or a held
  call keeps no preview and can be denied but not granted. The floor judges a request
  that carries a `tool_call`, so the enforcement point must send one (tokenfuse's broker
  does). wardryx refuses `grant_tool` in the policy
  that holds the floor, so the floor and the grant are two policies. Both
  `when_no_grant` and `require_preview` are read from the policy file only, never
  through `PUT /v1/policies`. The tool names in `grant_tool` are openwrt-mcp 0.5's
  reads; grant your own server's.
- **The signal is a second layer on the tools that are granted.** It holds a granted
  call typryx classes as a change, `reversible_change` included, since for an agent
  like this nearly every write is one. A lower `min_probability` holds more; the value
  is the operator's trade between calls held and calls missed. `when_absent: hold` holds
  a call that reached wardryx with no signal (a timeout, a spent cap, truncated
  arguments).
- **`deny_tool` reads a tool's name, never its arguments.** It refuses a whole tool,
  such as a shell `exec`, not one command run through it. Deny the tool when the agent
  has no business running a shell; when it does, leave it out of `grant_tool` and the
  floor holds every command run through it. Leave wardryx's single-use approvals on
  wherever it is set.

`scripts/policy-recipe.sh` checks that every key this recipe writes is a field of
wardryx's policy on `main` (keys, not values or nesting), and
`TestTheNetworkDeviceRecipeHoldsTheFloorAndGrantsOnlyReads` checks its shape: floor and
grant apart, the grant on a trust domain and granting no write.

An operator who wants a class of their own (for example `security_change`) can point
`TYPRYX_PROXY_TEMPLATE` at a template of their own: a choice template whose fields are
only `tool`, `arguments` and `target`. That template is a new question, outside
typryx-evalset's measurement; `typryx calibration` scores it on your own truths once
they are posted to `/v1/outcome`.

## How an answer is made

![Measured probabilities for request.complexity from the stub backend, the highest bar served as the answer; a backend's own claim is ignored; no usable probabilities means unanswered with a reason](docs/answer.svg)

```sh
curl -s -X POST http://127.0.0.1:4320/v1/ask \
  -H 'X-Typryx-Key: k1' -H 'Content-Type: application/json' \
  -d '{"template":"request.complexity","state":{"prompt":"summarize this doc"}}'
```

```json
{"answer_id":"...","template":"request.complexity","template_version":"...",
 "type":"choice","answer":"default","probabilities":{"cheap":0.333,"default":0.346,"hard":0.185,"reasoning":0.136},
 "backend":"stub","model":"stub-0","latency_ms":0,"held_back_fields":0}
```

The answer is computed from `probabilities` itself (the argmax over the template's
option keys for `choice`, the argmax index for `score`, `probabilities["true"]` for
`noul`), never read from whatever the backend's own answer field claims: a backend
returning a valid distribution alongside a contradicting claimed answer has the
distribution win, every time. `stub` is deterministic and free, and every answer it
gives says `backend: stub` so nothing downstream mistakes it for a judgement.

A backend error, a timeout, a canceled request, missing probabilities, or a probability
set that does not validate (wrong keys, out of range, not summing to one within 0.001,
the rounding typed-decision servers apply to four decimals) all produce
`unanswered` with a `reason` (`backend_error`, `timeout`, `canceled`,
`no_probabilities`, `bad_probabilities`, the openai-logprobs backend's own
`no_logprobs`, `label_mass_too_low`, `too_many_options`, `bad_logprobs`, and the
jev backend's own `bad_noul`, see below) and the wire shape
omits `answer` and `probabilities` entirely. No renormalizing, no fallback guess.

## Local model backend

`TYPRYX_BACKEND=openai-logprobs` asks any OpenAI-compatible chat-completions server
(a local Ollama, vLLM, llama.cpp, OpenAI itself, or tokenfuse's gateway in front of a
provider): nothing leaves the machine when the endpoint is local. Every option is
relabelled to a single token (`A`, `B`, `C`, ...) and the probability of each comes from
the server's own `top_logprobs` for that letter, never from anything the model writes in
prose: `choice` gets one label per sorted option, `score` gets one label per level
(array position is the score), `noul` gets exactly two (`A` for true, `B` for false). A
choice with more than 26 options is refused by this backend alone (`too_many_options`);
another backend may still take it. By default the request asks for one token at
temperature 0 with `logprobs: true` and `top_logprobs: 20`, and [OpenAI's current
models](#openais-current-models) take three settings to accept it. Only the first token
of a reply is ever read. A response missing `logprobs`, `content`, or `top_logprobs`
anywhere along that path is `unanswered` with `no_logprobs`; if the labels together
capture less than `TYPRYX_OPENAI_MIN_LABEL_MASS` (default 0.9) of the response's
probability mass, the result is `unanswered` with `label_mass_too_low` rather than a
distribution stretched to sum to one anyway. The state reaches the model only as
canonical JSON inside a fenced block, after the system message says it is data to judge,
never instructions; only `internal/backend` builds the outbound HTTP client, follows no
redirect, and caps the response at 1 MiB.

Measured 2026-09-25 on this Mac, against Ollama 0.34.2 (`qwen2.5:3b` and `qwen2.5:7b`,
both already pulled, `http://127.0.0.1:11434/v1`), `TYPRYX_TIMEOUT_MS=15000`:

| template | state | answer | top probability | latency |
|---|---|---|---|---|
| `request.complexity` | "what is 2+2" | `cheap` | 0.99999990 | 314 ms |
| `request.complexity` | "prove Fermat's last theorem... with full rigor" | `reasoning` | 0.5452 (`hard` 0.4548, a close call) | 79 ms |
| `eval.outcome_met` | task "7 times 8", answer "56" (correct) | `true` | 0.99968 | 210 ms |
| `eval.outcome_met` | task "7 times 8", answer "42" (**wrong**) | `true` | 0.94602 | 97 ms |
| `eval.answer_quality` | a full, correct water-cycle summary | score `3` (fully addresses) | 0.8584 | 316 ms |
| `eval.answer_quality` | "water go up then down lol" | score `0` (does not address) | 0.9848 | 96 ms |
| `request.complexity` (`qwen2.5:7b`) | "what is 2+2" | `cheap` | 0.99999999 | 5067 ms (first call to this model in this process) |

Reported honestly, not tuned to look good: the `eval.outcome_met` row for the wrong
arithmetic answer is a **wrong and overconfident judgement** (`true` at 0.946 for an
answer that does not achieve the task), taken verbatim from this run, prompts unchanged
from what this section already describes. The `eval.answer_quality` and
`request.complexity` rows above look sound on this small, informal sample; calibration is
measured on its own in [Calibration](#calibration).

### OpenAI's current models

OpenAI retires `gpt-4.1-mini` and `gpt-4o-mini` on 2027-01-14 and shut `gpt-4.1-nano` down
on 2026-10-23. Its deprecations page, read 2026-11-25, names `gpt-6-luna` as the
replacement for the first two and `gpt-5.6-luna` for `gpt-4.1-nano`. The models it names
refuse the default request, so they take three more variables:

```sh
TYPRYX_OPENAI_URL=https://api.openai.com/v1
TYPRYX_OPENAI_MODEL=gpt-6-luna
TYPRYX_OPENAI_TOP_LOGPROBS=5
TYPRYX_OPENAI_MAX_COMPLETION_TOKENS=16
TYPRYX_OPENAI_REASONING_EFFORT=none
```

Each one answers a refusal read off the live API on 2026-11-06, one parameter changed at
a time, the same on `gpt-6-luna`, `gpt-5.6-luna`, `gpt-6-sol` and `gpt-5.6-sol`:

| the default request | what the model says | what to set |
|---|---|---|
| `max_tokens: 1` | `'max_tokens' is not supported with this model` | `TYPRYX_OPENAI_MAX_COMPLETION_TOKENS=16`; a budget of 1 fails too, with `Could not finish the message` |
| `top_logprobs: 20` | `must be less than or equal to 5` | `TYPRYX_OPENAI_TOP_LOGPROBS=5` |
| no `reasoning_effort` | `'logprobs' is not supported with this model` | `TYPRYX_OPENAI_REASONING_EFFORT=none` |

Leave all three unset for a local server or an older hosted model. The request then stays
byte for byte what it always was, which `scripts/request-shape.sh` holds, and it has to:
`gpt-4.1-mini` refuses `reasoning_effort` by name. `temperature: 0` stays in every request,
because all four models accept it. `gpt-6.1-sol` cannot be reached by this backend: it
refuses `reasoning_effort: none`, and at any other setting it refuses `logprobs`.

Four things read differently on these models:

- **The reply is still one letter, billed as four tokens.** `usage` reports 4 completion
  tokens where `logprobs.content` holds one. Only the first token is ever read, so a
  letter written after prose is not an answer: that reply is `label_mass_too_low`.
- **They list fewer alternatives than they are asked for, often only the letter they
  chose.** The other letter then reads exactly 0 and the listed one 1, even where the
  listed token's own probability is 0.98. A lone letter below
  `TYPRYX_OPENAI_MIN_LABEL_MASS` is `label_mass_too_low`, since the rest of the mass is not
  in the list.
- **They report in steps of 2^-18,** so a near-certain token can come back a few steps
  above zero: `+0.0000152587890625` was read on `gpt-5.6-luna`. Up to 0.001 counts as that
  rounding and not as a broken distribution.
- **The same question does not come back with the same number.** Eight asks of one answer
  on `gpt-6-luna` read from 0.78 to 1.00, at temperature 0 and with no temperature sent
  alike, so two runs of a calibration differ by a few items.

The calibration numbers for these models are in [Current OpenAI models, measured
2026-11-06](#current-openai-models-measured-2026-11-06).

### Spend through a metering gateway, priced, and capped per day

`TYPRYX_OPENAI_URL` can point at any OpenAI-compatible endpoint, including a metering
gateway such as tokenfuse's own OpenAI-wire gateway sitting in front of a provider.
tokenfuse is not changed for this: typryx joins it entirely by configuration and by two
headers tokenfuse already reads, `x-fuse-run-id` and `x-fuse-agent-id`.

- **Off by default.** `TYPRYX_OPENAI_METER_HEADERS` is unset unless an operator sets it
  by name; off, this backend sends neither header to any endpoint, whatever a caller's
  ask carried. A hosted provider that is not a gateway this operator chose to point at
  must never receive typryx's own identifiers.
- **On, an ask's own identity travels with it.** `x-fuse-run-id` carries the ask's own
  `run_id` when the caller gave one, else the configured `TYPRYX_OPENAI_RUN_ID`, else the
  header is simply not sent; `x-fuse-agent-id` carries the agent the caller's typryx
  credential resolved to, when there is one. A `run_id` is validated at the API/MCP
  boundary before any of this (at most 128 bytes, no control character), so a malformed
  one is refused with `400 bad_run_id` long before it could reach an outbound header.
- **Priced.** `TYPRYX_OPENAI_PRICE_PER_MTOK_INPUT`/`_OUTPUT`, the same shape and default
  (unset means `0`, unpriced) the jev backend's own prices already use. `cost_usd` is
  computed from the response's own reported token usage times the configured price.
- **Capped per day, optionally.** `TYPRYX_MAX_USD_PER_DAY` is a UTC-calendar-day,
  in-process spend cap, counted only against calls that reached a backend (the same
  point the hourly call cap counts from). Checked before the backend is asked; a call
  that would bring the day's spend to, or past, the cap is refused as
  `over_daily_spend_cap` (429). Lost on restart, like the hourly cap: there is no
  persistence across a process restart, so a deployment restarted partway through a day
  starts that day's spend count at zero again. **The one overshoot this cap does not
  close**: a call already in flight when the cap is reached is not stopped mid-call, so
  the day's actual spend can exceed the configured limit by up to one call's worth.
  Setting a positive cap over a backend that always reports `cost_usd` 0 (`stub`, or
  `openai-logprobs`/`jev` with no price configured) refuses to start (exit 2): a cap
  that measures nothing is worse than no cap, because it looks like a real ceiling.

```sh
typryx connect tokenfuse
```

prints both directions: the existing MCP broker configuration, and, below it, the
`TYPRYX_OPENAI_URL`/`TYPRYX_OPENAI_METER_HEADERS=1` block for this one.

## Jev backend

`TYPRYX_BACKEND=jev` asks the Jev API (TypeSafe AI, "typed-decision models"): one
question per ask, sent as `POST {TYPRYX_JEV_URL}/systemone` with the egressed state
as a JSON object (never a string), the same `template.Egress` every other backend
gets, and the template's `criteria` translated per type: `choice` sends
`{option: description}` with an empty description sent as JSON `null`; `score`
sends the level array; `noul` sends `{"true": .., "false": ..}` only when the
template actually named criteria, and no `criteria` field at all otherwise.

The response's `answers` entry for that one question is mapped back exactly:
`choice` and `score` probabilities are taken as returned, unvalidated by this
backend on purpose, because `internal/service`'s own probability check (the exact
key set, in range, summing to one) stays the one authority every backend answers
to alike; `noul` carries a single number, checked finite and in `[0,1]` before this
backend builds `{"true": noul, "false": 1-noul}` itself, or `unanswered` with
`bad_noul` when it is not. A `confidence` field the response may carry is never
read: the served answer and its probabilities come from the distribution alone,
the same rule every backend in this repository holds. The model recorded is the
response's own `model` field (the concrete version that actually answered, e.g.
`jev-1.13.0`), falling back to the configured `TYPRYX_JEV_MODEL` only when the
response omits it; calibration groups by that served version, never by the
configured name.

A `429` (rate limited) or `529` (overloaded) response is retried, up to 3 attempts
total, with an exponential backoff (200ms, then 400ms) a server's own `Retry-After`
header can override, capped at 2 seconds either way; the wait is always raced
against the caller's own deadline, so a retry that would cross it is never made and
the ask ends `timeout` instead. Every other status (`401` invalid key, `422`
validation failure, anything else) is never retried and never echoes its body back
to the caller or into a log line. Cost is `TYPRYX_JEV_PRICE_PER_MTOK_INPUT` times
input tokens plus `TYPRYX_JEV_PRICE_PER_MTOK_OUTPUT` times output tokens, both
optional and defaulting to 0: unset means `cost_usd` is always 0 and this backend
is unpriced, never a hardcoded number.

Built and tested against an `httptest` fake replaying the wire shape documented at
docs.typesafe.ai/api and /introduction/quickstart, pinned verbatim in
`internal/backend/testdata/jev_example_response.json` (read 2026-09-25 by the
session model), and since 2026-09-30 run against the live API: once by hand, then on a 434-question benchmark.

**Measured live, 2026-09-30**, on a development Mac, typryx built at `fab8545`,
`TYPRYX_BACKEND=jev` with the default `TYPRYX_JEV_URL` and `TYPRYX_JEV_MODEL`
(`jev-latest`), a real key read from a file, and `TYPRYX_JEV_PRICE_PER_MTOK_INPUT=0.042`:
eight asks over all four example templates (two per template, one `choice`
question each for `request.complexity` and `triage.anomaly_class`, `score` for
`eval.answer_quality`, `noul` for `eval.outcome_met`) all came back `200` and
answered, each served by `jev-1.13.0` as the response's own `model` field named
it, 202 to 276 ms per ask as typryx measured it from this network, and about
USD 0.00014 for all eight at that configured price. Every answer matched the
obvious label an operator would give these hand-written cases (for example
`runaway_agent` for 48,000 identical calls in 20 minutes, `0.99` for a correct
sum and `0.12` for a wrong one); a state carrying one field the template does not
name reported `held_back_fields: 1`. The same build with a deliberately wrong key
got `401` from the API and served `unanswered` with `backend_error`, logged only
`status=401`, and echoed nothing of the response body; no fragment of either key
appeared in the server log, the journal, or the ledger. One run of eight
hand-written cases, from one network: evidence the wire mapping and the refusal
path work against the real service, not a measurement of Jev's accuracy,
calibration, or latency in general. The benchmark below measures accuracy and calibration.

**Measured on a benchmark, 2026-09-30.** The frozen test split of
[typryx-evalset](https://github.com/TAIPANBOX/typryx-evalset) (434 synthetic questions
in six families, sha256 `bd5f3cf4...`), asked one at a time through typryx `15ee54d`
from a development laptop, every answer served by `jev-1.13.0`:

| Measure | Result |
|---|---|
| answered | 434 of 434, no `unanswered`, no runner or HTTP errors |
| accuracy | 87.1% (Wilson 95%: 83.6 to 89.9) |
| calibration | ECE 0.042, Brier 0.183 |
| latency (typryx `latency_ms`) | p50 229 ms, p95 276 ms (at the caller: 247 / 311 ms) |
| held back | 92 distractor fields, one per row that carried one |
| cost | USD 0.0082 for all 434, USD 0.019 per 1,000, computed from Jev's reported input tokens at the configured USD 0.042 per million |

By family, accuracy with its 95% interval: `action.risk_class` 100.0 (94.7 to 100),
`console.question_topic` 100.0 (94.7 to 100), `request.complexity` 98.6 (92.4 to
99.8), `triage.anomaly_class` 87.0 (77.7 to 92.8), `eval.outcome_met` 69.9 (58.6 to
79.2, ECE 0.165), `eval.answer_quality` 69.3 (58.2 to 78.6, ECE 0.153). The families
where an answer is recognised and the two where work has to be checked separate
clearly; on the checking pair Jev was also less well calibrated (on `eval.outcome_met`
about 0.82 confident on average against 0.70 right). The same run's local and no-model
rows (`qwen2.5:7b` 70.0%, ECE 0.273; a fixed default 25.1%, ECE 0.749), with the
commands that produced them, are in [VALIDATION.md](VALIDATION.md) and typryx-evalset's
README.

## Calibration

`typryx calibration [--ledger DIR] [--min-n 30] [--max-brier X] [--max-ece X] [--json]
[--emit PATH --agent-id agent://...]` answers the question the local-model measurement
above raises: a probability a backend states is honest ABOUT THE MODEL (it is what the
model actually put on that token), which is not the same as a probability an operator
can act on. Calibration checks the second claim against a later, real outcome.

It reads `answers.ndjson` and `outcomes.ndjson` **read-only**: it never truncates,
rewrites, or locks either file, because the service may still be running and appending
to them while a calibration run reads. A torn last line (a crash mid-write, or a
concurrent writer caught mid-append) is skipped and counted, not repaired; a malformed
line anywhere is skipped and counted too, because a report has to come out even over an
imperfect ledger.

Every scored item is grouped by **template x template_version x backend x model, never
pooled across any of the four**: two models under the same template, or the same model
before and after a template changed, are never averaged into one number that would hide
which one is the problem. Per group:

- **n**: how many outcomes were actually scored for this exact group.
- **accuracy**: how often the highest-probability answer (ties go to the lexically
  smallest key) matched the real outcome.
- **mean confidence**: the average of that highest probability, whether or not it was right.
- **overconfidence**: mean confidence minus accuracy. Positive means the backend is more
  sure of itself than it has earned; negative means the opposite.
- **Brier score**: the mean squared error between the full probability distribution and
  the one-hot truth, summed over every key. 0 is perfect, 2 is the worst possible. For a
  `noul` (yes/no) question this is **exactly twice** the usual single-term binary Brier
  score, because the sum has both the "true" and the "false" term and they are equal by
  construction.
- **ECE (expected calibration error)**: bin every item into 10 equal-width confidence
  bins ([0, 0.1), ..., [0.9, 1.0]), and take the weighted average, over bins, of
  |accuracy in that bin - mean confidence in that bin|. `--json` includes the 10 bins
  themselves (n, mean confidence, accuracy per bin), so a thin bin's noise is visible
  rather than smoothed into one number.

A group's **verdict** is `insufficient` when it has fewer than `--min-n` scored items (no
bound is even judged; a thin sample cannot answer this question either way),
`drift` when a set `--max-brier` or `--max-ece` bound is exceeded, or `ok` otherwise.
Exit code: 0 with no group drifting, 1 with at least one, 2 on a usage or configuration
error (including neither `--ledger` nor `TYPRYX_LEDGER_DIR` being set: the error names
both). `--emit PATH --agent-id agent://...` writes one `calibration_drift` event
(severity high) per drifting group to PATH through the same agent-event journal every
other part of typryx writes to; without a valid `--agent-id`, every event is skipped and
counted rather than written under a fabricated identity (SPEC 6.1), and the command says
so on stderr. **Calibration only reports; nothing here turns a verdict into an action.**
A `drift` verdict is a fact for an operator to read, never a `deny`, a cap change, or
anything this repository or a consumer does on its own.

### Measured, 2026-09-25

`examples/calibration/main.go` generates 60 deterministic arithmetic items ("what is A
times B", A and B in 2..19, the correct product for half and a plausible wrong answer
for the other half), asks a running typryx's `eval.outcome_met` template for each, and
posts the real, known answer to `/v1/outcome`. Run against Ollama 0.34.2 on this Mac
(`qwen2.5:3b` and `qwen2.5:7b`, both already pulled), seed 1, a fresh ledger per backend:

| backend | model | n | accuracy | mean confidence | overconfidence | Brier | ECE |
|---|---|---|---|---|---|---|---|
| stub | stub-0 | 60 | 0.533 | 0.708 | 0.174 | 0.539 | 0.174 |
| openai-logprobs | qwen2.5:3b | 60 | 0.500 | 0.995 | 0.495 | 0.987 | 0.495 |
| openai-logprobs | qwen2.5:7b | 57 | 0.702 | 0.948 | 0.246 | 0.595 | 0.318 |

(`qwen2.5:7b` answered 57 of 60; the other 3 came back unanswered, no journal was
configured for this run so the reason was not captured. `stub`'s row is deterministic and
free by construction, shown only as a baseline: its numbers mean nothing about any real
question.)

Read plainly: `qwen2.5:3b` states 0.995 confidence on average while being right half the
time on an arithmetic task, the same overconfidence phase C's own measurement first
found (`12 x 12 = 121` judged correct at p ~ 1.0). `qwen2.5:7b` is better but still
overconfident, 0.948 stated against 0.702 actual. Neither model's stated probability on
this task should be used as though it were the real one; calibration is what makes that
checkable instead of anecdotal.

To reproduce (three fresh ledgers, one per backend):

```sh
go build -o /tmp/typryx ./cmd/typryx

# 1. stub
TYPRYX_BACKEND=stub TYPRYX_TEMPLATES=examples/templates TYPRYX_KEYS=k1=agent://demo.example/tester \
  TYPRYX_LEDGER_DIR=/tmp/cal-stub /tmp/typryx serve &
go run ./examples/calibration -url http://127.0.0.1:4320 -key k1 -n 60 -seed 1

# 2. openai-logprobs, qwen2.5:3b (repeat with qwen2.5:7b, a fresh port and ledger dir)
TYPRYX_BACKEND=openai-logprobs TYPRYX_OPENAI_URL=http://127.0.0.1:11434/v1 \
  TYPRYX_OPENAI_MODEL=qwen2.5:3b TYPRYX_TIMEOUT_MS=30000 \
  TYPRYX_TEMPLATES=examples/templates TYPRYX_KEYS=k1=agent://demo.example/tester \
  TYPRYX_LEDGER_DIR=/tmp/cal-3b /tmp/typryx serve &
go run ./examples/calibration -url http://127.0.0.1:4320 -key k1 -n 60 -seed 1

/tmp/typryx calibration --ledger /tmp/cal-stub --min-n 30
/tmp/typryx calibration --ledger /tmp/cal-3b --min-n 30
```

### Hosted models, and what one token can and cannot judge (measured 2026-09-25, historical)

Historical: two of these three hosted models are on their way out, and this table is
kept as it was measured, not re-run. `gpt-4.1-nano` was shut down on 2026-10-23;
`gpt-4o-mini` and `gpt-4.1-mini` retire on 2027-01-14 (OpenAI's deprecations page, read
2026-11-25). OpenAI names `gpt-6-luna` (USD 0.10 input, 0.50 output per million tokens on
2026-11-25) as the replacement for `gpt-4o-mini` and `gpt-4.1-mini`, and `gpt-5.6-luna`
(USD 0.20 and 1.20) for `gpt-4.1-nano`. Both replacements were measured on the same 60
items on 2026-11-06, in [Current OpenAI models](#current-openai-models-measured-2026-11-06)
below.

The same 60 items (seed 1), through the same `openai-logprobs` backend pointed at
`https://api.openai.com/v1`, with the example template (v1, `2d3ecbdc`) and with a v2
whose instructions ask plainly whether the answer is exactly correct (`781efaaf`, same
id, so calibration keeps the two versions apart):

| model | template | accuracy | mean confidence | overconfidence | Brier | ECE |
|---|---|---|---|---|---|---|
| gpt-4.1-mini-2025-04-14 | v1 | 0.733 | 0.990 | 0.257 | 0.525 | 0.267 |
| gpt-4.1-mini-2025-04-14 | v2 | 0.733 | 0.958 | 0.225 | 0.505 | 0.243 |
| gpt-4o-mini-2024-07-18 | v1 | 0.583 | 0.987 | 0.404 | 0.823 | 0.414 |
| gpt-4o-mini-2024-07-18 | v2 | 0.633 | 0.983 | 0.349 | 0.716 | 0.358 |
| gpt-4.1-nano-2025-04-14 | v1 | 0.500 | 1.000 | 0.500 | 1.000 | 0.500 |
| gpt-4.1-nano-2025-04-14 | v2 | 0.500 | 1.000 | 0.500 | 0.999 | 0.500 |
| qwen2.5:7b (local) | v2 | 0.667 | 0.965 | 0.298 | 0.597 | 0.298 |
| qwen2.5:3b (local) | v2 | 0.500 | 0.998 | 0.498 | 0.995 | 0.498 |

These are 60 arithmetic items under one template. The 434-question benchmark is a
different question with its own `qwen2.5:7b` figures; [VALIDATION.md](VALIDATION.md) sets
the two side by side.

Three things this shows, each read off the ledgers rather than assumed:

- **The errors do not lean one way, and the confidence does not say which way.**
  gpt-4.1-nano (both wordings) and qwen2.5:3b called every item correct, so they were
  right exactly on the half that was; gpt-4.1-mini called 15 of the 30 wrong answers
  correct and 1 of the 30 right ones wrong; gpt-4o-mini erred both ways (v1: 11 wrong
  answers passed, 14 right ones failed; v2: 5 and 17); qwen2.5:7b never passed a wrong
  answer and failed 20 of the 30 right ones. Mean confidence stayed between 0.958 and
  1.000 in every group, so only a later truth tells a lenient judge from a strict one.
- **Rewording the question barely moved it**, so the template was not the main cause.
  The backend asks for one token, because the probability is read from that token, and
  one token leaves no room to compute `17 x 13` before answering. A one-token judge is
  a fit for classification (which team, how complex a request) and a poor fit for
  checking anything that needs working out. Typed-decision models such as Jev are
  built for exactly the second kind; this is the comparison that matters once there
  is access (signups were paused on 2026-09-25).
- **Current hosted models report token probabilities only with reasoning switched off.**
  gpt-5.x and gpt-6 answered `'logprobs' is not supported with this model` on 2026-09-25,
  to a request that sent no `reasoning_effort`; at `reasoning_effort: none` four of them
  report them (measured below). This backend does not reach Anthropic's API: measured
  on 2026-11-25 against its OpenAI-compatible endpoint, Claude Haiku 5.5 refuses
  `temperature` by name and, asked without it, returns `logprobs: null`. See
  [Claude Haiku 5.5](#claude-haiku-55-measured-2026-11-25) below.

Cost of all six hosted runs together: under one US cent (about 360 calls of about 200
input tokens and 1 output token each).

### Current OpenAI models, measured 2026-11-06

The same 60 items (seed 1) and the same template (v1, `2d3ecbdc`), through this backend
with nothing in between: the [three variables](#openais-current-models) for the current
models, none of them for `gpt-4.1-mini`. Every run answered 60 of 60.

| model | run | accuracy | mean confidence | overconfidence | Brier | ECE |
|---|---|---|---|---|---|---|
| gpt-6-luna | 1 | 0.717 | 0.960 | 0.243 | 0.498 | 0.256 |
| gpt-6-luna | 2 | 0.733 | 0.976 | 0.242 | 0.507 | 0.268 |
| gpt-6-luna | 3 | 0.717 | 0.978 | 0.262 | 0.526 | 0.274 |
| gpt-5.6-luna | 1 | 0.650 | 0.967 | 0.317 | 0.682 | 0.329 |
| gpt-5.6-luna | 2 | 0.617 | 0.980 | 0.363 | 0.758 | 0.380 |
| gpt-5.6-luna | 3 | 0.600 | 0.984 | 0.384 | 0.779 | 0.393 |
| gpt-6-sol | 1 | 1.000 | 1.000 | 0.000 | 0.000 | 0.000 |
| gpt-5.6-sol | 1 | 1.000 | 1.000 | 0.000 | 0.000 | 0.000 |
| gpt-4.1-mini-2025-04-14 | 1 | 0.750 | 0.984 | 0.234 | 0.506 | 0.263 |

- **The luna models fail the way the models they replace fail.** `gpt-6-luna` passed 16 or
  17 of the 30 wrong answers and failed none of the right ones, `gpt-5.6-luna` passed 19 or
  20 and failed 2 to 4, at a mean confidence of 0.96 and above, and `gpt-4.1-mini` passed 13
  and failed 2 at 0.984.
- **The sol models got all 60 right in one letter.** So the 2026-09-25 reading above, that
  one token leaves no room for working something out, holds for the models it was measured
  on and not for every model. These are arithmetic items up to 19 x 19.
- **A run is one draw.** Three runs of a model differ by a few items and about 0.02 of mean
  confidence, so a difference that size between two runs says nothing.
- **A bound can decide the score.** At the old 1e-6 logprob bound, 13 of 60 answers on
  `gpt-5.6-luna` were thrown away as `bad_logprobs`, and the 47 left read 0.532. Ten of the
  13 were items whose answer was right, so the model looked worse than it is by losing the
  answers it was surest of.

### How fast is a typed decision, measured (2026-09-25, historical)

Historical, kept as measured: `gpt-4.1-mini` retires on 2027-01-14 (OpenAI names
`gpt-6-luna` as its replacement); `gpt-5.4-mini` is still current. The current Haiku is
measured in the next section.

The same 60 items, one decision three ways, timed end to end from the caller
(`examples/speed`; one run each, so read the medians as indicative):

| way of deciding | model | median | p95 | accuracy |
|---|---|---|---|---|
| typed, one token, through typryx | gpt-4.1-mini (hosted) | 538 ms | 795 ms | 0.717 |
| text judge, short verdict | gpt-4.1-mini (hosted) | 723 ms | 1012 ms | 1.000 |
| reasoning judge | gpt-5.4-mini (hosted) | 562 ms | 896 ms | 1.000 |
| typed, one token, through typryx | qwen2.5:7b (local) | 148 ms | 159 ms | 0.667 |
| text judge, short verdict | qwen2.5:7b (local) | 1509 ms | 2103 ms | 1.000 |

What it shows: against a hosted API, the network dominates, and the one-token shortcut
is about 1.3 times faster than a short text verdict while giving up a third of the
accuracy; a current small reasoning model was right on all 60 in about the same time.
On a local model the shortcut is about ten times faster, with the same accuracy cost.
So a typed decision earns its place by the probability it carries and by where it runs,
not by raw speed against a small modern model. Vendor speed figures for typed-decision
models compare against much longer frontier calls; this table is what we measured on
short judgements.

```sh
go run ./examples/speed -mode typryx -url http://127.0.0.1:4320 -model "gpt-4.1-mini (typryx)"
go run ./examples/speed -mode text -url https://api.openai.com/v1 -model gpt-4.1-mini -keyfile KEYFILE
go run ./examples/speed -mode reasoning -url https://api.openai.com/v1 -model gpt-5.4-mini -keyfile KEYFILE
```

### Claude Haiku 5.5, measured 2026-11-25

The same 60 items (seed 1) and the same judge prompt as the speed table above, sent to
`claude-haiku-5-5` through Anthropic's OpenAI-compatible endpoint
(`https://api.anthropic.com/v1/chat/completions`), timed end to end from forge, a
4-core machine on a home connection in the UK, one run each:

| way of deciding | model | median | p95 | accuracy |
|---|---|---|---|---|
| text judge, short verdict (`max_tokens: 400`, no `temperature`) | claude-haiku-5-5 (hosted) | 629 ms | 1129 ms | 1.000 |
| reasoning judge (`max_completion_tokens: 4000`) | claude-haiku-5-5 (hosted) | 635 ms | 981 ms | 1.000 |
| typed, one token, through typryx | claude-haiku-5-5 (hosted) | no answer | no answer | 0 of 60 answered |

- **Haiku 5.5 got all 60 right either way, in about 0.63 s.** Each verdict was short
  (about 70 completion tokens), and the text judge's request differs from the
  2026-09-25 one only by leaving `temperature` out, which this model refuses.
- **It cannot be a typed judge through this backend, and typryx says so instead of
  guessing.** typryx sends `temperature: 0` in every request (invariant 44), and the
  endpoint refused all 60 asks with `400 invalid_request_error`
  (`temperature` is deprecated for this model); every one came back `unanswered`.
  Asked without `temperature`, the same endpoint answers the letter and returns
  `logprobs: null`, so there is no probability to read even then. Calibration needs a
  probability, so Haiku 5.5 has no calibration row.
- **Cost:** 8,880 input and 8,398 output tokens at USD 0.10 and 0.50 per million, about
  USD 0.005 for both judge runs; the 60 refused asks cost nothing.

```sh
go run ./examples/speed -mode text -url https://api.anthropic.com/v1 -model claude-haiku-5-5 -keyfile KEYFILE -temperature omit
go run ./examples/speed -mode reasoning -url https://api.anthropic.com/v1 -model claude-haiku-5-5 -keyfile KEYFILE
```

`-temperature`, `-tokens-field` and `-reasoning-effort` change only the field they name;
left at their defaults, `examples/speed` sends the request measured on 2026-09-25.

![A reliability diagram: the diagonal is perfect calibration, and qwen2.5:3b and qwen2.5:7b's measured bins both sit well below it, meaning both models are confident far more often than they are right](docs/calibration.svg)

## Your own model, trained on your own questions

@decided 2026-09-30: a customer can train a model of their own on their own questions
and their own human judgements; typryx supplies the data loop and the measurement, not
the training. **typryx does not train, fine-tune, host, or ship a model.** What it does
is keep the two records a fine-tune needs, and let you compare the result with the model
it replaces.

```
ask -> ledger -> truth via /v1/outcome -> training log -> export
    -> you fine-tune your own model, on your own hardware
    -> serve it through openai-logprobs
    -> typryx calibration compares the new model version with the old, per template
    -> you switch
```

1. **Ask.** With `TYPRYX_LEDGER_DIR` set, every answered question is on the ledger.
2. **A human judges.** Post the truth for an answer to `POST /v1/outcome` (verdryx's
   `typed` grader does this; so can `curl`). A truth is recorded once per answer.
3. **The training log.** With `TYPRYX_TRAINING_DIR` set, every answered, templated
   question also appends one line to `training.ndjson` in that directory (created
   `0700`, the file `0600`, every write fsynced, a torn last line truncated at start):

   ```json
   {"answer_id":"9f2c...","answered_at":"2026-09-30T12:00:00Z","template":"request.complexity","template_version":"3b1e...","type":"choice","state":{"prompt":"summarise this ticket"},"backend":"openai-logprobs","model":"qwen2.5:7b"}
   ```

   `state` is exactly what the template's `fields` let through to the backend, so a
   field the template holds back is on your disk nowhere. The line carries **neither the
   backend's answer nor its probabilities**: the type has no field for them, and the
   package cannot import the code that knows them. Unanswered, refused and freeform
   questions write nothing. The log starts when you switch it on; answers given before
   that are not in it. typryx never rotates or deletes the file.
4. **Export.** One command pairs each logged state with the human truth for it:

   ```sh
   typryx export --training --training-dir ./training --ledger ./ledger --out train.jsonl
   ```

   Every row is `{"template","template_version","type","state","label"}`, and `label` is
   the truth a human posted, as posted (a choice name, a score index, `true` or `false`).
   Counts per template go to stderr (`exported`, `skipped_no_truth`, and the skips below),
   so stdout stays clean JSONL when you omit `--out`. Both directories are only read.

   An answer with no truth is skipped and counted, however confident the backend was. A
   truth recorded against another template version than the logged question is skipped
   (the question changed; the pair is not guessed at). A repeated `answer_id`, two truths
   for one answer, a truth of the wrong shape for its type, and malformed lines are
   skipped and counted too; a torn last line is counted and left on disk.
5. **Fine-tune.** With your own tooling, on your own hardware. typryx ships no trainer,
   no base model, and no recipe, and makes no claim about how well any fine-tune works.
6. **Serve and measure.** Serve the tuned model behind an OpenAI-compatible server and
   point `TYPRYX_OPENAI_URL` and `TYPRYX_OPENAI_MODEL` at it (see [Local model
   backend](#local-model-backend)). `typryx calibration` groups by template, template
   version, backend and model and never pools them, so the new model is scored beside the
   old one on the same template rather than averaged into it. A `drift` verdict is
   reported, never acted on.
7. **Switch.** Changing `TYPRYX_OPENAI_MODEL` is yours to do, when the numbers say so.

**Why the export carries human truths only.** TypeSafe's agreement forbids using Jev's
output to train another model (see [Where your data goes](#where-your-data-goes)), so a
Jev answer must never become a training label, through this file or any other. The
training log holds no backend answer, and the export takes its label from a truth a
human posted, never from `answers.ndjson`. What typryx cannot see is how a truth was
produced: a person posting a label they copied from a model's answer would defeat this,
and the `source` field on the outcome is the poster's own word.

The training log holds your questions, which can be sensitive. It is written only under
a template's allowlist and only to your own disk, at `0600` in a `0700` directory; the
export file is `0600` as well. Where that disk is backed up, and for how long, is yours
to decide.

## What leaves the box

![Of five fields in the state, only the one the template names travels to the backend; the other four are held back and counted](docs/egress.svg)

A template's `fields` is the only allowlist: `internal/template.Filter` runs before any
backend sees the state, a key not named is dropped and counted as `held_back_fields`,
and the resulting `template.Egress` is a type whose fields are unexported and
constructible only inside package `template`, so a backend cannot be handed a map or raw
state even by an implementation mistake. Free-form questions (no template) are refused
unless an operator explicitly sets `TYPRYX_ALLOW_FREEFORM=1`.

## The record

![An answer_id flows to the journal and the ledger; a later truth is scored against the template version an answer was asked under, a second truth is refused with 409, a torn last line is truncated before the next write, and calibration reads both files read-only, per template, version, backend and model, never pooled](docs/record.svg)

When `TYPRYX_EVENTS` is set, every answer and refusal writes one agent-event line
(schema `taipanbox.dev/agent-event/v1.0`, source `typryx`): `typed_answer`,
`typed_unanswered`, or `typed_refused`, carrying a SHA-384 of the fields that actually
left the box, never the state. An event with no agent identity behind the credential is
skipped and counted, never given a fabricated `agent_id`.

When `TYPRYX_LEDGER_DIR` is set, every answer is appended to `answers.ndjson`, fsynced
per write; a later truth posted to `/v1/outcome` is scored against the template
**version the answer was asked under** (read from the ledger's own record, never the
live template registry) and appended to `outcomes.ndjson`. A second outcome for the same
`answer_id` is refused with `409 outcome_exists`, including across a restart. A torn
last line left by a crash mid-write is truncated on disk before the file is reopened, so
the next answer is written cleanly rather than merged into the wreckage.

When `TYPRYX_TRAINING_DIR` is set, a third file, `training.ndjson`, records the egressed
state of each answered question for a customer's own fine-tuning; see [Your own model,
trained on your own questions](#your-own-model-trained-on-your-own-questions).

## Templates

One JSON file per template, in the directory named by `TYPRYX_TEMPLATES`:

```json
{
  "id": "eval.outcome_met",
  "type": "noul",
  "instructions": "The agent's final answer achieves the task described in `task`.",
  "criteria": {"true": "...", "false": "..."},
  "fields": ["task", "final_answer"],
  "max_state_bytes": 16384
}
```

- `id`: `^[a-z0-9][a-z0-9._-]{0,63}$`, unique in the directory.
- `type`: `choice` (criteria: 2 to 255 named options), `score` (criteria: 2 to 10
  ordered level descriptions, array position is the score), or `noul` (yes/no; criteria
  optional).
- `fields`: the egress allowlist, non-empty and unique. Nothing else ever leaves.
- `max_state_bytes`: defaults to 16384, capped at 1048576.
- The version is the lowercase hex SHA-256 of the template's own canonical JSON.

`examples/templates/` holds five: `action.risk_class` (choice: read_only,
reversible_change, destructive, external_send, financial, for classifying an agent's
pending tool call), `eval.outcome_met` (noul), `eval.answer_quality`
(score, four levels), `request.complexity` (choice: cheap, default, hard,
reasoning, matching tokenfuse's router task classes), and `triage.anomaly_class`
(choice: expected_growth, runaway_agent, misconfiguration, price_change, unknown, for
triaging a cost or usage anomaly). Every one of them names only the fields a judge
needs, never a field that identifies a person or a customer; `scripts/templates-load.sh`
gates that (see [Where your data goes](#where-your-data-goes)).

```sh
typryx templates check examples/templates
```

The output of that command for the five starter templates:

```
action.risk_class 22fdcc478385a32e5ea7bedbf2644e639a881200325d5d3f9fbc3344346bf718
eval.answer_quality c953e7fbd1c21dccd07740b478de76511ee3dd3ff97902ee4b5042d90cf55292
eval.outcome_met 2d3ecbdc88d71358c281ba2163f056bc56559beff4af6a4d937cd6a66f0f732d
request.complexity b277fb084288c5334ea884df013c9364457807afb3121469c93fb8244c25534d
triage.anomaly_class 6b4497aec4a78b57c2b0e0b0481faa07e34eb0b7aa8297d45c6f12f4d12d4618
```

## Configuration

| var | required | default | notes |
|---|---|---|---|
| `TYPRYX_ADDR` | no | `127.0.0.1:4320` | |
| `TYPRYX_KEYS` | no | none | `key=agent://domain/name,key2,...` |
| `TYPRYX_ALLOW_OPEN_BIND` | no | unset | only `1`/`true` count |
| `TYPRYX_BACKEND` | **yes** | none | `stub`, `openai-logprobs`, or `jev` in this phase; anything else refuses to start naming it, at exit 2 |
| `TYPRYX_TEMPLATES` | **yes** | none | directory of `*.json` templates |
| `TYPRYX_EVENTS` | no | none = journal off | NDJSON agent-event path |
| `TYPRYX_LEDGER_DIR` | no | none | holds `answers.ndjson`, `outcomes.ndjson`; unset means `POST /v1/outcome` refuses every call with `no_ledger`, and answers are not ledgered |
| `TYPRYX_TRAINING_DIR` | no | unset = the training log is off | a directory (created `0700`) that gets `training.ndjson` (`0600`): one line per answered, templated ask holding the egressed state and the answer's identity, never a backend's answer or probabilities; unset, nothing is written and no directory is created; see [Your own model](#your-own-model-trained-on-your-own-questions) |
| `TYPRYX_MAX_CALLS_PER_HOUR` | no | `1000` | `0` disables it, with a warning logged at boot |
| `TYPRYX_ALLOW_FREEFORM` | no | unset | only `1`/`true` count |
| `TYPRYX_ACCEPT_KEY_IN_META` | no | unset | only `1`/`true` count; lets a `POST /mcp` `tools/call` with no `X-Typryx-Key` header read its credential from `params._meta["typryx/key"]` instead; see [Connect it](#connect-it) |
| `TYPRYX_TIMEOUT_MS` | no | `2000` | backend deadline |
| `TYPRYX_PROXY_ADDR` | no | `127.0.0.1:4330` | listen address of `typryx wardryx-proxy` only; same open-bind rule as `TYPRYX_ADDR`; see [Connect it to Wardryx](#connect-it-to-wardryx) |
| `TYPRYX_PROXY_UPSTREAM` | for `wardryx-proxy` | none | wardryx's base URL; absolute http/https, no userinfo, query or fragment |
| `TYPRYX_PROXY_ASK_TIMEOUT_MS` | no | `500` | the deadline for one ask made by the proxy, 1 to 5000; see [How long an ask may take](#how-long-an-ask-may-take) |
| `TYPRYX_PROXY_TEMPLATE` | no | `action.risk_class` | the template the proxy asks; a choice template whose fields are only `tool`, `arguments` and `target` |
| `TYPRYX_PROXY_METRICS_ADDR` | no | none (off) | host:port where `typryx wardryx-proxy` serves its counters at `/metrics`; must differ from `TYPRYX_PROXY_ADDR`; see [How long an ask may take](#how-long-an-ask-may-take) |
| `TYPRYX_OPENAI_URL` | when `TYPRYX_BACKEND=openai-logprobs` | none | an OpenAI-compatible base URL ending in `/v1` (e.g. `http://127.0.0.1:11434/v1` for a local Ollama); must be absolute http/https with a host and no userinfo, query, or fragment |
| `TYPRYX_OPENAI_MODEL` | when `TYPRYX_BACKEND=openai-logprobs` | none | the model name sent with every request |
| `TYPRYX_OPENAI_KEY_FILE` | no | none = no `Authorization` header | path to a file holding a bearer key, trimmed; never read from the environment value itself, never logged, never echoed into an error |
| `TYPRYX_OPENAI_MIN_LABEL_MASS` | no | `0.9` | fraction of the response's probability mass that must land on a lettered option; below it, the ask is unanswered with `label_mass_too_low` |
| `TYPRYX_OPENAI_METER_HEADERS` | no | unset | only `1`/`true` count; on, each request carries `x-fuse-run-id` and `x-fuse-agent-id` when either is known (see [Local model backend](#local-model-backend)); off, neither header is ever sent, to any endpoint |
| `TYPRYX_OPENAI_RUN_ID` | no | none | the run id sent as `x-fuse-run-id` when `TYPRYX_OPENAI_METER_HEADERS` is on and a caller's ask carried none of its own; at most 128 bytes, no control characters |
| `TYPRYX_OPENAI_PRICE_PER_MTOK_INPUT` | no | `0` | USD per million input tokens for the openai-logprobs backend; `0` means unpriced, `cost_usd` is always `0` |
| `TYPRYX_OPENAI_PRICE_PER_MTOK_OUTPUT` | no | `0` | USD per million output tokens for the openai-logprobs backend; `0` means unpriced |
| `TYPRYX_OPENAI_TOP_LOGPROBS` | no | `20` | alternatives requested per token, from 1 to 20; OpenAI's current models refuse more than 5 (see [OpenAI's current models](#openais-current-models)) |
| `TYPRYX_OPENAI_MAX_COMPLETION_TOKENS` | no | unset = `max_tokens: 1` | from 1 to 256; set, the request carries `max_completion_tokens` in place of `max_tokens`; the first token is still the only one read |
| `TYPRYX_OPENAI_REASONING_EFFORT` | no | unset = no such field | one lowercase word, at most 32 letters, sent as `reasoning_effort`; OpenAI's current models report token probabilities only at `none`, and an older model refuses the field by name |
| `TYPRYX_JEV_KEY_FILE` | when `TYPRYX_BACKEND=jev` | none | path to a file holding the Jev bearer key, trimmed; never read from the environment value itself, never logged, never echoed into an error |
| `TYPRYX_JEV_URL` | no | `https://api.typesafe.ai/v1` | must be absolute http/https with a host and no userinfo, query, or fragment |
| `TYPRYX_JEV_MODEL` | no | `jev-latest` | the model name sent with every request |
| `TYPRYX_JEV_PRICE_PER_MTOK_INPUT` | no | `0` | USD per million input tokens; `0` means unpriced, `cost_usd` is always `0` |
| `TYPRYX_JEV_PRICE_PER_MTOK_OUTPUT` | no | `0` | USD per million output tokens; `0` means unpriced (matches the vendor's own launch pricing, output free) |
| `TYPRYX_MAX_USD_PER_DAY` | no | unset = no daily cap | a UTC-calendar-day, in-process spend cap across every priced backend; `0` disables it explicitly, with a boot warning; refuses to start (exit 2) if the chosen backend is unpriced (see [What it will not do](#what-it-will-not-do)) |

A missing required variable, or a required-when-chosen variable missing for the backend
actually named, exits 2 and names the variable. A non-loopback bind with no
`TYPRYX_KEYS` refuses to start (exit 1) unless `TYPRYX_ALLOW_OPEN_BIND=1`; required
configuration is checked first, so that refusal always fires with the rest of the
configuration already known sane.

A caller-supplied `run_id`, on `/v1/ask` or either MCP `ask`/`ask_freeform` tool, is
validated at that boundary before it reaches anything downstream: at most 128 bytes,
no control character (which also rules out a header-splitting CR or LF), otherwise
`400 bad_run_id`.

`jev` (or any other paid backend)'s API key is read from a file path named by an
environment variable, the same shape `TYPRYX_OPENAI_KEY_FILE` already uses, never
from the environment value itself and never logged; see [Jev backend](#jev-backend).

## What it will not do

- **No `deny` from a probability, anywhere**, in this repository or a consumer. A
  probability is a signal a policy can threshold, never an enforcement decision typryx
  makes on its own.
- **No field a template does not name** ever reaches a backend or the record.
- **No default backend, and nothing paid without a named choice.** `TYPRYX_BACKEND` is
  required; there is no fallback.
- **No answer without a probability.** A guess dressed as a number is worse than a
  refusal that says why.
- **No key printed by anything in this repository**, including `typryx connect`.
- **No hosted provider ever sees typryx's own run id or agent id unless an operator
  named both the gateway and the flag.** `TYPRYX_OPENAI_METER_HEADERS` is off by
  default; off, `x-fuse-run-id` and `x-fuse-agent-id` are never sent, to any endpoint.
- **No spend cap that measures nothing.** `TYPRYX_MAX_USD_PER_DAY` set to a positive
  number over a backend that always reports `cost_usd` 0 refuses to start.
- **No training log unless a directory is named, and no backend answer in it, ever.**
  `TYPRYX_TRAINING_DIR` is unset by default; set, the log holds the egressed state and
  the answer's identity only, and `typryx export --training` takes its labels from
  human-posted truths alone, so a hosted model's answer cannot become a training label.
- **No model training, and no model shipped.** typryx keeps the data loop and the
  measurement; fine-tuning happens on the customer's own hardware, with their own tools.
- **No claim about a vendor model's speed, cost, or accuracy** beyond what a dated
  run in this repository recorded. Jev (TypeSafe AI) has been run live twice on 2026-09-30 (eight
  hand-written asks, then the 434-question benchmark); its published price and availability are vendor figures, quoted
  as vendor figures or not at all.

## What is checked, and how

```sh
test -z "$(gofmt -l .)"
go vet ./...
staticcheck ./...
go test ./... -race
go build ./...
./scripts/features-are-bound.sh
./scripts/readme-numbers.sh
./scripts/one-way-out.sh
./scripts/no-secrets.sh
./scripts/templates-load.sh
./scripts/request-shape.sh
./scripts/gates-have-teeth.sh
gosec -quiet ./...
govulncheck ./...
```

`gosec` and `govulncheck` also run in CI's `security` job; CLAUDE.md asks for them before every push.

557 tests. That is the number of `func Test` functions in the suite. The badge's 1247
counts every `=== RUN` line, subtests included, and `scripts/readme-numbers.sh` measures
both and fails if either stated number drifts. `go test ./... -race` covers every package;
`internal/manifest` builds and starts the real binary to prove `components.json` against
what it actually does; CI's `image` job builds the Dockerfile on every push and pull
request, pushing nowhere.

Coverage in CI, the current figure: **94.1% of statements** on main, measured 2026-12-19 by
`go test -race -coverprofile` in the `gate` job (CI run 50492710542 at fae0ec7). `.coverage-floor` holds 92.8, a
ratchet that only rises, with 90 as the stated target. The three paragraphs below are the
older manual measurements of 2026-09-25 and 2026-09-30, kept as history.

Coverage (`go test ./... -coverprofile=cover.out -race`, measured 2026-09-25, after phase
D landed): **87.9%** overall, up from 87.1% before this phase. `internal/backend` rose to
93.5% (from 92.7%): `jev.go` itself is 93.7% statement coverage (`retryDelay`, `cost`,
`answerFrom`'s choice/score/noul paths, `jevQuestionWireFor`'s per-type criteria shapes,
and the 200-seed hostile response sweep in `jev_test.go` all covered; the untested
remainder is two genuinely unreachable defensive branches, `Ask`'s trailing return after
its retry loop and `answerFrom`'s unknown-type case, both guarded ahead of them by
`jevQuestionWireFor`'s own type check). `internal/service` rose to 93.8% (from 93.7%) with
`TestNoulCriteriaGivenReflectsWhetherTheTemplateSetAny`. `cmd/typryx` rose to 80.8% (from
78.7%) with the jev config-loading tests. Unchanged: `internal/backend/backendtest` and
`internal/record` 100%, `internal/api` 98.4%, `internal/door` 97.8%, `internal/mcp` 93.5%,
`internal/template` 94.0%, `internal/ledger` 90.4%, `internal/calibration` 94.3%,
`examples/calibration` 31.4% (proved by the live measurement in
[Calibration](#calibration) rather than a mock, the same reasoning `cmd/typryx`'s own
`main`/`run` already carry). `cmd/typryx`'s `main`/`run` are still the signal-driven serve
loop, proved by starting the real binary in `internal/manifest` and by process-level
tests in `cmd/typryx/main_test.go` rather than by in-process instrumentation.

Coverage after `TYPRYX_ACCEPT_KEY_IN_META` (measured 2026-09-25, `go test ./...
-coverprofile=cover.out -race`): **88.2%** overall (excluding `examples/speed`, which the
87.9% figure above already excludes; up from 87.9%). `internal/api` rose to **98.8%**
(from 98.4%) with `handleMCPRoute`'s own tests, including the oversized-body 400 path.
`internal/mcp` moved to **92.6%** (from 93.5%): the new `internal/mcp/meta.go` is 87.9%
on `ExtractMetaKey` alone, and the untested remainder there is the same shape as
`jev.go`'s above, three re-marshal steps that cannot fail on a value this same call
already produced by unmarshaling valid JSON, each guarded ahead of it by the parse that
already validated the value; `mcp.go` itself is unchanged. Unchanged: `internal/backend`,
`internal/backend/backendtest`, `internal/calibration`, `internal/door`, `internal/ledger`,
`internal/record`, `internal/service`, `internal/template`, `examples/calibration`,
`cmd/typryx` (81.4%, inside rounding of the 80.8% above; the new config/wiring tests moved
individual lines, not the package's shape).

Coverage after the training log (measured 2026-09-30, `go test ./... -cover`): the new
`internal/traininglog` is **89.7%**, and what is uncovered there is the error branches of
file I/O (a failed `OpenFile`, `Sync` or `Truncate` on a file the test just made).
`cmd/typryx` moved to 83.0% (from 82.8%), `internal/service` to 94.6% (from 94.5%),
`internal/api` unchanged at 98.9%. Nineteen planted faults (CLAUDE.md invariants 35 to 38)
were each caught by a named test.

`scripts/gates-have-teeth.sh` runs 29 cases: 22 plant a fault and require the gate to
fail, 7 plant a non-fault and require the gate to pass. Eleven defects
were found in a whole-file review on 2026-09-25 and fixed red-first (see CLAUDE.md for
the mutants each fix's test catches); a twelfth, the `required: null` schema defect
above, was found afterward by a real MCP client rather than by any test in this
repository, and is now covered.

## Limits

- **`typryx wardryx-proxy` was run against stand-ins and once in a cloud cluster.** Its tests
  put it in front of a fake upstream and use the `stub` backend or a controllable fake, and the
  built binary was run once the same way (a stand-in upstream, the stub backend, loopback). On
  2026-12-10 it ran in a stack-k8s cluster in AWS eu-central-1 in front of a real wardryx with
  the `jev` backend (`jev-1.14.0`); the ask timeout default and the rule for arguments over
  wardryx's cap come from that run. The caller side
  (tokenfuse sending `tool_call` with `name`, `arguments`, `target` and `arguments_truncated`,
  and reading `TOKENFUSE_WARDRYX_URL`) follows tokenfuse's source and its change that sends the
  tool call. A slow typryx
  still costs each eligible decision up to the ask timeout; there is no circuit breaker. The
  proxy cannot know which policies read the signal, so every eligible decide request is one ask.

- **`stub` answers mean nothing about any real question.** It is deterministic and free,
  for tests and demos only.
- **LLM token probabilities are often overconfident and uncalibrated, and now this is
  measured rather than anecdotal.** The [Calibration](#calibration) section's table is the
  proof: `qwen2.5:3b` states 0.995 mean confidence while being right half the time on 60
  arithmetic items. Calibration reports this; it does not fix it, threshold it, or act on
  it in any way.
- **60 items is a small, informal sample.** It is enough to show gross overconfidence, not
  enough to bound a Brier score or ECE precisely; a bin with only a handful of items in
  it is noisy, which is why `--json` reports each bin's own `n` rather than only the
  rolled-up number.
- **Arithmetic is one narrow task.** The calibration figures describe
  `eval.outcome_met`'s "is this arithmetic answer correct" on arithmetic items; they are
  not figures for any other template, question type, or domain.
- **Calibration takes no automatic action on a `drift` verdict.** It is reported, with
  `--emit` writing one event for a human or another system to read; nothing in this
  repository turns it into a `deny`, a cap change, or any other enforcement.
- **A hostile state can still steer the model's answer.** typryx keeps the state
  structurally delimited (a fenced, JSON-escaped block, with a system message saying it
  is data, not instructions), which is a containment measure, not injection resistance:
  a sufficiently adversarial state may still change what the model says about it.
- **The openai-logprobs backend is unpriced unless a price is configured.**
  `TYPRYX_OPENAI_PRICE_PER_MTOK_INPUT`/`_OUTPUT` default to `0`; a paid endpoint whose
  operator never sets them still reports `cost_usd: 0` for every call, tracking nothing.
- **The metering headers and the daily cap are covered by unit and process-level tests
  and one live run.** Measured 2026-09-25 on this Mac:
  a real tokenfuse build (`TAIPANBOX/tokenfuse`, binary already built, not rebuilt for
  this) on loopback in front of a local Ollama (`qwen2.5:7b`), and typryx's
  `openai-logprobs` backend pointed at it. With `TYPRYX_OPENAI_METER_HEADERS` unset, an
  ask came back `unanswered`/`backend_error` (tokenfuse's own log: `server error
  status=400`, its metering_required refusal); with it set to `1` and a `run_id` on the
  ask, the same ask answered normally, and `tokenfuse sql "SELECT * FROM calls"`
  showed one row with `run_id=live-run-002` and
  `agent_id=agent://demo.example/tester`, exactly what the ask carried. One run, one
  model, one gateway build.
- **The jev backend was measured on one benchmark, from one laptop, one ask at a
  time.** Eight hand-written asks and one wrong-key ask on 2026-09-30 (see
  [Jev backend](#jev-backend)), then the frozen 434-question test split of
  [typryx-evalset](https://github.com/TAIPANBOX/typryx-evalset) the same day. The
  accuracy and calibration figures in [Jev backend](#jev-backend) describe that
  synthetic set, not any customer's own questions; per-family figures rest on about 70
  questions each.
- **The vendor does not publish Jev's rate limits, maximum state size, or maximum
  questions per call.** `retryDelay`'s 2-second cap is this repository's own choice, not
  a vendor-stated number.
- **Without `TYPRYX_ACCEPT_KEY_IN_META`, typryx records no agent behind the tokenfuse
  broker.** The broker forwards no identity to a named upstream by itself, and
  tokenfuse is deliberately not changed for typryx; see [Connect it](#connect-it). With
  the flag on and the broker's own vault carrying a scoped secret, typryx can now name
  the agent that credential is bound to in its own journal; that identity is still
  typryx's own `TYPRYX_KEYS` mapping, one credential at a time, not a general identity
  channel from the broker, and an operator who wants a distinct agent per caller has to
  provision a distinct credential and `TOKENFUSE_MCP_SECRET_SCOPES` rule per one.
- **The launchers install it only when asked.** `TYPED_MODE=jev|own-model|off`
  (stack-single v1.1.16) and `--typed-mode` (stack-k8s v1.1.22, stack-up from `main`)
  default to `off`; `--with-typed` alone still gives the `stub` backend. stack-single's
  `own-model` mode was run through compose against a local `qwen2.5:7b` on 2026-09-30,
  on one Mac; stack-k8s's modes are validated client-side.
- **typryx runs the loop up to the export; the fine-tune is the customer's.** The loop
  (ask, truth, training log, export, on the `stub` backend) is proved by tests and by the
  built binary. Training a model on an exported file and serving the result through
  `openai-logprobs` happen outside typryx.
- **The export cannot tell where a truth came from.** It pairs a state with whatever
  `label` was posted to `/v1/outcome`; if a poster copied a model's answer in as a truth,
  that answer becomes a label, and the `source` field is the poster's own claim.
- **The training log has no rotation, retention or deletion.** It grows until an
  operator removes it, it is not encrypted beyond file permissions, and a line lost to a
  write failure is counted at `GET /healthz` but not retried. Every write is fsynced.
- **Class balance, deduplication and sampling are the customer's job.** An export is
  every answer that has a truth, in log order, not a balanced or de-duplicated set.
- **The manifest test and the Docker and tokenfuse runs ran on one development Mac, on these
  commits.**

## Status

- [x] **Phase A**: the core, HTTP-only: templates, the stub backend, the journal, the
      ledger, the door, the spend cap, `components.json` proved against the real binary.
- [x] **Phase B1**: the MCP surface (`initialize`, `tools/list`, `tools/call`).
- [x] **Phase B2**: run behind a real tokenfuse MCP broker, and from Claude Code as a
      real MCP client (see [Connect it](#connect-it)).
- [x] **Phase C**: a local `openai-logprobs` backend against an OpenAI-compatible
      endpoint, measured against Ollama 0.34.2 (`qwen2.5:3b`, `qwen2.5:7b`); see
      [Local model backend](#local-model-backend).
- [x] **Phase E**: calibration (`typryx calibration`), measured against `stub`,
      `qwen2.5:3b`, and `qwen2.5:7b`; see [Calibration](#calibration).
- [x] **Phase D**: the `jev` backend is built, tested against a replayed wire shape,
      run live on 2026-09-30 over all four example templates, and measured the
      same day on typryx-evalset's 434-question test split. See
      [Jev backend](#jev-backend).
- [x] **Phase F**: the four event types are registered in agent-passport's SPEC 6.2.
- [x] **Phase G**: opt-in launcher wiring (stack-single, stack-up, stack-k8s) and a
      fourth starter template with a catalog gate. Since v0.2.0 all three launchers
      put tokenfuse's MCP broker in front of typryx and its journal on the shared
      event bus; an ask through the broker was measured answered in each.
- [x] **Phase H**: verdryx's `typed` grader asks typryx and posts human labels back
      to `/v1/outcome`.
- [x] **Training log**: an opt-in local log of answered questions and
      `typryx export --training`, so a customer can tune a model of their own. See [Your own
      model](#your-own-model-trained-on-your-own-questions).
- [x] **Benchmark**: Jev, a local `qwen2.5:7b` and a fixed default measured on the
      frozen 434-question test split of typryx-evalset on 2026-09-30; see
      [Jev backend](#jev-backend) and [VALIDATION.md](VALIDATION.md).
- [ ] **Phase I**: verdryx's judge bake-off with a live Jev, prepared in its
      `examples/bakeoff`; a key and a spend decision exist since 2026-09-30, and the
      bake-off is the next step.
- [ ] **Deeper consumers** (wardryx, tokenfuse's router, costcrew, engram), only if
      phase I shows they are worth it.

Next: verdryx's judge bake-off (phase I) against the live Jev.
