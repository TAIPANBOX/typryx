// Package wardryxproxy is a reverse proxy placed in front of wardryx, between a
// caller (the tokenfuse MCP broker) and wardryx's /v1/decide.
//
// It forwards every request to wardryx unchanged, method, path, query, headers
// (Authorization included) and body, and never alters wardryx's response. The
// one exception is POST /v1/decide whose JSON body carries a tool call: for
// that, typryx is asked in-process (service.Service, so the template's egress
// filter, the caps, the answer ledger and the journal all apply exactly as for
// any other ask) what class of risk the call is, and if it answers in time with
// a valid choice, one signal is appended to the request's `signals` and the
// modified body goes on. Any failure to get that answer (an error, a timeout,
// `unanswered`, a refusal, a cap) forwards the original bytes untouched.
//
// One rule changes a tool call itself: arguments over wardryx's 12 KiB cap as
// compact JSON are dropped and the call marked arguments_truncated, exactly as
// the tokenfuse broker sends such a call, so a call reaches wardryx the same
// way whether it came through the broker or straight here. Arguments over the
// cap only by whitespace are sent compact, as the broker sends them.
//
// What became of each decision is in Stats, and Stats.Summary reduces it to the
// shares that reached wardryx without a signal, timed out, or went unanswered.
// The counters are served for an alert by MetricsHandler, on an address of
// their own, and a summary line with the shares over the last interval reaches
// the log once a minute while decisions arrive.
//
// That is what keeps wardryx generic: it reads `signals` and names no add-on,
// and a deployment without this proxy runs the identical wardryx. Wardryx can
// only turn a signal into a hold, never a deny, so a wrong signal costs a person
// a delay and nothing else. A missing signal is different: whether it holds a
// call is wardryx's policy, so a skipped truncated call and an ask that gave no
// signal are counted in Stats by reason, never passed on silently.
//
// If wardryx cannot be reached the proxy answers 502, so the caller's own
// fail mode decides what that means (tokenfuse: failmode=closed refuses).
package wardryxproxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/TAIPANBOX/typryx/internal/door"
	"github.com/TAIPANBOX/typryx/internal/service"
)

const (
	// DefaultTemplate is the question asked about a tool call.
	DefaultTemplate = "action.risk_class"
	// SignalSource is stamped on every signal this proxy adds.
	SignalSource = "typryx"
	// MaxBodyBytes is the most of a decide body the proxy reads at all. It is
	// the tokenfuse MCP broker's own default body bound (TOKENFUSE_MAX_BODY_BYTES,
	// 16 MiB): a tool call whose arguments the broker would have accepted and
	// dropped for their size is dropped the same way here. A larger body is
	// refused with a 413, as wardryx would refuse it, and never forwarded.
	MaxBodyBytes = 16 << 20
	// wardryxBodyBytes is wardryx's own cap on a request body (1 MiB).
	wardryxBodyBytes = 1 << 20
	// MaxBufferedBodyBytes is the most of a decide body read whole: wardryx's
	// cap plus room for a call the proxy shortens. A larger body, up to
	// MaxBodyBytes, is scanned instead (scanDecide), keeping at most this much
	// of it plus the arguments cap, so memory per request stays bounded
	// however large the body is. Once its arguments are taken out, such a body
	// either fits here or is refused with a 413, as wardryx would refuse it.
	MaxBufferedBodyBytes = wardryxBodyBytes + 64<<10
	// MaxToolArgumentsBytes is the most compact JSON of a tool call's arguments
	// wardryx accepts (its MaxToolArgumentsBytes, 12 KiB) and the tokenfuse
	// broker sends (TOOL_CALL_ARGUMENTS_CAP_BYTES). Over it, the broker sends the
	// call with no arguments and arguments_truncated, and so does this proxy.
	MaxToolArgumentsBytes = 12 << 10
	// MaxSignals mirrors wardryx's cap: a request already at it is forwarded
	// as it is rather than made one too long.
	MaxSignals = 16
	// SkipLogInterval is the least time between two log lines for truncated
	// calls. The first skip logs at once; the skips in between are counted in
	// Stats and reported as a number on the next line.
	SkipLogInterval = 10 * time.Second
	// SummaryLogInterval is the least time between two summary lines while
	// decisions arrive. LogSummary writes one more whenever it is called.
	SummaryLogInterval = time.Minute
	// SummaryMessage is the message of every summary line.
	SummaryMessage = "wardryx-proxy decisions so far"
	// SummaryWarnTimeoutShare is the share of the decisions in one interval
	// whose ask timed out at which the summary line becomes a warning.
	SummaryWarnTimeoutShare = 0.05

	decidePath = "/v1/decide"
)

