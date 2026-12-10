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
// shares that reached wardryx without a signal, timed out, or went unanswered;
// a summary line reaches the log once a minute while decisions arrive.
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

	"github.com/TAIPANBOX/typryx/internal/door"
	"github.com/TAIPANBOX/typryx/internal/service"
)

const (
	// DefaultTemplate is the question asked about a tool call.
	DefaultTemplate = "action.risk_class"
	// SignalSource is stamped on every signal this proxy adds.
	SignalSource = "typryx"
	// MaxBodyBytes bounds how much of a decide request is read to look at. A
	// body over it is streamed through unchanged, never refused here. It is the
	// tokenfuse MCP broker's own default body bound (TOKENFUSE_MAX_BODY_BYTES,
	// 16 MiB), not wardryx's 1 MiB: a tool call whose arguments the broker would
	// have accepted and dropped for their size reaches wardryx the same way from
	// here, instead of as a body wardryx refuses with a 413.
	MaxBodyBytes = 16 << 20
	// MaxBufferedBodyBytes is not used yet (see the tests that define it).
	MaxBufferedBodyBytes = 1<<20 + 64<<10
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

	// reasonTimeout is the no-signal class of an ask that ran out of its time.
	reasonTimeout = ReasonUnanswered + ":timeout"
)

// Stats counts what the proxy did with decide requests it could have signed.
// NoSignal is keyed by reason, skips included.
type Stats struct {
	// Decisions is not filled yet (see the tests that define it).
	Decisions int64
	Asked     int64
	Signalled int64
	NoSignal  map[string]int64
}

// Summary is what Stats says about decisions: decide requests carrying a tool
// call the proxy could have signed, asked about or skipped. A wardryx that
// could not be reached is the caller's fail mode, not a decision without a
// signal, and is left out.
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
	var skipped, timeout, unanswered int64
	for k, v := range s.NoSignal {
		switch {
		case strings.HasPrefix(k, "skipped:"):
			skipped += v
		case strings.HasPrefix(k, ReasonUnanswered+":"):
			unanswered += v
			if k == reasonTimeout {
				timeout += v
			}
		}
	}
	d := s.Asked + skipped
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
	signalled atomic.Int64
	mu        sync.Mutex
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
		if !p.sign(r, agent) {
			http.Error(w, `{"error":"could not read the request body"}`, http.StatusBadRequest)
			return
		}
		p.maybeLogSummary()
	}
	p.rp.ServeHTTP(w, r)
}

// sign reads r's body and, when it is a decide request with a tool call typryx
// can classify in time, replaces it with the same body plus one signal. In every
// other case r.Body carries exactly the bytes the caller sent. It reports false
// only when the body could not be read at all.
func (p *Proxy) sign(r *http.Request, agent string) bool {
	if r.Body == nil || r.Body == http.NoBody {
		return true
	}
	buf, err := io.ReadAll(io.LimitReader(r.Body, MaxBodyBytes+1))
	if err != nil {
		return false
	}
	if len(buf) > MaxBodyBytes {
		// Too big to look at, and not ours to refuse: what was read goes first,
		// the rest follows, and wardryx answers as it answers.
		r.Body = readCloser{io.MultiReader(bytes.NewReader(buf), r.Body), r.Body}
		return true
	}
	_ = r.Body.Close()
	if signed, ok := p.rewrite(r.Context(), agent, buf); ok {
		r.Body = io.NopCloser(bytes.NewReader(signed))
		r.ContentLength = int64(len(signed))
		r.Header.Del("Content-Length") // the transport frames the body from ContentLength
		return true
	}
	r.Body = io.NopCloser(bytes.NewReader(buf))
	return true
}

type readCloser struct {
	io.Reader
	io.Closer
}