// The reasons an ask gave no signal.
const (
	ReasonUnanswered = "unanswered"
	ReasonRefused    = "refused"
	ReasonInvalid    = "invalid_answer"
	// ReasonArgumentsTruncated counts a tool call the proxy skipped because its
	// arguments were cut off before they reached it. typryx is never asked about
	// such a call, so this is a skip rather than a failed ask.
	ReasonArgumentsTruncated = "skipped:arguments_truncated"
	// ReasonArgumentsOverCap counts a tool call that arrived with its arguments
	// whole and over MaxToolArgumentsBytes. The proxy sent it on as the broker
	// sends such a call, without its arguments and marked arguments_truncated,
	// and did not ask typryx about it.
	ReasonArgumentsOverCap = "skipped:arguments_over_cap"
	// ReasonNotSigned counts a decision whose request has a shape a signal
	// cannot be added to (a target that is not text, signals that are not a
	// list or already at wardryx's cap). typryx is not asked.
	ReasonNotSigned = "not_signed"
	// ReasonAmbiguousMember counts a decide body with two member names that
	// are equal in any letter case, at the top level or inside its tool call.
	// wardryx keeps the last of two such members and merges two tool call
	// objects; the proxy re-encodes through a map that sorts its keys, so it
	// cannot change such a body without changing what wardryx reads. It goes
	// on untouched, with no signal.
	ReasonAmbiguousMember = ReasonNotSigned + ":ambiguous_member"
	// ReasonTrailingData counts a decide body with something after its JSON
	// object. wardryx reads the first value and ignores the rest; the proxy
	// does not guess, and forwards it untouched with no signal.
	ReasonTrailingData = ReasonNotSigned + ":trailing_data"

	// reasonTimeout is the no-signal class of an ask that ran out of its time.
	reasonTimeout = ReasonUnanswered + ":timeout"
)

// Stats counts what the proxy did with decide requests it could have signed.
// NoSignal is keyed by reason, skips included.
type Stats struct {
	// Decisions is every decide request carrying a tool call with a name,
	// counted once its outcome is known: signalled, or one NoSignal reason.
	Decisions int64
	Asked     int64
	Signalled int64
	NoSignal  map[string]int64
}

// Summary is what Stats says about decisions: decide requests carrying a tool
// call with a name, whatever became of them. A wardryx that could not be
// reached is the caller's fail mode, not a decision without a signal, and is
// left out.
type Summary struct {
	Decisions int64
	Signalled int64
	// NoSignal is every decision that reached wardryx without a signal.
	NoSignal int64
	// Timeout is the asks that ran out of the proxy's ask timeout.
	Timeout int64
	// Unanswered is every unanswered ask, timeouts included.
	Unanswered int64
	// The shares are of Decisions, 0 when there were none.
	NoSignalShare   float64
	TimeoutShare    float64
	UnansweredShare float64
}

// Summary reduces s to its decisions.
func (s Stats) Summary() Summary {
	var timeout, unanswered int64
	for k, v := range s.NoSignal {
		if strings.HasPrefix(k, ReasonUnanswered+":") {
			unanswered += v
			if k == reasonTimeout {
				timeout += v
			}
		}
	}
	d := s.Decisions
	out := Summary{Decisions: d, Signalled: s.Signalled, NoSignal: d - s.Signalled, Timeout: timeout, Unanswered: unanswered}
	if d > 0 {
		out.NoSignalShare = float64(out.NoSignal) / float64(d)
		out.TimeoutShare = float64(timeout) / float64(d)
		out.UnansweredShare = float64(unanswered) / float64(d)
	}
	return out
}

// Config is everything a Proxy is told.
type Config struct {
	// Upstream is wardryx's base URL.
	Upstream *url.URL
	// Service is typryx's own service layer, asked in-process.
	Service *service.Service
	// Template is the question template, DefaultTemplate unless configured.
	Template string
	// AskTimeout bounds one ask: the sub-budget carved out of the caller's own
	// timeout to wardryx, so a slow typryx costs a decision at most this much.
	AskTimeout time.Duration
	// Keys, when configured, makes the X-Typryx-Key header required on every
	// request and gives the journal its agent identity. The header is never
	// forwarded to wardryx.
	Keys door.Keys
	// Log receives one line per reason class, never a header or a body.
	Log *slog.Logger
	// Transport carries requests to wardryx. Nil builds one that ignores the
	// environment's proxy settings and passes bodies through undecoded.
	Transport http.RoundTripper
	// Now is the clock behind the skip log interval. Nil is the wall clock.
	Now func() time.Time
}