// toolCall is the part of a tool_call this proxy reads.
type toolCall struct {
	Name      json.RawMessage `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
	Target    json.RawMessage `json:"target"`
	Truncated json.RawMessage `json:"arguments_truncated"`
}

// rewrite returns the body wardryx is to receive instead of body, or false when
// it receives body exactly as it came.
//
// Two things change a body. A tool call whose arguments are over
// MaxToolArgumentsBytes as compact JSON is sent as the tokenfuse broker sends
// one: without its arguments and marked arguments_truncated, and typryx is not
// asked about it. Arguments over the cap only because of their whitespace are
// sent compact, as the broker sends them. And a tool call typryx classifies in
// time gets one signal appended.
func (p *Proxy) rewrite(ctx context.Context, agent string, body []byte) ([]byte, bool) {
	var obj map[string]json.RawMessage
	if json.Unmarshal(body, &obj) != nil || obj == nil {
		return nil, false
	}
	rawCall, present := obj["tool_call"]
	if !present {
		return nil, false
	}
	var tc toolCall
	if json.Unmarshal(rawCall, &tc) != nil {
		return nil, false
	}
	var name string
	if json.Unmarshal(tc.Name, &name) != nil || strings.TrimSpace(name) == "" {
		return nil, false
	}
	// Arguments the caller could not send are not arguments: classifying a tool
	// name alone would be a guess dressed as an answer. Only an absent, null or
	// false marker is "not truncated"; anything else is read as truncated.
	if t := bytes.TrimSpace(tc.Truncated); len(t) > 0 && !bytes.Equal(t, []byte("null")) && !bytes.Equal(t, []byte("false")) {
		p.skip(ReasonArgumentsTruncated)
		return nil, false
	}

	// One rule for arguments over the cap, whichever way the call came.
	args := bytes.TrimSpace(tc.Arguments)
	changed := false
	if len(args) > MaxToolArgumentsBytes {
		var compact bytes.Buffer
		if json.Compact(&compact, args) != nil || compact.Len() > MaxToolArgumentsBytes {
			out, ok := withCall(obj, rawCall, nil)
			if !ok {
				return nil, false
			}
			p.skip(ReasonArgumentsOverCap)
			return out, true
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

	var target string
	if t := bytes.TrimSpace(tc.Target); len(t) > 0 && !bytes.Equal(t, []byte("null")) {
		if json.Unmarshal(t, &target) != nil {
			return unsigned()
		}
	}
	if len(args) == 0 || bytes.Equal(args, []byte("null")) {
		args = []byte("{}")
	}
	var existing []json.RawMessage
	if s := bytes.TrimSpace(obj["signals"]); len(s) > 0 && !bytes.Equal(s, []byte("null")) {
		if json.Unmarshal(s, &existing) != nil {
			return unsigned()
		}
	}
	if len(existing) >= MaxSignals {
		return unsigned()
	}

	state, err := marshal(struct {
		Tool      string          `json:"tool"`
		Arguments json.RawMessage `json:"arguments"`
		Target    string          `json:"target"`
	}{name, args, target})
	if err != nil {
		return unsigned()
	}
	runID := ""
	var rid string
	if json.Unmarshal(obj["run_id"], &rid) == nil && door.ValidRunID(rid) {
		runID = rid
	}

	p.asked.Add(1)
	askCtx, cancel := context.WithTimeout(ctx, p.AskTimeout)
	defer cancel()
	res, refusal := p.Service.Ask(askCtx, service.Caller{AgentID: agent, RunID: runID},
		service.AskRequest{Template: p.Template, State: state, RunID: runID})
	if refusal != nil {
		p.noSignalFor(ReasonRefused + ":" + refusal.Code)
		return unsigned()
	}
	if res.Unanswered {
		reason := res.Reason
		if reason == "" {
			reason = "unknown"
		}
		p.noSignalFor(ReasonUnanswered + ":" + reason)
		return unsigned()
	}
	value, ok := res.Answer.(string)
	prob, has := res.Probabilities[value]
	if !ok || value == "" || !has || math.IsNaN(prob) || prob < 0 || prob > 1 || res.Type != "choice" || res.AnswerID == "" {
		p.noSignalFor(ReasonInvalid)
		return unsigned()
	}
	sig, err := marshal(map[string]any{
		"name": p.Template, "value": value, "probability": prob, "source": SignalSource, "answer_id": res.AnswerID,
	})
	if err != nil {
		p.noSignalFor(ReasonInvalid)
		return unsigned()
	}
	list, err := marshal(append(existing, sig))
	if err != nil {
		return unsigned()
	}
	obj["signals"] = list
	out, err := marshal(obj)
	if err != nil {
		return unsigned()
	}
	p.signalled.Add(1)
	p.recovered()
	return out, true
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

// skip counts a tool call typryx was not asked about, under reason. The count
// is exact. The log line is rate limited per reason: the first skip logs at
// once, and after that a line is written at most once per SkipLogInterval,
// reporting how many skips were held back since the previous line. A clock that
// steps backwards logs again rather than going quiet. The line names the reason
// and nothing the request carried.
func (p *Proxy) skip(reason string) {
	now := p.Now()
	p.mu.Lock()
	p.noSignal[reason]++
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

// noSignalFor counts a failed ask and logs its reason class once until typryx
// next answers. The line names the class and nothing the request carried.
func (p *Proxy) noSignalFor(class string) {
	p.mu.Lock()
	p.noSignal[class]++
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
// only when decisions arrived since the last line, unless forced. The line is a
// warning that names the timeout setting when an ask ran out of time since the
// last line. It carries counts and shares, never anything a request carried.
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
	attrs := []any{
		"decisions", s.Decisions, "signalled", s.Signalled, "no_signal", s.NoSignal,
		"timeout", s.Timeout, "unanswered", s.Unanswered,
		"no_signal_share", round4(s.NoSignalShare), "timeout_share", round4(s.TimeoutShare),
		"unanswered_share", round4(s.UnansweredShare), "ask_timeout", p.AskTimeout.String(),
	}
	if s.Timeout > prev.Timeout {
		p.Log.Warn(SummaryMessage, append(attrs, "hint",
			"asks ran out of time since the last line and those decisions reached wardryx without a signal; if the backend is slow or far away, raise TYPRYX_PROXY_ASK_TIMEOUT_MS")...)
		return
	}
	p.Log.Info(SummaryMessage, attrs...)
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
	return Stats{Asked: p.asked.Load(), Signalled: p.signalled.Load(), NoSignal: by}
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