// Proxy forwards to Config.Upstream and adds a signal to a decide request that
// carries a tool call. Safe for concurrent use.
type Proxy struct {
	Config

	rp        *httputil.ReverseProxy
	asked     atomic.Int64
	mu        sync.Mutex
	decisions int64
	signalled int64
	noSignal  map[string]int64
	logged    map[string]bool
	// The skip log, one per reason: whether a line has been written, when, and
	// how many skips were held back since.
	skips map[string]*skipLog
	// The summary log: when the last line was written (or the proxy built),
	// and what it said.
	summaryAt   time.Time
	summaryLast Summary
}

type skipLog struct {
	logged bool
	last   time.Time
	held   int64
}

// New builds a Proxy from c.
func New(c Config) *Proxy {
	out := &Proxy{Config: c}
	if out.Template == "" {
		out.Template = DefaultTemplate
	}
	if out.Log == nil {
		out.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if out.Now == nil {
		out.Now = time.Now
	}
	if out.Transport == nil {
		out.Transport = &http.Transport{
			// No environment proxy, and a dialer that connects to the upstream
			// and nowhere else: a caller's Authorization goes to the upstream it
			// was configured for even if a later change to the rewrite below
			// pointed a request somewhere new.
			Proxy:                 nil,
			DialContext:           upstreamOnly(c.Upstream),
			ResponseHeaderTimeout: 30 * time.Second,
			MaxIdleConnsPerHost:   16,
			IdleConnTimeout:       60 * time.Second,
			// The proxy never decodes or re-encodes a body it forwards.
			DisableCompression: true,
		}
	}
	out.noSignal = map[string]int64{}
	out.logged = map[string]bool{}
	out.skips = map[string]*skipLog{}
	out.summaryAt = out.Now()
	out.rp = &httputil.ReverseProxy{
		Transport: out.Transport,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(out.Upstream)
			// Rewrite mode drops these from the outgoing request; they are the
			// caller's own statement about the hop before the proxy, and the
			// proxy forwards a request unchanged.
			for _, h := range []string{"X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "Forwarded"} {
				if v, ok := pr.In.Header[h]; ok {
					pr.Out.Header[h] = v
				}
			}
		},
		// A failure to reach wardryx is a 502 with a fixed body: never the
		// dial error, which names the upstream's address.
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if !errors.Is(err, context.Canceled) {
				out.noteUpstreamFailure(err)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `{"error":"the upstream could not be reached"}`+"\n")
		},
		ErrorLog: nil,
	}
	// ReverseProxy's own failure messages go through the standard logger, since
	// ErrorLog is nil. They carry the transport's error text, which names no
	// request header, so no credential can be in them.
	return out
}

func (p *Proxy) noteUpstreamFailure(err error) {
	class := "upstream_unreachable"
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		class = "upstream_timeout"
	}
	p.mu.Lock()
	first := !p.logged[class]
	p.logged[class] = true
	p.noSignal[class]++
	p.mu.Unlock()
	if first {
		p.Log.Warn("wardryx could not be reached; callers get a 502 and their own fail mode decides", "reason", class)
	}
}

// ServeHTTP forwards r to wardryx, signing it first when it is a decide
// request carrying a tool call.
func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	presented := r.Header.Get(door.KeyHeader)
	if p.Keys.Configured() && !p.Keys.Allow(presented) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":"unauthorized"}`+"\n")
		return
	}
	agent := p.Keys.Identity(presented)
	// typryx's own credential is for typryx; wardryx is never shown it.
	r.Header.Del(door.KeyHeader)

	if r.Method == http.MethodPost && r.URL.Path == decidePath {
		status := p.sign(r, agent)
		p.maybeLogSummary()
		switch status {
		case http.StatusBadRequest:
			http.Error(w, `{"error":"could not read the request body"}`, http.StatusBadRequest)
			return
		case http.StatusRequestEntityTooLarge:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			_, _ = io.WriteString(w, `{"error":"request body too large"}`+"\n")
			return
		}
	}
	p.rp.ServeHTTP(w, r)
}

// sign reads r's body and sets r.Body to what wardryx is to receive: the same
// body plus one signal when typryx classifies the tool call in time, the call
// as the broker sends it when its arguments are over the cap, and otherwise
// exactly the bytes the caller sent. It returns 0, or the status to answer
// with instead of forwarding: 400 when the body could not be read, 413 when it
// is too large for wardryx and is not a tool call the oversize rule shortens.
func (p *Proxy) sign(r *http.Request, agent string) int {
	if r.Body == nil || r.Body == http.NoBody {
		return 0
	}
	buf, err := io.ReadAll(io.LimitReader(r.Body, MaxBufferedBodyBytes+1))
	if err != nil {
		return http.StatusBadRequest
	}
	if len(buf) > MaxBufferedBodyBytes {
		return p.signLarge(r, agent, buf)
	}
	_ = r.Body.Close()
	if signed, ok := p.rewrite(r.Context(), agent, buf, false); ok {
		setBody(r, signed)
		return 0
	}
	r.Body = io.NopCloser(bytes.NewReader(buf))
	return 0
}

// signLarge handles a decide body over MaxBufferedBodyBytes, of which head is
// the part already read. It is scanned rather than read whole: what is kept is
// the body without its tool call's arguments, and the arguments only up to the
// cap. When that is a tool call whose arguments are over the cap, or over it
// only by whitespace, the call goes on as the broker would send it. Anything
// else that large is refused with a 413, as wardryx refuses a body over its
// own cap, without being forwarded.
func (p *Proxy) signLarge(r *http.Request, agent string, head []byte) int {
	defer func() { _ = r.Body.Close() }()
	res, err := scanDecide(io.MultiReader(bytes.NewReader(head), r.Body), MaxBodyBytes, MaxBufferedBodyBytes, MaxToolArgumentsBytes)
	if err != nil {
		if !errors.Is(err, errTooLarge) && !errors.Is(err, errMalformed) {
			return http.StatusBadRequest
		}
		return http.StatusRequestEntityTooLarge
	}
	// Only a named tool call carrying arguments is one the rule applies to.
	var obj map[string]json.RawMessage
	if !res.SawArgs || json.Unmarshal(res.Body, &obj) != nil {
		return http.StatusRequestEntityTooLarge
	}
	// Two members equal in any letter case: the proxy cannot shorten such a
	// body without changing what wardryx reads, and wardryx refuses one this
	// large anyway.
	if unreadable(res.Body, false) != "" {
		return http.StatusRequestEntityTooLarge
	}
	if present, _ := canonicalCall(obj); !present || !namedCall(obj["tool_call"]) {
		return http.StatusRequestEntityTooLarge
	}
	body := res.Body
	if !res.Over {
		b, ok := withCall(obj, obj["tool_call"], res.Args)
		if !ok {
			return http.StatusRequestEntityTooLarge
		}
		body = b
	}
	out, ok := p.rewrite(r.Context(), agent, body, res.Over)
	if !ok {
		if res.Over {
			return http.StatusRequestEntityTooLarge
		}
		out = body
	}
	setBody(r, out)
	return 0
}

// namedCall says rawCall is a tool call object with a name that is not blank,
// the test rewrite applies before it treats a request as a decision.
func namedCall(rawCall json.RawMessage) bool {
	var tc toolCall
	var name string
	return json.Unmarshal(rawCall, &tc) == nil && json.Unmarshal(tc.Name, &name) == nil && strings.TrimSpace(name) != ""
}

// setBody replaces r's body with b.
func setBody(r *http.Request, b []byte) {
	r.Body = io.NopCloser(bytes.NewReader(b))
	r.ContentLength = int64(len(b))
	r.Header.Del("Content-Length") // the transport frames the body from ContentLength
}

// toolCall is the part of a tool_call this proxy reads.
type toolCall struct {
	Name      json.RawMessage `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
	Target    json.RawMessage `json:"target"`
	Truncated json.RawMessage `json:"arguments_truncated"`
}

// rewrite returns the body wardryx is to receive instead of body, or false when
// it receives body exactly as it came. argsDropped says the scanner already
// took out arguments that were over the cap.
//
// Two things change a body. A tool call whose arguments are over
// MaxToolArgumentsBytes as compact JSON is sent as the tokenfuse broker sends
// one: without its arguments and marked arguments_truncated, and typryx is not
// asked about it. Arguments over the cap only because of their whitespace are
// sent compact, as the broker sends them. And a tool call typryx classifies in
// time gets one signal appended.
//
// A request whose tool call has a name is a decision, and each decision is
// counted once, with its outcome, when rewrite returns.
func (p *Proxy) rewrite(ctx context.Context, agent string, body []byte, argsDropped bool) ([]byte, bool) {
	first, trailing := firstValue(body)
	var obj map[string]json.RawMessage
	if json.Unmarshal(first, &obj) != nil || obj == nil {
		return nil, false
	}
	if !hasMember(obj, "tool_call") {
		return nil, false
	}
	// From here the body is a decision. A body the proxy cannot read exactly
	// as wardryx reads it goes on untouched, before anything re-encodes it.
	if reason := unreadable(first, trailing); reason != "" {
		// Counted as a decision only when one of its tool calls has a name,
		// the test every other decision passes (invariant 45).
		if anyNamedCall(first) {
			p.noSignalFor(reason)
			p.record(reason)
		}
		return nil, false
	}
	canonicalCall(obj)
	rawCall := obj["tool_call"]
	var tc toolCall
	if json.Unmarshal(rawCall, &tc) != nil {
		return nil, false
	}
	var name string
	if json.Unmarshal(tc.Name, &name) != nil || strings.TrimSpace(name) == "" {
		return nil, false
	}
	outcome := ReasonNotSigned
	defer func() { p.record(outcome) }()

	args := bytes.TrimSpace(tc.Arguments)
	hasArgs := argsDropped || (len(args) > 0 && !bytes.Equal(args, []byte("null")))
	// Arguments the caller could not send are not arguments: classifying a tool
	// name alone would be a guess dressed as an answer. Only an absent, null or
	// false marker is "not truncated"; anything else is read as truncated. A
	// call marked true that still carries arguments is one wardryx refuses, so
	// it goes on without them, as the broker sends a cut-off call.
	if t := bytes.TrimSpace(tc.Truncated); len(t) > 0 && !bytes.Equal(t, []byte("null")) && !bytes.Equal(t, []byte("false")) {
		outcome = ReasonArgumentsTruncated
		p.skip(ReasonArgumentsTruncated)
		if bytes.Equal(t, []byte("true")) && hasArgs {
			return withCall(obj, rawCall, nil)
		}
		return nil, false
	}

	// One rule for arguments over the cap, whichever way the call came.
	changed := false
	if argsDropped || len(args) > MaxToolArgumentsBytes {
		var compact bytes.Buffer
		if argsDropped || json.Compact(&compact, args) != nil || compact.Len() > MaxToolArgumentsBytes {
			outcome = ReasonArgumentsOverCap
			p.skip(ReasonArgumentsOverCap)
			return withCall(obj, rawCall, nil)
		}
		args = compact.Bytes()
		if _, ok := withCall(obj, rawCall, args); !ok {
			return nil, false
		}
		changed = true
	}
	// Past this point a call gets no signal and goes on as it came, or, if its
	// arguments were compacted, as the broker would have sent it.
	unsigned := func() ([]byte, bool) {
		if !changed {
			return nil, false
		}
		out, err := marshal(obj)
		return out, err == nil
	}
	notSigned := func(why string) ([]byte, bool) {
		outcome = ReasonNotSigned + ":" + why
		p.noSignalFor(outcome)
		return unsigned()
	}

	var target string
	if t := bytes.TrimSpace(tc.Target); len(t) > 0 && !bytes.Equal(t, []byte("null")) {
		if json.Unmarshal(t, &target) != nil {
			return notSigned("target_not_text")
		}
	}
	if len(args) == 0 || bytes.Equal(args, []byte("null")) {
		args = []byte("{}")
	}
	// wardryx reads "signals" in any letter case. The signal is appended to
	// that member, renamed to its own spelling, so a caller's own signals are
	// never shadowed by the appended list.
	canonicalKey(obj, "signals")
	var existing []json.RawMessage
	if s := bytes.TrimSpace(obj["signals"]); len(s) > 0 && !bytes.Equal(s, []byte("null")) {
		if json.Unmarshal(s, &existing) != nil {
			return notSigned("signals_not_a_list")
		}
	}
	if len(existing) >= MaxSignals {
		return notSigned("signals_at_cap")
	}

	state, err := marshal(struct {
		Tool      string          `json:"tool"`
		Arguments json.RawMessage `json:"arguments"`
		Target    string          `json:"target"`
	}{name, args, target})
	if err != nil {
		return notSigned("state")
	}
	runID := ""
	var rid string
	canonicalKey(obj, "run_id")
	if json.Unmarshal(obj["run_id"], &rid) == nil && door.ValidRunID(rid) {
		runID = rid
	}

	p.asked.Add(1)
	askCtx, cancel := context.WithTimeout(ctx, p.AskTimeout)
	defer cancel()
	res, refusal := p.Service.Ask(askCtx, service.Caller{AgentID: agent, RunID: runID},
		service.AskRequest{Template: p.Template, State: state, RunID: runID})
	if refusal != nil {
		outcome = ReasonRefused + ":" + refusal.Code
		p.noSignalFor(outcome)
		return unsigned()
	}
	if res.Unanswered {
		reason := res.Reason
		if reason == "" {
			reason = "unknown"
		}
		outcome = ReasonUnanswered + ":" + reason
		p.noSignalFor(outcome)
		return unsigned()
	}
	value, ok := res.Answer.(string)
	prob, has := res.Probabilities[value]
	if !ok || value == "" || !has || math.IsNaN(prob) || prob < 0 || prob > 1 || res.Type != "choice" || res.AnswerID == "" {
		outcome = ReasonInvalid
		p.noSignalFor(outcome)
		return unsigned()
	}
	sig, err := marshal(map[string]any{
		"name": p.Template, "value": value, "probability": prob, "source": SignalSource, "answer_id": res.AnswerID,
	})
	if err != nil {
		outcome = ReasonInvalid
		p.noSignalFor(outcome)
		return unsigned()
	}
	list, err := marshal(append(existing, sig))
	if err != nil {
		return notSigned("encoding")
	}
	obj["signals"] = list
	out, err := marshal(obj)
	if err != nil {
		return notSigned("encoding")
	}
	outcome = outcomeSignalled
	p.recovered()
	return out, true
}

// outcomeSignalled is the outcome of a decision that got its signal.
const outcomeSignalled = ""

// record counts one decision and its outcome, together, so a snapshot never
// sees a decision without its outcome or an ask still in flight as one that
// went without a signal.
func (p *Proxy) record(outcome string) {
	p.mu.Lock()
	p.decisions++
	if outcome == outcomeSignalled {
		p.signalled++
	} else {
		p.noSignal[outcome]++
	}
	p.mu.Unlock()
}

// canonicalCall finds the top-level member that is the tool call. wardryx reads
// member names without regard to case, so TOOL_CALL is a tool call to it, and
// must be one here. A single member under another case is renamed to
// "tool_call" in obj; two or more that differ only in case are ambiguous and
// left alone.
func canonicalCall(obj map[string]json.RawMessage) (present, ambiguous bool) {
	return canonicalKey(obj, "tool_call")
}

// canonicalKey is canonicalCall for any top-level member wardryx reads: a
// single member whose name is key in another letter case is renamed to key in
// obj, and two or more that differ only in case are ambiguous and left alone.
// rewrite has already refused a body with two such members (unreadable), so
// there it only renames, and the member the proxy reads or writes is the one
// wardryx reads.
func canonicalKey(obj map[string]json.RawMessage, key string) (present, ambiguous bool) {
	var keys []string
	for k := range obj {
		if strings.EqualFold(k, key) {
			keys = append(keys, k)
		}
	}
	switch len(keys) {
	case 0:
		return false, false
	case 1:
		if keys[0] != key {
			obj[key] = obj[keys[0]]
			delete(obj, keys[0])
		}
		return true, false
	}
	return true, true
}

// hasMember says obj has a member whose name is key in any letter case.
func hasMember(obj map[string]json.RawMessage, key string) bool {
	for k := range obj {
		if strings.EqualFold(k, key) {
			return true
		}
	}
	return false
}

// firstValue returns the first JSON value in body, and whether anything but
// space follows it. wardryx decodes the first value of a decide body and
// ignores what follows; json.Unmarshal would refuse the whole body instead.
func firstValue(body []byte) (first []byte, trailing bool) {
	dec := json.NewDecoder(bytes.NewReader(body))
	var raw json.RawMessage
	if dec.Decode(&raw) != nil {
		return body, false
	}
	return raw, len(bytes.TrimSpace(body[dec.InputOffset():])) > 0
}

// unreadable gives the reason the proxy cannot change obj, a decide body's
// first JSON value, without changing what wardryx reads from it, or "" when it
// can. Two member names equal in any letter case, at the top level or inside
// any member that is the tool call, make it ambiguous: wardryx keeps the last
// of two top-level members and merges two tool call objects, while the proxy
// reads a map that keeps one and re-encodes its keys sorted, which reorders
// such a pair. Something after the object makes it trailing.
func unreadable(obj []byte, trailing bool) string {
	if trailing {
		return ReasonTrailingData
	}
	top, ok := memberNames(obj)
	if !ok || foldTwice(top) {
		return ReasonAmbiguousMember
	}
	for _, m := range top {
		if strings.EqualFold(m.name, "tool_call") {
			if inner, ok := memberNames(m.value); ok && foldTwice(inner) {
				return ReasonAmbiguousMember
			}
		}
	}
	return ""
}

// anyNamedCall says a member of obj whose name is tool_call in any letter case
// holds a name member, in any letter case, that is text and not blank. Every
// such member counts, not only the last: wardryx merges two tool call objects,
// and a later null does not clear an earlier name.
func anyNamedCall(obj []byte) bool {
	top, _ := memberNames(obj)
	for _, m := range top {
		if !strings.EqualFold(m.name, "tool_call") {
			continue
		}
		inner, _ := memberNames(m.value)
		for _, f := range inner {
			var name string
			if strings.EqualFold(f.name, "name") && json.Unmarshal(f.value, &name) == nil && strings.TrimSpace(name) != "" {
				return true
			}
		}
	}
	return false
}

// member is one name and its raw value, in the order a JSON object holds them.
type member struct {
	name  string
	value json.RawMessage
}

// memberNames lists the members of the JSON object b in order, duplicates
// kept, or says b is not an object.
func memberNames(b []byte) ([]member, bool) {
	dec := json.NewDecoder(bytes.NewReader(b))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, false
	}
	var out []member
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, false
		}
		name, ok := t.(string)
		if !ok {
			return nil, false
		}
		var v json.RawMessage
		if dec.Decode(&v) != nil {
			return nil, false
		}
		out = append(out, member{name, v})
	}
	return out, true
}

// foldTwice says two of ms have names equal in any letter case, the same
// spelling included, by strings.EqualFold, which is how encoding/json matches
// a name to a field. It is linear in the number of members.
func foldTwice(ms []member) bool {
	seen := make(map[string]bool, len(ms))
	for _, m := range ms {
		k := foldKey(m.name)
		if seen[k] {
			return true
		}
		seen[k] = true
	}
	return false
}

// foldKey maps every rune of s to the least rune of its simple case-folding
// orbit, so foldKey(a) == foldKey(b) exactly when strings.EqualFold(a, b).
func foldKey(s string) string {
	var b strings.Builder
	for _, r := range s {
		least := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			if f < least {
				least = f
			}
		}
		b.WriteRune(least)
	}
	return b.String()
}

// withCall sets obj's tool_call to rawCall with its arguments replaced: by
// args, or, when args is nil, by nothing and arguments_truncated. A key that
// differs from "arguments" or "arguments_truncated" only in case is one wardryx
// reads as that field, so it goes too. It returns the new body.
func withCall(obj map[string]json.RawMessage, rawCall json.RawMessage, args []byte) ([]byte, bool) {
	var call map[string]json.RawMessage
	if json.Unmarshal(rawCall, &call) != nil || call == nil {
		return nil, false
	}
	for k := range call {
		if strings.EqualFold(k, "arguments") || strings.EqualFold(k, "arguments_truncated") {
			delete(call, k)
		}
	}
	if args == nil {
		call["arguments_truncated"] = json.RawMessage("true")
	} else {
		call["arguments"] = json.RawMessage(args)
	}
	c, err := marshal(call)
	if err != nil {
		return nil, false
	}
	obj["tool_call"] = c
	out, err := marshal(obj)
	return out, err == nil
}

// marshal is json.Marshal without the HTML escaping, which would turn each <, >
// and & the caller sent into six bytes and could push arguments that fit the
// cap over it on their way to wardryx.
func marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

// skip logs a tool call typryx was not asked about, under reason (record counts
// it, exactly). The log line is rate limited per reason: the first skip logs at
// once, and after that a line is written at most once per SkipLogInterval,
// reporting how many skips were held back since the previous line. A clock that
// steps backwards logs again rather than going quiet. The line names the reason
// and nothing the request carried.
func (p *Proxy) skip(reason string) {
	now := p.Now()
	p.mu.Lock()
	sl := p.skips[reason]
	if sl == nil {
		sl = &skipLog{}
		p.skips[reason] = sl
	}
	if since := now.Sub(sl.last); sl.logged && since >= 0 && since < SkipLogInterval {
		sl.held++
		p.mu.Unlock()
		return
	}
	held := sl.held
	sl.held = 0
	sl.logged = true
	sl.last = now
	p.mu.Unlock()
	msg := "no risk signal added: the tool call's arguments were truncated, so typryx was not asked and wardryx receives the call without one"
	if reason == ReasonArgumentsOverCap {
		msg = "no risk signal added: the tool call's arguments are over wardryx's cap, so they were dropped and the call marked arguments_truncated, as the tokenfuse broker sends it, and typryx was not asked"
	}
	p.Log.Warn(msg, "reason", reason, "suppressed", held)
}

// noSignalFor logs a decision's no-signal class once until typryx next answers
// (record counts it). The line names the class and nothing the request carried.
func (p *Proxy) noSignalFor(class string) {
	p.mu.Lock()
	first := !p.logged[class]
	p.logged[class] = true
	p.mu.Unlock()
	if first {
		p.Log.Warn("no risk signal added; the request goes to wardryx as it came, and further asks that fail the same way are counted, not logged again until one answers", "reason", class)
	}
}

func (p *Proxy) recovered() {
	p.mu.Lock()
	if len(p.logged) > 0 {
		p.logged = map[string]bool{}
	}
	p.mu.Unlock()
}

// maybeLogSummary writes a summary line when SummaryLogInterval has passed
// since the last one.
func (p *Proxy) maybeLogSummary() {
	p.logSummary(false)
}

// LogSummary writes a summary line now, when there has been any decision. It is
// what the process calls at shutdown.
func (p *Proxy) LogSummary() {
	p.logSummary(true)
}

// logSummary writes one line with the summary: at most once per interval and
// only when decisions arrived since the last line, unless forced. The line
// gives the shares over the interval since the last line, which is what moves
// when something goes wrong, beside the shares since the start. It is a
// warning naming the timeout setting when the interval's timeout share reached
// SummaryWarnTimeoutShare. It carries counts and shares, never anything a
// request carried.
func (p *Proxy) logSummary(force bool) {
	now := p.Now()
	p.mu.Lock()
	if since := now.Sub(p.summaryAt); !force && since >= 0 && since < SummaryLogInterval {
		p.mu.Unlock()
		return
	}
	s := p.statsLocked().Summary()
	prev := p.summaryLast
	if s.Decisions == 0 || (!force && s.Decisions == prev.Decisions) {
		p.summaryAt = now
		p.mu.Unlock()
		return
	}
	p.summaryAt = now
	p.summaryLast = s
	p.mu.Unlock()
	win := windowOf(s, prev)
	attrs := []any{
		"window_decisions", win.Decisions,
		"window_no_signal_share", round4(win.NoSignalShare), "window_timeout_share", round4(win.TimeoutShare),
		"window_unanswered_share", round4(win.UnansweredShare),
		"decisions", s.Decisions, "signalled", s.Signalled, "no_signal", s.NoSignal,
		"timeout", s.Timeout, "unanswered", s.Unanswered,
		"no_signal_share", round4(s.NoSignalShare), "timeout_share", round4(s.TimeoutShare),
		"unanswered_share", round4(s.UnansweredShare), "ask_timeout", p.AskTimeout.String(),
	}
	if win.Timeout > 0 && win.TimeoutShare >= SummaryWarnTimeoutShare {
		p.Log.Warn(SummaryMessage, append(attrs, "hint",
			"asks ran out of time in this interval and those decisions reached wardryx without a signal; if the backend is slow or far away, raise TYPRYX_PROXY_ASK_TIMEOUT_MS")...)
		return
	}
	p.Log.Info(SummaryMessage, attrs...)
}

// windowOf is the summary of the decisions between prev and s.
func windowOf(s, prev Summary) Summary {
	w := Summary{
		Decisions: s.Decisions - prev.Decisions, Signalled: s.Signalled - prev.Signalled,
		NoSignal: s.NoSignal - prev.NoSignal, Timeout: s.Timeout - prev.Timeout, Unanswered: s.Unanswered - prev.Unanswered,
	}
	if w.Decisions > 0 {
		w.NoSignalShare = float64(w.NoSignal) / float64(w.Decisions)
		w.TimeoutShare = float64(w.Timeout) / float64(w.Decisions)
		w.UnansweredShare = float64(w.Unanswered) / float64(w.Decisions)
	}
	return w
}

func round4(f float64) float64 { return math.Round(f*1e4) / 1e4 }

// Stats is a snapshot of the counters.
func (p *Proxy) Stats() Stats {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.statsLocked()
}

// statsLocked is Stats with p.mu held.
func (p *Proxy) statsLocked() Stats {
	by := make(map[string]int64, len(p.noSignal))
	for k, v := range p.noSignal {
		by[k] = v
	}
	return Stats{Decisions: p.decisions, Asked: p.asked.Load(), Signalled: p.signalled, NoSignal: by}
}

// errNotTheUpstream is what the default transport answers for an address other
// than the configured upstream's.
var errNotTheUpstream = errors.New("the proxy connects only to its configured upstream")

// upstreamOnly returns the dialer of the default transport: it connects to the
// configured upstream's own host and port and to nothing else. The reverse proxy
// already rewrites every request to that host, so this is a second lock on the
// same fact, which holds even if the rewrite ever stops doing its job.
func upstreamOnly(upstream *url.URL) func(context.Context, string, string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	want := ""
	if upstream != nil {
		want = authority(upstream)
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if want == "" || !strings.EqualFold(addr, want) {
			return nil, errNotTheUpstream
		}
		return dialer.DialContext(ctx, network, addr)
	}
}

// authority is the host:port a transport dials for u, with the default port of
// its scheme filled in.
func authority(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	return net.JoinHostPort(u.Hostname(), port)
}
