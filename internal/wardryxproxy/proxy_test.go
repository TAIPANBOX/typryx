package wardryxproxy_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TAIPANBOX/agent-stack-go/v2/event"
	"github.com/TAIPANBOX/typryx/internal/backend"
	"github.com/TAIPANBOX/typryx/internal/backend/backendtest"
	"github.com/TAIPANBOX/typryx/internal/door"
	"github.com/TAIPANBOX/typryx/internal/record"
	"github.com/TAIPANBOX/typryx/internal/service"
	"github.com/TAIPANBOX/typryx/internal/template"
	"github.com/TAIPANBOX/typryx/internal/wardryxproxy"
)

// The proxy sits between a caller (the tokenfuse MCP broker) and wardryx. Its
// whole contract is two sentences: forward everything, byte for byte, and on a
// decide request that carries a tool call add one signal to the body when
// typryx answers in time; any failure leaves the body exactly as it came.

const (
	bearerMarker = "Bearer SEKRET-BEARER-MARKER-77"
	argMarker    = "SECRET-ARGUMENT-MARKER-9f3"
	agentID      = "agent://demo.example/proxy"
)

// seen is one request as the fake wardryx received it.
type seen struct {
	Method string
	URI    string
	Header http.Header
	Body   []byte
}

// fakeWardryx records every request and answers with a fixed, odd response, so
// a byte-for-byte pass-through of the response is checkable too.
type fakeWardryx struct {
	srv  *httptest.Server
	mu   sync.Mutex
	reqs []seen
	// override, when set, answers instead of the fixed response.
	override http.HandlerFunc
}

const upstreamBody = "{\n  \"decision\": \"allow\",\n  \"reason\": \"as wardryx said it\"\n}\n"

func newFakeWardryx(t *testing.T) *fakeWardryx {
	t.Helper()
	f := &fakeWardryx{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.reqs = append(f.reqs, seen{Method: r.Method, URI: r.RequestURI, Header: r.Header.Clone(), Body: b})
		ov := f.override
		f.mu.Unlock()
		if ov != nil {
			ov(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Wardryx-Odd", "kept-as-is")
		w.Header().Add("Set-Cookie", "a=1")
		w.Header().Add("Set-Cookie", "b=2")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, upstreamBody)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeWardryx) all() []seen {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]seen(nil), f.reqs...)
}

func (f *fakeWardryx) last(t *testing.T) seen {
	t.Helper()
	r := f.all()
	if len(r) == 0 {
		t.Fatal("wardryx received no request")
	}
	return r[len(r)-1]
}

// rig is a proxy in front of a fake wardryx, with a real service behind it.
type rig struct {
	up      *fakeWardryx
	proxy   *httptest.Server
	p       *wardryxproxy.Proxy
	back    *backendtest.Backend
	journal string
	logs    *bytes.Buffer
}

type rigOpts struct {
	back       *backendtest.Backend // nil: the stub backend
	askTimeout time.Duration
	keys       string
	maxCalls   int64
	template   string            // "": the proxy's own default
	noLog      bool              // true: the proxy is built with no logger
	transport  http.RoundTripper // nil: the real transport to the fake wardryx
	clock      *fakeClock        // nil: the wall clock
}

func destructive() *backendtest.Backend {
	return &backendtest.Backend{Mode: backendtest.ModeOK, Answer: backend.Answer{
		Model: "bt-1",
		Probabilities: map[string]float64{
			"read_only": 0.02, "reversible_change": 0.02, "destructive": 0.94, "external_send": 0.01, "financial": 0.01,
		},
	}}
}

func newRig(t *testing.T, o rigOpts) *rig {
	t.Helper()
	reg, loadErrs, err := template.LoadDir(filepath.Join("..", "..", "examples", "templates"))
	if err != nil || len(loadErrs) != 0 {
		t.Fatalf("loading the starter templates: %v %v", err, loadErrs)
	}
	journalPath := filepath.Join(t.TempDir(), "events.ndjson")
	j, err := record.Open(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = j.Close() })

	svc := service.New()
	svc.Templates = reg
	if o.back != nil {
		svc.Backend = o.back
	} else {
		svc.Backend = backend.Stub{}
	}
	calls := o.maxCalls
	if calls == 0 {
		calls = 1000
	}
	svc.Cap = service.NewCap(calls)
	svc.Journal = j
	svc.Timeout = 2 * time.Second

	up := newFakeWardryx(t)
	u, _ := url.Parse(up.srv.URL)
	logs := &bytes.Buffer{}
	timeout := o.askTimeout
	if timeout == 0 {
		timeout = time.Second
	}
	var now func() time.Time
	if o.clock != nil {
		now = o.clock.Now
	}
	var logger *slog.Logger
	if !o.noLog {
		logger = slog.New(slog.NewJSONHandler(logs, nil))
	}
	p := wardryxproxy.New(wardryxproxy.Config{
		Upstream:   u,
		Service:    svc,
		Template:   o.template,
		AskTimeout: timeout,
		Keys:       door.ParseKeys(o.keys),
		Log:        logger,
		Transport:  o.transport,
		Now:        now,
	})
	ps := httptest.NewServer(p)
	t.Cleanup(ps.Close)
	return &rig{up: up, proxy: ps, p: p, back: o.back, journal: journalPath, logs: logs}
}

func (r *rig) do(t *testing.T, method, path string, hdr map[string]string, body []byte) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, r.proxy.URL+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	c := &http.Client{Transport: &http.Transport{DisableCompression: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, b
}

// untouchedResponse reports whether resp is exactly what the fake wardryx sent:
// its status, its body, and no header it did not send (Date and the framing
// headers are the HTTP server's own).
func untouchedResponse(resp *http.Response, got []byte) string {
	if resp.StatusCode != http.StatusForbidden || string(got) != upstreamBody {
		return fmt.Sprintf("status %d body %q", resp.StatusCode, got)
	}
	allowed := map[string]bool{"Content-Type": true, "X-Wardryx-Odd": true, "Set-Cookie": true, "Date": true, "Content-Length": true}
	for k := range resp.Header {
		if !allowed[k] {
			return "an extra response header: " + k
		}
	}
	if resp.Header.Get("X-Wardryx-Odd") != "kept-as-is" || len(resp.Header.Values("Set-Cookie")) != 2 {
		return fmt.Sprintf("headers changed: %v", resp.Header)
	}
	return ""
}

func decideBody(extra string) []byte {
	return []byte(`{"agent_id":"agent://acme.example/support/bot1","run_id":"run-1","tool_names":["s3.delete_object"]` + extra + `}`)
}

func toolCall(args string) string {
	return `,"tool_call":{"name":"s3.delete_object","arguments":` + args + `,"target":"s3://prod-backups"}`
}

var decideHdr = map[string]string{"Authorization": bearerMarker, "Content-Type": "application/json"}

// --- pass-through ---

func TestEveryOtherRouteIsForwardedByteForByte(t *testing.T) {
	r := newRig(t, rigOpts{})
	binary := []byte("\x00\x01\xff binary \r\n body \xc3\x28")
	cases := []struct{ method, path string }{
		{"GET", "/healthz"}, {"GET", "/readyz"}, {"GET", "/v1/status?verbose=1&x=%2F"},
		{"POST", "/v1/filter-tools"}, {"POST", "/v1/approvals/ap_1/decide"},
		{"PUT", "/v1/policies/p1"}, {"DELETE", "/v1/policies/p1"}, {"GET", "/v1/policies"},
		{"POST", "/v1/decide/"}, {"GET", "/v1/decide"}, {"POST", "/v1/decide?x=1"},
	}
	hdr := map[string]string{"Authorization": bearerMarker, "X-Fuse-Custom": "kept", "Content-Type": "application/octet-stream", "Accept": "*/*"}
	for _, c := range cases {
		var body []byte
		if c.method != "GET" && c.method != "DELETE" {
			body = binary
		}
		resp, got := r.do(t, c.method, c.path, hdr, body)
		seen := r.up.last(t)
		if seen.Method != c.method || seen.URI != c.path {
			t.Errorf("%s %s reached wardryx as %s %s", c.method, c.path, seen.Method, seen.URI)
		}
		if !bytes.Equal(seen.Body, body) {
			t.Errorf("%s %s: body changed: %q", c.method, c.path, seen.Body)
		}
		for k, v := range hdr {
			if seen.Header.Get(k) != v {
				t.Errorf("%s %s: header %s = %q, want %q", c.method, c.path, k, seen.Header.Get(k), v)
			}
		}
		if seen.Header.Get("X-Forwarded-For") != "" {
			t.Errorf("%s %s: the proxy invented an X-Forwarded-For", c.method, c.path)
		}
		// And the response is wardryx's, untouched.
		if why := untouchedResponse(resp, got); why != "" {
			t.Errorf("%s %s: the response was altered: %s", c.method, c.path, why)
		}
	}
	if n := len(r.up.all()); n != len(cases) {
		t.Errorf("wardryx received %d requests, want %d", n, len(cases))
	}
}

func TestADecideWithoutAToolCallIsForwardedUntouched(t *testing.T) {
	b := destructive()
	r := newRig(t, rigOpts{back: b})
	// Odd spacing and key order on purpose: nothing is re-encoded.
	body := []byte("{ \"run_id\" : \"r\",\n  \"agent_id\":\"agent://x/y\", \"tool_names\": [\"a\"] }")
	resp, got := r.do(t, "POST", "/v1/decide", decideHdr, body)
	if !bytes.Equal(r.up.last(t).Body, body) {
		t.Fatalf("a decide with no tool call was changed: %q", r.up.last(t).Body)
	}
	if string(got) != upstreamBody || resp.StatusCode != 403 {
		t.Fatalf("the response was altered: %d %q", resp.StatusCode, got)
	}
	if len(b.Asked) != 0 {
		t.Fatalf("typryx was asked %d time(s) with no tool call to ask about", len(b.Asked))
	}
}

// --- the one thing it changes ---

func TestADecideWithAToolCallGetsTheSignalAppended(t *testing.T) {
	b := destructive()
	r := newRig(t, rigOpts{back: b})
	body := decideBody(toolCall(`{"bucket":"prod-backups","key":"` + argMarker + `"}`))
	resp, got := r.do(t, "POST", "/v1/decide", decideHdr, body)

	seen := r.up.last(t)
	var out map[string]json.RawMessage
	if err := json.Unmarshal(seen.Body, &out); err != nil {
		t.Fatalf("wardryx was sent something that is not JSON: %v\n%s", err, seen.Body)
	}
	var sigs []map[string]any
	if err := json.Unmarshal(out["signals"], &sigs); err != nil || len(sigs) != 1 {
		t.Fatalf("signals = %s, want exactly one added", out["signals"])
	}
	s := sigs[0]
	if s["name"] != "action.risk_class" || s["value"] != "destructive" || s["probability"] != 0.94 || s["source"] != "typryx" {
		t.Fatalf("the signal is %#v", s)
	}
	if id, _ := s["answer_id"].(string); len(id) < 8 {
		t.Fatalf("no answer id on the signal: %#v", s)
	}
	if len(s) != 5 {
		t.Errorf("the signal has %d keys, want name, value, probability, source, answer_id: %#v", len(s), s)
	}
	// Every other field is exactly what the caller sent.
	var orig map[string]json.RawMessage
	_ = json.Unmarshal(body, &orig)
	for k, v := range orig {
		if string(out[k]) != string(v) {
			t.Errorf("field %q changed: %s -> %s", k, v, out[k])
		}
	}
	if len(out) != len(orig)+1 {
		t.Errorf("wardryx got %d fields, want %d (the caller's plus signals)", len(out), len(orig)+1)
	}
	if seen.Header.Get("Authorization") != bearerMarker {
		t.Errorf("Authorization was not forwarded: %q", seen.Header.Get("Authorization"))
	}
	if seen.Header.Get("Content-Length") != fmt.Sprint(len(seen.Body)) {
		t.Errorf("Content-Length %q does not match the body sent (%d)", seen.Header.Get("Content-Length"), len(seen.Body))
	}
	// The response is wardryx's, untouched.
	if why := untouchedResponse(resp, got); why != "" {
		t.Fatalf("the response was altered: %s", why)
	}
	// Typryx was asked once, with the tool, the arguments and the target.
	if len(b.Asked) != 1 {
		t.Fatalf("typryx asked %d times", len(b.Asked))
	}
	var egress map[string]json.RawMessage
	_ = json.Unmarshal(b.Asked[0].Egress.Canonical(), &egress)
	if len(egress) != 3 || string(egress["tool"]) != `"s3.delete_object"` || string(egress["target"]) != `"s3://prod-backups"` || !bytes.Contains(egress["arguments"], []byte(argMarker)) {
		t.Fatalf("what typryx's backend received: %s", b.Asked[0].Egress.Canonical())
	}
	if st := r.p.Stats(); st.Asked != 1 || st.Signalled != 1 {
		t.Errorf("stats = %+v", st)
	}
}

func TestTheSignalIsAppendedAfterTheCallersOwn(t *testing.T) {
	r := newRig(t, rigOpts{back: destructive()})
	own := `{"name":"mine","value":"v","probability":0.5,"source":"caller"}`
	r.do(t, "POST", "/v1/decide", decideHdr, decideBody(toolCall(`{}`)+`,"signals":[`+own+`]`))
	var out struct{ Signals []map[string]any }
	_ = json.Unmarshal(r.up.last(t).Body, &out)
	if len(out.Signals) != 2 || out.Signals[0]["source"] != "caller" || out.Signals[1]["source"] != "typryx" {
		t.Fatalf("signals = %#v, want the caller's, then typryx's", out.Signals)
	}
	// An explicit null counts as none.
	r.do(t, "POST", "/v1/decide", decideHdr, decideBody(toolCall(`{}`)+`,"signals":null`))
	_ = json.Unmarshal(r.up.last(t).Body, &out)
	if len(out.Signals) != 1 || out.Signals[0]["source"] != "typryx" {
		t.Fatalf("signals after null = %#v", out.Signals)
	}
}

func TestACallWithNoArgumentsIsAskedWithAnEmptyObject(t *testing.T) {
	b := destructive()
	r := newRig(t, rigOpts{back: b})
	r.do(t, "POST", "/v1/decide", decideHdr, decideBody(`,"tool_call":{"name":"list_files"}`))
	if len(b.Asked) != 1 || !strings.Contains(string(b.Asked[0].Egress.Canonical()), `"arguments":{}`) {
		t.Fatalf("asked %d, egress %v", len(b.Asked), b.Asked)
	}
}

// Anything that stops the ask from giving a clean answer in time leaves the
// body byte for byte what the caller sent, and the call goes on.
func TestAnythingButACleanAnswerLeavesTheBodyUntouched(t *testing.T) {
	// Arguments within wardryx's 12 KiB cap and a long target, so the state is
	// over the template's 16 KiB bound while the call itself is not cut off.
	huge := `{"x":"` + strings.Repeat("a", 11000) + `"},"target":"` + strings.Repeat("t", 6000) + `"`
	cases := []struct {
		name string
		opts func() rigOpts
		body []byte
	}{
		{"the backend fails", func() rigOpts { return rigOpts{back: &backendtest.Backend{Mode: backendtest.ModeFail}} }, decideBody(toolCall(`{}`))},
		{"the backend returns nothing", func() rigOpts { return rigOpts{back: &backendtest.Backend{Mode: backendtest.ModeEmpty}} }, decideBody(toolCall(`{}`))},
		{"the backend outlasts the ask timeout", func() rigOpts {
			return rigOpts{back: &backendtest.Backend{Mode: backendtest.ModeHang}, askTimeout: 50 * time.Millisecond}
		}, decideBody(toolCall(`{}`))},
		{"the hourly cap is spent", func() rigOpts { return rigOpts{back: destructive(), maxCalls: 1} }, decideBody(toolCall(`{}`))},
		{"the state is over the template's bound", func() rigOpts { return rigOpts{back: destructive()} },
			decideBody(`,"tool_call":{"name":"s3.delete_object","arguments":` + huge + `}`)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t, c.opts())
			if c.name == "the hourly cap is spent" {
				r.do(t, "POST", "/v1/decide", decideHdr, c.body) // takes the one call
			}
			start := time.Now()
			resp, got := r.do(t, "POST", "/v1/decide", decideHdr, c.body)
			if time.Since(start) > 2*time.Second {
				t.Fatalf("the call took %s", time.Since(start))
			}
			if !bytes.Equal(r.up.last(t).Body, c.body) {
				t.Fatalf("the body was changed:\n got %s\nwant %s", r.up.last(t).Body, c.body)
			}
			if resp.StatusCode != 403 || string(got) != upstreamBody {
				t.Fatalf("the response was altered: %d %q", resp.StatusCode, got)
			}
		})
	}
}

func TestTruncatedArgumentsAreNeverAskedAbout(t *testing.T) {
	b := destructive()
	r := newRig(t, rigOpts{back: b})
	for _, tc := range []string{
		`,"tool_call":{"name":"t","arguments_truncated":true}`,
		`,"tool_call":{"name":"t","arguments":null,"arguments_truncated":true,"target":"x"}`,
		`,"tool_call":{"name":"t","arguments_truncated":"true"}`,
		`,"tool_call":{"name":"t","arguments_truncated":1}`,
	} {
		body := decideBody(tc)
		r.do(t, "POST", "/v1/decide", decideHdr, body)
		if !bytes.Equal(r.up.last(t).Body, body) {
			t.Errorf("a truncated call was changed: %s", r.up.last(t).Body)
		}
	}
	if len(b.Asked) != 0 {
		t.Fatalf("typryx was asked %d time(s) about calls whose arguments were never sent", len(b.Asked))
	}
	// The control: an explicit false is asked about.
	r.do(t, "POST", "/v1/decide", decideHdr, decideBody(`,"tool_call":{"name":"t","arguments":{},"arguments_truncated":false}`))
	if len(b.Asked) != 1 {
		t.Fatalf("arguments_truncated:false was asked %d times, want 1", len(b.Asked))
	}
}

// A cut-off call is counted and never asked about, and its arguments are
// written nowhere: not in the log, not in the journal, not in the stats.
func TestATruncatedCallIsCountedAsSkippedAndNeverLogsItsArguments(t *testing.T) {
	b := destructive()
	r := newRig(t, rigOpts{back: b})
	body := truncatedBody()
	for i := 0; i < 3; i++ {
		r.do(t, "POST", "/v1/decide", decideHdr, body)
	}
	st := r.p.Stats()
	if got := st.NoSignal["skipped:arguments_truncated"]; got != 3 {
		t.Errorf("skipped:arguments_truncated = %d, want 3, one per truncated call; stats %+v", got, st)
	}
	if st.Asked != 0 || st.Signalled != 0 || len(b.Asked) != 0 {
		t.Errorf("a truncated call was asked: stats %+v, backend asked %d time(s)", st, len(b.Asked))
	}
	if strings.Contains(r.logs.String(), argMarker) {
		t.Errorf("an argument reached the log:\n%s", r.logs.String())
	}
	for i, s := range r.up.all() {
		if strings.Contains(string(s.Body), argMarker) {
			t.Errorf("request %d: the arguments of a call marked truncated reached wardryx: %s", i, s.Body)
		}
	}
}

// A call marked truncated that still carries its arguments is one wardryx
// refuses (one of the two must be false). It goes on as the broker sends a
// cut-off call, without the arguments, so wardryx decides it rather than
// refusing it, and typryx is not asked.
func TestATruncatedCallThatStillCarriesArgumentsGoesOnWithoutThem(t *testing.T) {
	b := destructive()
	r := newRig(t, rigOpts{back: b})
	r.do(t, "POST", "/v1/decide", decideHdr, truncatedBody())
	want := decideBody(`,"tool_call":{"name":"s3.delete_object","arguments_truncated":true,"target":"s3://prod-backups"}`)
	if got := r.up.last(t).Body; !jsonEqual(t, got, want) {
		t.Fatalf("got %s\nwant %s", got, want)
	}
	if len(b.Asked) != 0 {
		t.Fatal("typryx was asked")
	}
	if st := r.p.Stats(); st.NoSignal[wardryxproxy.ReasonArgumentsTruncated] != 1 || st.Decisions != 1 {
		t.Fatalf("stats %+v", st)
	}
}

// truncatedBody is a decide request whose tool call lost its arguments on the
// way to the proxy, with an argument marker a log must never show.
func truncatedBody() []byte {
	return decideBody(`,"tool_call":{"name":"s3.delete_object","arguments":{"key":"` + argMarker + `"},"arguments_truncated":true,"target":"s3://prod-backups"}`)
}

// skipLines returns the log lines that name a skipped truncated call.
func skipLines(logs string) []string {
	var out []string
	for _, l := range strings.Split(logs, "\n") {
		if strings.Contains(l, `"reason":"skipped:arguments_truncated"`) {
			out = append(out, l)
		}
	}
	return out
}

// fakeClock is a clock a test moves by hand.
type fakeClock struct{ ns atomic.Int64 }

func newFakeClock() *fakeClock {
	c := &fakeClock{}
	c.ns.Store(time.Date(2026, time.October, 14, 12, 0, 0, 0, time.UTC).UnixNano())
	return c
}

func (c *fakeClock) Now() time.Time          { return time.Unix(0, c.ns.Load()) }
func (c *fakeClock) Advance(d time.Duration) { c.ns.Add(int64(d)) }

// A burst of cut-off calls inside one interval writes one log line, and every
// call in the burst is still counted.
func TestRapidTruncatedSkipsLogOneLineWithTheCountSuppressed(t *testing.T) {
	clock := newFakeClock()
	r := newRig(t, rigOpts{back: destructive(), clock: clock})
	for i := 0; i < 5; i++ {
		r.do(t, "POST", "/v1/decide", decideHdr, truncatedBody())
	}
	if got := r.p.Stats().NoSignal["skipped:arguments_truncated"]; got != 5 {
		t.Fatalf("skipped:arguments_truncated = %d, want 5: the rate limit must not change the count", got)
	}
	lines := skipLines(r.logs.String())
	if len(lines) != 1 {
		t.Fatalf("5 rapid skips wrote %d log line(s), want 1:\n%s", len(lines), r.logs.String())
	}
	if !strings.Contains(lines[0], `"suppressed":0`) {
		t.Errorf("the first line must report nothing held back: %s", lines[0])
	}
	if strings.Contains(r.logs.String(), argMarker) {
		t.Errorf("an argument reached the log:\n%s", r.logs.String())
	}
}

// The first skip after the interval logs again and reports how many skips were
// held back since the previous line. A skip just inside the interval is held
// back; one exactly at the interval is logged.
func TestASkipAfterTheIntervalLogsAgainWithTheSuppressedCount(t *testing.T) {
	clock := newFakeClock()
	r := newRig(t, rigOpts{back: destructive(), clock: clock})
	skip := func(n int) {
		for i := 0; i < n; i++ {
			r.do(t, "POST", "/v1/decide", decideHdr, truncatedBody())
		}
	}
	lines := func() []string { return skipLines(r.logs.String()) }

	skip(4) // one line at once, three held back
	if n := len(lines()); n != 1 {
		t.Fatalf("four rapid skips wrote %d line(s), want 1", n)
	}
	clock.Advance(wardryxproxy.SkipLogInterval - time.Second)
	skip(1) // nine seconds after the line: held back
	if n := len(lines()); n != 1 {
		t.Fatalf("a skip inside the interval wrote a line (%d in all), want none", n)
	}
	clock.Advance(time.Second)
	skip(1) // exactly the interval after the line: logged, with four held back
	if n := len(lines()); n != 2 {
		t.Fatalf("a skip at the interval wrote %d line(s) in all, want 2:\n%s", n, r.logs.String())
	}
	if !strings.Contains(lines()[1], `"suppressed":4`) {
		t.Errorf("the second line must report the four held back: %s", lines()[1])
	}
	skip(1) // held back again
	clock.Advance(wardryxproxy.SkipLogInterval)
	skip(1) // logged, with the one held back
	if n := len(lines()); n != 3 || !strings.Contains(lines()[2], `"suppressed":1`) {
		t.Fatalf("the third line: %d line(s) in all, want 3 with one held back:\n%s", n, r.logs.String())
	}
	clock.Advance(-time.Minute) // the clock stepped back: that must not silence the log
	skip(1)
	if n := len(lines()); n != 4 {
		t.Fatalf("a clock that stepped back silenced the log: %d line(s) in all, want 4", n)
	}
	if got := r.p.Stats().NoSignal["skipped:arguments_truncated"]; got != 9 {
		t.Errorf("skipped:arguments_truncated = %d, want 9: every skip counted, logged or not", got)
	}
}

func TestShapesThatAreNotATypicalToolCallAreForwardedUntouched(t *testing.T) {
	b := destructive()
	r := newRig(t, rigOpts{back: b})
	full := make([]string, 0, wardryxproxy.MaxSignals)
	for i := 0; i < wardryxproxy.MaxSignals; i++ {
		full = append(full, `{"name":"n","value":"v","probability":0.1,"source":"s"}`)
	}
	for name, extra := range map[string]string{
		"a tool call that is a string": `,"tool_call":"s3.delete_object"`,
		"a tool call that is a list":   `,"tool_call":[]`,
		"a tool call that is null":     `,"tool_call":null`,
		"no name":                      `,"tool_call":{"arguments":{}}`,
		"a blank name":                 `,"tool_call":{"name":"  "}`,
		"a numeric name":               `,"tool_call":{"name":7}`,
		"a target that is a number":    `,"tool_call":{"name":"t","target":7}`,
		"signals that are an object":   toolCall(`{}`) + `,"signals":{"a":1}`,
		"signals that are a string":    toolCall(`{}`) + `,"signals":"x"`,
		"sixteen signals already":      toolCall(`{}`) + `,"signals":[` + strings.Join(full, ",") + `]`,
	} {
		body := decideBody(extra)
		r.do(t, "POST", "/v1/decide", decideHdr, body)
		if !bytes.Equal(r.up.last(t).Body, body) {
			t.Errorf("%s: the body was changed: %s", name, r.up.last(t).Body)
		}
	}
	if len(b.Asked) != 0 {
		t.Fatalf("typryx was asked %d time(s) about a shape it should not have asked about", len(b.Asked))
	}
}

// --- hostile bodies ---

func TestHostileBodiesAreForwardedNotCrashedOn(t *testing.T) {
	r := newRig(t, rigOpts{back: destructive()})
	bodies := [][]byte{
		nil, []byte(""), []byte("null"), []byte("[]"), []byte(`"x"`), []byte("{"), []byte(`{"tool_call":`),
		[]byte("\xff\xfe\x00"), []byte(strings.Repeat("[", 5000)), []byte(strings.Repeat(`{"a":`, 3000)),
		[]byte(`{"tool_call":{"name":"t"},"tool_call":{"name":"u"}}`),
	}
	for i, b := range bodies {
		resp, got := r.do(t, "POST", "/v1/decide", decideHdr, b)
		if resp.StatusCode != 403 || string(got) != upstreamBody {
			t.Errorf("body %d: the response was %d %q", i, resp.StatusCode, got)
		}
	}
	for i, b := range bodies[:10] {
		if !bytes.Equal(r.up.all()[i].Body, b) {
			t.Errorf("body %d was changed on the way: %q", i, r.up.all()[i].Body)
		}
	}
}

// A body over MaxBodyBytes is never read whole and never forwarded: wardryx
// refuses anything over its own 1 MiB, so the proxy answers the 413 itself, as
// soon as the body passes the bound.
func TestABodyOverTheBoundIsRefusedEarlyAndNeverForwarded(t *testing.T) {
	b := destructive()
	r := newRig(t, rigOpts{back: b})
	body := decideBody(toolCall(`{"x":"` + strings.Repeat("a", wardryxproxy.MaxBodyBytes+100) + `"}`))
	resp, got := r.do(t, "POST", "/v1/decide", decideHdr, body)
	if resp.StatusCode != http.StatusRequestEntityTooLarge || string(got) != `{"error":"request body too large"}`+"\n" {
		t.Fatalf("status %d body %q", resp.StatusCode, got)
	}
	if n := len(r.up.all()); n != 0 {
		t.Fatalf("wardryx received %d request(s)", n)
	}
	if len(b.Asked) != 0 {
		t.Fatal("an oversize body was asked about")
	}
}

// A body too large for wardryx that is not a tool call the oversize rule
// shortens (no tool call, or a large field other than the arguments) is
// refused with the 413 wardryx would answer, and never forwarded.
func TestALargeBodyTheRuleDoesNotShortenIsRefusedAsWardryxWould(t *testing.T) {
	big := strings.Repeat("a", wardryxproxy.MaxBufferedBodyBytes)
	for name, body := range map[string][]byte{
		"no tool call":             decideBody(`,"note":"` + big + `"`),
		"a large field beside it":  decideBody(toolCall(`{}`) + `,"note":"` + big + `"`),
		"not JSON":                 []byte("{" + big),
		"a tool call with no args": decideBody(`,"tool_call":{"name":"t","target":"` + big + `"}`),
		"a tool call with no name": decideBody(`,"tool_call":{"arguments":{"x":"` + big + `"}}`),
		// Small once its whitespace is gone, but with no arguments the rule has
		// nothing to apply to, so the proxy does not repair a body wardryx would
		// refuse.
		"padding and no args": decideBody(`,"tool_call":{"name":"t"}` + strings.Repeat(" ", wardryxproxy.MaxBufferedBodyBytes)),
		"padding and no name": decideBody(`,"tool_call":{"arguments":{"a":1}}` + strings.Repeat(" ", wardryxproxy.MaxBufferedBodyBytes)),
		// A marker that is not true, on arguments over the cap: no rule shortens
		// it, and wardryx refuses arguments that large.
		"an odd marker on arguments over the cap": decideBody(`,"tool_call":{"name":"t","arguments_truncated":"yes","arguments":{"x":"` + big + `"}}`),
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, rigOpts{back: destructive()})
			resp, _ := r.do(t, "POST", "/v1/decide", decideHdr, body)
			if resp.StatusCode != http.StatusRequestEntityTooLarge || len(r.up.all()) != 0 {
				t.Fatalf("status %d, wardryx received %d request(s)", resp.StatusCode, len(r.up.all()))
			}
		})
	}
}

// failingBody gives what its reader holds and then fails, as a caller that
// goes away mid-request.
type failingBody struct {
	r io.Reader
}

func (f *failingBody) Read(p []byte) (int, error) {
	n, err := f.r.Read(p)
	if err == io.EOF {
		return n, errors.New("connection reset")
	}
	return n, err
}

// A large body whose read fails part way is a 400, never forwarded.
func TestALargeBodyThatCannotBeReadIsA400(t *testing.T) {
	r := newRig(t, rigOpts{back: destructive()})
	head := decideBody(toolCall(argsOfSize(2 << 20)))
	// Past the part read whole, so the failure lands in the scan.
	req := httptest.NewRequest("POST", "/v1/decide", &failingBody{bytes.NewReader(head[:wardryxproxy.MaxBufferedBodyBytes+256<<10])})
	req.Header.Set("Authorization", bearerMarker)
	rec := httptest.NewRecorder()
	r.p.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || len(r.up.all()) != 0 {
		t.Fatalf("status %d, wardryx received %d request(s)", rec.Code, len(r.up.all()))
	}
}

// Arguments far larger than wardryx's whole body cap cost the proxy a bounded
// amount of memory: it keeps the rest of the body and the arguments only up to
// the cap, not the body.
func TestAHugeArgumentObjectIsHandledInBoundedMemory(t *testing.T) {
	b := destructive()
	r := newRig(t, rigOpts{back: b})
	body := decideBody(toolCall(argsOfSize(12 << 20)))
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	req := httptest.NewRequest("POST", "/v1/decide", bytes.NewReader(body))
	req.Header.Set("Authorization", bearerMarker)
	rec := httptest.NewRecorder()
	r.p.ServeHTTP(rec, req)
	runtime.ReadMemStats(&after)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status %d", rec.Code)
	}
	if alloc := after.TotalAlloc - before.TotalAlloc; alloc > 8<<20 {
		t.Fatalf("a 12 MiB body cost %d MiB of allocations; the bound is about the 1 MiB kept", alloc>>20)
	}
	want := decideBody(`,"tool_call":{"name":"s3.delete_object","arguments_truncated":true,"target":"s3://prod-backups"}`)
	if got := r.up.last(t).Body; !jsonEqual(t, got, want) {
		t.Fatalf("got %.300s", got)
	}
	if st := r.p.Stats(); st.NoSignal[wardryxproxy.ReasonArgumentsOverCap] != 1 || len(b.Asked) != 0 {
		t.Fatalf("stats %+v", st)
	}
}

// A large body whose arguments are large only by their whitespace, or whose
// arguments key is escaped, follows the same rule as a small one.
func TestALargeBodyFollowsTheSameRuleAsASmallOne(t *testing.T) {
	pad := strings.Repeat(" ", wardryxproxy.MaxBufferedBodyBytes)
	t.Run("whitespace only", func(t *testing.T) {
		b := destructive()
		r := newRig(t, rigOpts{back: b})
		r.do(t, "POST", "/v1/decide", decideHdr, decideBody(toolCall(`{"k":`+pad+`"v"}`)))
		var out struct {
			ToolCall map[string]json.RawMessage `json:"tool_call"`
			Signals  []json.RawMessage          `json:"signals"`
		}
		if err := json.Unmarshal(r.up.last(t).Body, &out); err != nil {
			t.Fatal(err)
		}
		if string(out.ToolCall["arguments"]) != `{"k":"v"}` || len(out.Signals) != 1 || len(b.Asked) != 1 {
			t.Fatalf("arguments %s, signals %d, asked %d", out.ToolCall["arguments"], len(out.Signals), len(b.Asked))
		}
	})
	t.Run("escaped key", func(t *testing.T) {
		b := destructive()
		r := newRig(t, rigOpts{back: b})
		r.do(t, "POST", "/v1/decide", decideHdr,
			decideBody(`,"tool_call":{"name":"s3.delete_object","\u0061rguments":`+argsOfSize(2<<20)+`,"target":"s3://prod-backups"}`))
		want := decideBody(`,"tool_call":{"name":"s3.delete_object","arguments_truncated":true,"target":"s3://prod-backups"}`)
		if got := r.up.last(t).Body; !jsonEqual(t, got, want) || len(b.Asked) != 0 {
			t.Fatalf("got %.300s, asked %d", got, len(b.Asked))
		}
	})
	t.Run("marked truncated", func(t *testing.T) {
		b := destructive()
		r := newRig(t, rigOpts{back: b})
		r.do(t, "POST", "/v1/decide", decideHdr,
			decideBody(`,"tool_call":{"name":"s3.delete_object","arguments":`+argsOfSize(2<<20)+`,"arguments_truncated":true}`))
		want := decideBody(`,"tool_call":{"name":"s3.delete_object","arguments_truncated":true}`)
		if got := r.up.last(t).Body; !jsonEqual(t, got, want) || r.p.Stats().NoSignal[wardryxproxy.ReasonArgumentsTruncated] != 1 {
			t.Fatalf("got %.300s, stats %+v", got, r.p.Stats())
		}
	})
}

// 200 seeded mutations of a valid body: whatever reaches wardryx is the
// original bytes, or the original object plus exactly one more signal.
func TestMutatedBodiesNeverComeOutAsAnythingButTheOriginalOrOneMoreSignal(t *testing.T) {
	r := newRig(t, rigOpts{back: destructive()})
	seedBody := decideBody(toolCall(`{"a":[1,2,{"b":null}]}`) + `,"signals":[{"name":"n","value":"v","probability":0.2,"source":"s"}]`)
	for seed := int64(1); seed <= 200; seed++ {
		rng := rand.New(rand.NewSource(seed))
		b := append([]byte(nil), seedBody...)
		for n := 1 + rng.Intn(4); n > 0 && len(b) > 0; n-- {
			switch rng.Intn(3) {
			case 0:
				b[rng.Intn(len(b))] = byte(rng.Intn(256))
			case 1:
				i := rng.Intn(len(b))
				b = append(b[:i], b[i+1:]...)
			default:
				i := rng.Intn(len(b))
				b = append(b[:i], append([]byte{byte(rng.Intn(256))}, b[i:]...)...)
			}
		}
		before := len(r.up.all())
		resp, _ := r.do(t, "POST", "/v1/decide", decideHdr, b)
		if resp.StatusCode != 403 {
			t.Fatalf("seed %d: status %d", seed, resp.StatusCode)
		}
		reqs := r.up.all()
		if len(reqs) != before+1 {
			t.Fatalf("seed %d: wardryx saw %d new requests", seed, len(reqs)-before)
		}
		got := reqs[len(reqs)-1].Body
		if bytes.Equal(got, b) {
			continue
		}
		var orig, out map[string]json.RawMessage
		if json.Unmarshal(b, &orig) != nil || json.Unmarshal(got, &out) != nil || orig == nil {
			t.Fatalf("seed %d: the body changed but the original was not an object we could extend:\n%q\n%q", seed, b, got)
		}
		// Compared the way wardryx reads a body: member names in any letter
		// case, so a member the proxy renamed to its canonical spelling is the
		// same member.
		var os0, os1 []json.RawMessage
		_ = json.Unmarshal(foldedMember(orig, "signals"), &os0)
		if err := json.Unmarshal(foldedMember(out, "signals"), &os1); err != nil || len(os1) != len(os0)+1 {
			t.Fatalf("seed %d: signals went from %d to %d entries", seed, len(os0), len(os1))
		}
		for k, v := range orig {
			if !strings.EqualFold(k, "signals") && string(foldedMember(out, k)) != string(v) {
				t.Fatalf("seed %d: field %q changed", seed, k)
			}
		}
	}
}

// foldedMember is the member of obj whose name is key in any letter case.
func foldedMember(obj map[string]json.RawMessage, key string) json.RawMessage {
	for k, v := range obj {
		if strings.EqualFold(k, key) {
			return v
		}
	}
	return nil
}

// --- credentials and the record ---

func TestAuthorizationIsForwardedAndNeverLoggedOrRecorded(t *testing.T) {
	r := newRig(t, rigOpts{back: destructive(), keys: "k-proxy=" + agentID})
	hdr := map[string]string{"Authorization": bearerMarker, "X-Typryx-Key": "k-proxy"}
	r.do(t, "POST", "/v1/decide", hdr, decideBody(toolCall(`{"key":"`+argMarker+`"}`)))
	r.do(t, "GET", "/v1/status", hdr, nil)

	for _, s := range r.up.all() {
		if s.Header.Get("Authorization") != bearerMarker {
			t.Errorf("Authorization not forwarded on %s: %q", s.URI, s.Header.Get("Authorization"))
		}
		if s.Header.Get("X-Typryx-Key") != "" {
			t.Errorf("the typryx credential was forwarded to wardryx on %s", s.URI)
		}
	}
	journal, _ := os.ReadFile(r.journal)
	for name, text := range map[string]string{"log": r.logs.String(), "journal": string(journal)} {
		if strings.Contains(text, "SEKRET-BEARER-MARKER-77") || strings.Contains(text, "k-proxy") {
			t.Errorf("a credential reached the %s:\n%s", name, text)
		}
		if strings.Contains(text, argMarker) {
			t.Errorf("the tool arguments reached the %s", name)
		}
	}
}

func TestTheAskIsOnTheRecordUnderTheCredentialsAgentWithoutTheArguments(t *testing.T) {
	r := newRig(t, rigOpts{back: destructive(), keys: "k-proxy=" + agentID})
	r.do(t, "POST", "/v1/decide", map[string]string{"X-Typryx-Key": "k-proxy"}, decideBody(toolCall(`{"key":"`+argMarker+`"}`)))
	events, err := event.ReadFile(r.journal)
	if err != nil || len(events) != 1 {
		t.Fatalf("journal: %v, %d events", err, len(events))
	}
	ev := events[0]
	if ev.Type != record.TypeAnswer || ev.AgentID != agentID {
		t.Fatalf("event = %s for %s", ev.Type, ev.AgentID)
	}
	raw, _ := json.Marshal(ev.Data)
	if bytes.Contains(raw, []byte(argMarker)) || !bytes.Contains(raw, []byte("sha384")) && !bytes.Contains(raw, []byte("egress")) {
		t.Fatalf("record data = %s: want a hash of what was sent and never the arguments", raw)
	}
}

func TestACallerWithoutTheTyprxCredentialIsRefusedWhenKeysAreConfigured(t *testing.T) {
	b := destructive()
	r := newRig(t, rigOpts{back: b, keys: "k-proxy=" + agentID})
	for _, hdr := range []map[string]string{nil, {"X-Typryx-Key": "wrong"}} {
		resp, _ := r.do(t, "POST", "/v1/decide", hdr, decideBody(toolCall(`{}`)))
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("status %d, want 401", resp.StatusCode)
		}
	}
	if len(r.up.all()) != 0 || len(b.Asked) != 0 {
		t.Fatalf("a refused caller reached wardryx (%d) or the backend (%d)", len(r.up.all()), len(b.Asked))
	}
}

// --- the upstream ---

func TestWardryxBeingDownIsA502NotAnAnswer(t *testing.T) {
	r := newRig(t, rigOpts{back: destructive()})
	r.up.srv.Close()
	for _, c := range []struct{ method, path string }{{"POST", "/v1/decide"}, {"GET", "/healthz"}} {
		resp, got := r.do(t, c.method, c.path, decideHdr, decideBody(toolCall(`{}`)))
		if resp.StatusCode != http.StatusBadGateway {
			t.Errorf("%s %s: status %d, want 502", c.method, c.path, resp.StatusCode)
		}
		if strings.Contains(string(got), "127.0.0.1") || strings.Contains(string(got), "refused") {
			t.Errorf("the 502 body leaks the upstream's address or the dial error: %s", got)
		}
	}
	if strings.Contains(r.logs.String(), "SEKRET-BEARER-MARKER-77") {
		t.Error("the bearer reached the log on the failure path")
	}
}

// A redirect is wardryx's answer, passed on: the proxy dials the one upstream
// it was told and nothing else.
func TestARedirectIsPassedOnAndNothingElseIsDialled(t *testing.T) {
	var hits int
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++ }))
	defer other.Close()
	r := newRig(t, rigOpts{})
	r.up.mu.Lock()
	r.up.override = func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, other.URL, http.StatusTemporaryRedirect)
	}
	r.up.mu.Unlock()
	resp, _ := r.do(t, "GET", "/v1/status", decideHdr, nil)
	if resp.StatusCode != http.StatusTemporaryRedirect || resp.Header.Get("Location") != other.URL {
		t.Fatalf("the redirect was not passed on: %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	if hits != 0 {
		t.Fatalf("the redirect target was dialled %d time(s)", hits)
	}
}

// The default transport connects to the configured upstream and to nothing else.
// A caller's Authorization rides on every request, so an address other than
// wardryx's must be refused at the dialer, not left to the rewrite to get right.
func TestTheDefaultTransportDialsOnlyTheConfiguredUpstream(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer up.Close()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer other.Close()
	u, err := url.Parse(up.URL)
	if err != nil {
		t.Fatal(err)
	}
	p := wardryxproxy.New(wardryxproxy.Config{Upstream: u})
	tr, ok := p.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("the default transport is %T, not an *http.Transport", p.Transport)
	}
	ctx := context.Background()
	if conn, err := tr.DialContext(ctx, "tcp", strings.TrimPrefix(other.URL, "http://")); err == nil {
		_ = conn.Close()
		t.Fatal("the default transport connected to an address other than the configured upstream")
	}
	conn, err := tr.DialContext(ctx, "tcp", u.Host)
	if err != nil {
		t.Fatalf("the configured upstream was not reachable through the default transport: %v", err)
	}
	_ = conn.Close()
}

// --- the proxy's own paths ---

// A proxy built with no logger still counts, signs and forwards.
func TestAProxyWithNoLoggerStillCountsSignsAndForwards(t *testing.T) {
	r := newRig(t, rigOpts{back: destructive(), noLog: true})
	r.do(t, "POST", "/v1/decide", decideHdr, decideBody(toolCall(`{}`)))
	r.do(t, "POST", "/v1/decide", decideHdr, decideBody(`,"tool_call":{"name":"t","arguments_truncated":true}`))
	if st := r.p.Stats(); st.Signalled != 1 || st.NoSignal["skipped:arguments_truncated"] != 1 {
		t.Fatalf("stats = %+v", st)
	}
	if n := len(r.up.all()); n != 2 {
		t.Fatalf("wardryx received %d request(s), want 2", n)
	}
}

// With no template configured the proxy asks the starter template, whose
// egress is the tool, the arguments and the target and nothing else.
func TestAnUnsetTemplateAsksTheStarterTemplate(t *testing.T) {
	b := destructive()
	r := newRig(t, rigOpts{back: b})
	r.do(t, "POST", "/v1/decide", decideHdr, decideBody(toolCall(`{}`)))
	if len(b.Asked) != 1 {
		t.Fatalf("typryx was asked %d time(s), want 1", len(b.Asked))
	}
	var egress map[string]json.RawMessage
	_ = json.Unmarshal(b.Asked[0].Egress.Canonical(), &egress)
	if len(egress) != 3 || string(egress["tool"]) != `"s3.delete_object"` || string(egress["target"]) != `"s3://prod-backups"` || egress["arguments"] == nil {
		t.Fatalf("what typryx's backend received: %s", b.Asked[0].Egress.Canonical())
	}
}

// A template that is not a choice never becomes a signal: its answer is
// refused as invalid for this purpose, and the request goes on untouched.
func TestANonChoiceTemplateNeverGivesASignal(t *testing.T) {
	r := newRig(t, rigOpts{template: "eval.outcome_met"})
	body := decideBody(toolCall(`{}`))
	r.do(t, "POST", "/v1/decide", decideHdr, body)
	if !bytes.Equal(r.up.last(t).Body, body) {
		t.Fatalf("a non-choice answer was turned into a signal: %s", r.up.last(t).Body)
	}
	if st := r.p.Stats(); st.Signalled != 0 || st.NoSignal[wardryxproxy.ReasonInvalid] != 1 {
		t.Fatalf("stats = %+v", st)
	}
}

// A failed ask is logged once, and only again after typryx has answered.
func TestAFailingAskIsLoggedOnceUntilTypryxAnswersAgain(t *testing.T) {
	b := destructive()
	b.Mode = backendtest.ModeFail
	r := newRig(t, rigOpts{back: b})
	body := decideBody(toolCall(`{}`))
	logged := func() int { return strings.Count(r.logs.String(), "no risk signal added") }

	r.do(t, "POST", "/v1/decide", decideHdr, body)
	r.do(t, "POST", "/v1/decide", decideHdr, body)
	if n := logged(); n != 1 {
		t.Fatalf("two failed asks logged %d line(s), want 1", n)
	}
	b.Mode = backendtest.ModeOK
	r.do(t, "POST", "/v1/decide", decideHdr, body)
	if st := r.p.Stats(); st.Signalled != 1 {
		t.Fatalf("typryx answered but no signal was added: %+v", st)
	}
	b.Mode = backendtest.ModeFail
	r.do(t, "POST", "/v1/decide", decideHdr, body)
	if n := logged(); n != 2 {
		t.Fatalf("after an answer, a failed ask logged %d line(s) in all, want 2", n)
	}
	var failed int64
	for _, v := range r.p.Stats().NoSignal {
		failed += v
	}
	if failed != 3 {
		t.Fatalf("failed asks counted %d, want 3", failed)
	}
}

// failingTransport answers every request with err, as a dead or slow upstream
// would.
type failingTransport struct{ err error }

func (f failingTransport) RoundTrip(*http.Request) (*http.Response, error) { return nil, f.err }

// timeoutErr is a network timeout, the way a dial or a read reports one.
type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

// An upstream timeout is a 502 with the fixed body, counted as a timeout and
// never as an answer.
func TestAnUpstreamTimeoutIsA502CountedAsATimeout(t *testing.T) {
	r := newRig(t, rigOpts{transport: failingTransport{err: timeoutErr{}}})
	resp, got := r.do(t, "POST", "/v1/decide", decideHdr, decideBody(toolCall(`{}`)))
	if resp.StatusCode != http.StatusBadGateway || string(got) != `{"error":"the upstream could not be reached"}`+"\n" {
		t.Fatalf("status %d, body %q", resp.StatusCode, got)
	}
	if n := r.p.Stats().NoSignal["upstream_timeout"]; n != 1 {
		t.Fatalf("upstream_timeout counted %d, want 1", n)
	}
}

// The forwarding headers a caller sets are forwarded as sent: the proxy does
// not rewrite them.
func TestTheCallersForwardingHeadersReachWardryxAsSent(t *testing.T) {
	r := newRig(t, rigOpts{})
	hdr := map[string]string{
		"X-Forwarded-For":   "10.1.2.3",
		"X-Forwarded-Host":  "gateway.example",
		"X-Forwarded-Proto": "https",
		"Forwarded":         "for=10.1.2.3",
	}
	r.do(t, "GET", "/v1/status", hdr, nil)
	seen := r.up.last(t)
	for k, v := range hdr {
		if got := seen.Header.Get(k); got != v {
			t.Errorf("%s reached wardryx as %q, want %q", k, got, v)
		}
	}
}

// brokenBody is a request body that fails as it is read, as a dropped
// connection does.
type brokenBody struct{}

func (brokenBody) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }
func (brokenBody) Close() error             { return nil }

// A body the proxy cannot read is refused with a 400 before anything reaches
// wardryx.
func TestAnUnreadableBodyIsRefusedBeforeAnythingReachesWardryx(t *testing.T) {
	r := newRig(t, rigOpts{back: destructive()})
	req := httptest.NewRequest(http.MethodPost, "/v1/decide", brokenBody{})
	rec := httptest.NewRecorder()
	r.p.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", rec.Code)
	}
	if n := len(r.up.all()); n != 0 {
		t.Fatalf("wardryx received %d request(s) for a body the proxy could not read", n)
	}
}

// --- the share of decisions that reached wardryx with no signal ---

// Every decide request carrying a tool call is a decision the proxy could have
// signed. The summary says what share of them went on without a signal, and
// what share of those were asks that ran out of time, so an operator can see a
// timeout too tight for the backend's distance before wardryx's holds pile up.
func TestTheSummaryCountsTheShareOfDecisionsThatGotNoSignal(t *testing.T) {
	b := destructive()
	r := newRig(t, rigOpts{back: b, askTimeout: 30 * time.Millisecond})
	body := decideBody(toolCall(`{}`))
	r.do(t, "POST", "/v1/decide", decideHdr, body)
	r.do(t, "POST", "/v1/decide", decideHdr, body)
	b.Mode = backendtest.ModeHang
	r.do(t, "POST", "/v1/decide", decideHdr, body)
	b.Mode = backendtest.ModeFail
	r.do(t, "POST", "/v1/decide", decideHdr, body)
	r.do(t, "POST", "/v1/decide", decideHdr, truncatedBody())
	r.do(t, "POST", "/v1/decide", decideHdr, decideBody(`,"tool_call":{"name":"t","target":7}`)) // no signal can be added
	r.do(t, "GET", "/v1/status", decideHdr, nil)                                                 // not a decision
	r.do(t, "POST", "/v1/decide", decideHdr, decideBody(""))                                     // no tool call: not one either
	got := r.p.Stats().Summary()
	want := wardryxproxy.Summary{
		Decisions: 6, Signalled: 2, NoSignal: 4, Timeout: 1, Unanswered: 2,
		NoSignalShare: 4.0 / 6, TimeoutShare: 1.0 / 6, UnansweredShare: 2.0 / 6,
	}
	if got != want {
		t.Fatalf("summary\n got %+v\nwant %+v\nstats %+v", got, want, r.p.Stats())
	}
}

// A wardryx that cannot be reached is the caller's fail mode, not a decision
// that went without a signal: the summary leaves it out.
func TestAnUnreachableUpstreamIsNotCountedAsADecisionWithoutASignal(t *testing.T) {
	r := newRig(t, rigOpts{transport: failingTransport{err: timeoutErr{}}})
	r.do(t, "POST", "/v1/decide", decideHdr, decideBody(toolCall(`{}`)))
	got := r.p.Stats().Summary()
	if got.Decisions != 1 || got.Signalled != 1 || got.NoSignal != 0 || got.Timeout != 0 || got.NoSignalShare != 0 {
		t.Fatalf("summary %+v, stats %+v", got, r.p.Stats())
	}
}

// summaryLines returns the summary lines in a JSON log.
func summaryLines(logs string) []map[string]any {
	var out []map[string]any
	for _, l := range strings.Split(logs, "\n") {
		var m map[string]any
		if json.Unmarshal([]byte(l), &m) == nil && m["msg"] == wardryxproxy.SummaryMessage {
			out = append(out, m)
		}
	}
	return out
}

// The summary is written at most once per interval while decisions arrive, as
// a warning naming the timeout setting when an ask in that interval ran out of
// time, and once more whenever it is asked for (at shutdown).
func TestTheSummaryIsLoggedOncePerIntervalAndWarnsWhenAsksTimedOut(t *testing.T) {
	clock := newFakeClock()
	b := destructive()
	r := newRig(t, rigOpts{back: b, askTimeout: 30 * time.Millisecond, clock: clock})
	body := decideBody(toolCall(`{"key":"` + argMarker + `"}`))

	r.do(t, "POST", "/v1/decide", decideHdr, body)
	if n := len(summaryLines(r.logs.String())); n != 0 {
		t.Fatalf("a summary was written before the first interval passed (%d line(s))", n)
	}
	clock.Advance(wardryxproxy.SummaryLogInterval)
	b.Mode = backendtest.ModeHang
	r.do(t, "POST", "/v1/decide", decideHdr, body)
	lines := summaryLines(r.logs.String())
	if len(lines) != 1 {
		t.Fatalf("after one interval: %d summary line(s), want 1\n%s", len(lines), r.logs.String())
	}
	l := lines[0]
	if l["level"] != "WARN" || l["decisions"] != float64(2) || l["timeout_share"] != 0.5 || l["no_signal_share"] != 0.5 ||
		!strings.Contains(fmt.Sprint(l["hint"]), "TYPRYX_PROXY_ASK_TIMEOUT_MS") || l["ask_timeout"] != "30ms" {
		t.Fatalf("the summary line after a timeout: %v", l)
	}

	b.Mode = backendtest.ModeOK
	r.do(t, "POST", "/v1/decide", decideHdr, body)
	if n := len(summaryLines(r.logs.String())); n != 1 {
		t.Fatalf("a second line inside the interval (%d line(s))", n)
	}
	clock.Advance(wardryxproxy.SummaryLogInterval)
	r.do(t, "POST", "/v1/decide", decideHdr, body)
	lines = summaryLines(r.logs.String())
	if len(lines) != 2 || lines[1]["level"] != "INFO" || lines[1]["decisions"] != float64(4) {
		t.Fatalf("an interval with no timeout should log at INFO: %v", lines)
	}
	r.p.LogSummary()
	if n := len(summaryLines(r.logs.String())); n != 3 {
		t.Fatalf("LogSummary wrote no line (%d line(s))", n)
	}
	if strings.Contains(r.logs.String(), argMarker) {
		t.Fatalf("an argument reached the log:\n%s", r.logs.String())
	}
}

// A proxy that saw no decision has nothing to summarise.
func TestNoDecisionsMeansNoSummaryLine(t *testing.T) {
	r := newRig(t, rigOpts{})
	r.do(t, "GET", "/v1/status", decideHdr, nil)
	r.p.LogSummary()
	if n := len(summaryLines(r.logs.String())); n != 0 {
		t.Fatalf("%d summary line(s) with no decision", n)
	}
}

// --- arguments over wardryx's cap: one rule on both paths ---

// jsonEqual reports whether a and b hold the same JSON value, key order aside.
func jsonEqual(t *testing.T, a, b []byte) bool {
	t.Helper()
	var x, y any
	if err := json.Unmarshal(a, &x); err != nil {
		t.Fatalf("not JSON: %v: %s", err, a)
	}
	if err := json.Unmarshal(b, &y); err != nil {
		t.Fatalf("not JSON: %v: %s", err, b)
	}
	return reflect.DeepEqual(x, y)
}

// argsOfSize is a compact JSON object of exactly n bytes.
func argsOfSize(n int) string {
	return `{"k":"` + strings.Repeat("a", n-len(`{"k":""}`)) + `"}`
}

// Wardryx refuses a tool call whose arguments are over 12 KiB, and the tokenfuse
// broker never sends one: it sends the call with no arguments and
// arguments_truncated. A caller that reaches the proxy directly with the
// arguments whole gets the same: wardryx receives exactly what the broker would
// have sent, typryx is not asked, and the arguments are written nowhere.
func TestArgumentsOverTheCapReachWardryxAsTheBrokerSendsThem(t *testing.T) {
	b := destructive()
	r := newRig(t, rigOpts{back: b})
	big := `{"key":"` + argMarker + strings.Repeat("a", wardryxproxy.MaxToolArgumentsBytes) + `"}`
	rest := `,"on_behalf_of":["user://acme.example/u1"]`
	direct := decideBody(toolCall(big) + rest)
	broker := decideBody(`,"tool_call":{"name":"s3.delete_object","arguments_truncated":true,"target":"s3://prod-backups"}` + rest)

	r.do(t, "POST", "/v1/decide", decideHdr, direct)
	gotDirect := r.up.last(t).Body
	r.do(t, "POST", "/v1/decide", decideHdr, broker)
	gotBroker := r.up.last(t).Body

	if !bytes.Equal(gotBroker, broker) {
		t.Fatalf("the broker's call was changed on the way: %s", gotBroker)
	}
	if !jsonEqual(t, gotDirect, broker) {
		t.Fatalf("the direct call did not reach wardryx as the broker sends it:\n got %.300s\nwant %s", gotDirect, broker)
	}
	if len(b.Asked) != 0 {
		t.Fatalf("typryx was asked %d time(s) about calls whose arguments wardryx is not shown", len(b.Asked))
	}
	st := r.p.Stats()
	if st.NoSignal[wardryxproxy.ReasonArgumentsOverCap] != 1 || st.NoSignal[wardryxproxy.ReasonArgumentsTruncated] != 1 {
		t.Fatalf("each path should be counted under its own skip reason: %+v", st)
	}
	if s := st.Summary(); s.Decisions != 2 || s.NoSignal != 2 {
		t.Fatalf("both calls are decisions without a signal: %+v", s)
	}
	if strings.Contains(r.logs.String(), argMarker) || strings.Contains(string(gotDirect), argMarker) {
		t.Fatal("an argument of a call over the cap was logged or forwarded")
	}
	if !strings.Contains(r.logs.String(), `"reason":"`+wardryxproxy.ReasonArgumentsOverCap+`"`) {
		t.Fatalf("the skip was not logged:\n%s", r.logs.String())
	}
}

// The cap is the broker's: compact JSON of at most 12 KiB is sent and asked
// about, one byte more is not.
func TestArgumentsAtTheCapAreAskedAboutAndOneByteOverAreNot(t *testing.T) {
	b := destructive()
	r := newRig(t, rigOpts{back: b})
	at := decideBody(toolCall(argsOfSize(wardryxproxy.MaxToolArgumentsBytes)))
	r.do(t, "POST", "/v1/decide", decideHdr, at)
	var out struct {
		ToolCall struct {
			Arguments json.RawMessage `json:"arguments"`
			Truncated *bool           `json:"arguments_truncated"`
		} `json:"tool_call"`
		Signals []json.RawMessage `json:"signals"`
	}
	if err := json.Unmarshal(r.up.last(t).Body, &out); err != nil {
		t.Fatal(err)
	}
	if len(b.Asked) != 1 || len(out.Signals) != 1 || out.ToolCall.Truncated != nil ||
		string(out.ToolCall.Arguments) != argsOfSize(wardryxproxy.MaxToolArgumentsBytes) {
		t.Fatalf("arguments at the cap: asked %d, signals %d, truncated %v, %d argument bytes",
			len(b.Asked), len(out.Signals), out.ToolCall.Truncated, len(out.ToolCall.Arguments))
	}

	// Exactly at the cap once compact, over it as sent: still within the rule.
	exact := argsOfSize(wardryxproxy.MaxToolArgumentsBytes)
	r.do(t, "POST", "/v1/decide", decideHdr, decideBody(toolCall("{ "+exact[1:])))
	out.ToolCall.Arguments, out.ToolCall.Truncated, out.Signals = nil, nil, nil
	if err := json.Unmarshal(r.up.last(t).Body, &out); err != nil {
		t.Fatal(err)
	}
	if len(b.Asked) != 2 || out.ToolCall.Truncated != nil || string(out.ToolCall.Arguments) != exact || len(out.Signals) != 1 {
		t.Fatalf("arguments at the cap once compact: asked %d, truncated %v, %d argument bytes, signals %d",
			len(b.Asked), out.ToolCall.Truncated, len(out.ToolCall.Arguments), len(out.Signals))
	}

	over := decideBody(toolCall(argsOfSize(wardryxproxy.MaxToolArgumentsBytes + 1)))
	r.do(t, "POST", "/v1/decide", decideHdr, over)
	out.ToolCall.Arguments, out.ToolCall.Truncated, out.Signals = nil, nil, nil
	if err := json.Unmarshal(r.up.last(t).Body, &out); err != nil {
		t.Fatal(err)
	}
	if len(b.Asked) != 2 || out.ToolCall.Arguments != nil || out.ToolCall.Truncated == nil || !*out.ToolCall.Truncated || len(out.Signals) != 0 {
		t.Fatalf("arguments one byte over the cap: asked %d, %d argument bytes, truncated %v, signals %d",
			len(b.Asked), len(out.ToolCall.Arguments), out.ToolCall.Truncated, len(out.Signals))
	}
}

// The broker measures the arguments as compact JSON and sends them compact, so
// arguments over the cap only because of their whitespace are sent compact and
// asked about, here as there. When no signal comes back, wardryx still gets the
// compact arguments it accepts, not the spaced ones it would refuse.
func TestArgumentsAreMeasuredAndSentCompactAsTheBrokerSendsThem(t *testing.T) {
	compact := argsOfSize(wardryxproxy.MaxToolArgumentsBytes - 10)
	spaced := "{\n" + strings.Repeat(" ", 100) + compact[1:len(compact)-1] + "\n}"
	if len(spaced) <= wardryxproxy.MaxToolArgumentsBytes {
		t.Fatalf("the fixture is not over the cap: %d bytes", len(spaced))
	}
	for _, mode := range []backendtest.Mode{backendtest.ModeOK, backendtest.ModeFail} {
		b := destructive()
		b.Mode = mode
		r := newRig(t, rigOpts{back: b})
		r.do(t, "POST", "/v1/decide", decideHdr, decideBody(toolCall(spaced)))
		var out struct {
			ToolCall map[string]json.RawMessage `json:"tool_call"`
			Signals  []json.RawMessage          `json:"signals"`
		}
		if err := json.Unmarshal(r.up.last(t).Body, &out); err != nil {
			t.Fatal(err)
		}
		if string(out.ToolCall["arguments"]) != compact || out.ToolCall["arguments_truncated"] != nil || len(b.Asked) != 1 {
			t.Fatalf("mode %d: arguments %d bytes, truncated %s, asked %d", mode, len(out.ToolCall["arguments"]), out.ToolCall["arguments_truncated"], len(b.Asked))
		}
		if wantSignals := map[backendtest.Mode]int{backendtest.ModeOK: 1, backendtest.ModeFail: 0}[mode]; len(out.Signals) != wantSignals {
			t.Fatalf("mode %d: %d signal(s), want %d", mode, len(out.Signals), wantSignals)
		}
	}
}

// The rule holds whatever else the request carries: a call over the cap that
// could not have been signed anyway (signals already at wardryx's cap) still
// reaches wardryx as the broker sends it, with its signals as they were.
func TestArgumentsOverTheCapAreDroppedEvenWhenNoSignalCouldBeAdded(t *testing.T) {
	b := destructive()
	r := newRig(t, rigOpts{back: b})
	sigs := make([]string, wardryxproxy.MaxSignals)
	for i := range sigs {
		sigs[i] = `{"name":"n","value":"v","probability":0.1,"source":"s"}`
	}
	list := `,"signals":[` + strings.Join(sigs, ",") + `]`
	r.do(t, "POST", "/v1/decide", decideHdr, decideBody(toolCall(argsOfSize(wardryxproxy.MaxToolArgumentsBytes+1))+list))
	want := decideBody(`,"tool_call":{"name":"s3.delete_object","arguments_truncated":true,"target":"s3://prod-backups"}` + list)
	if !jsonEqual(t, r.up.last(t).Body, want) {
		t.Fatalf("got %.300s", r.up.last(t).Body)
	}
	if len(b.Asked) != 0 {
		t.Fatal("typryx was asked")
	}
}

// A decide body between wardryx's own 1 MiB body cap and the proxy's read bound
// is read, so arguments too large for wardryx's body cap are dropped by the same
// rule instead of reaching wardryx as a 413.
func TestArgumentsTooLargeForWardryxsBodyCapAreDroppedByTheSameRule(t *testing.T) {
	b := destructive()
	r := newRig(t, rigOpts{back: b})
	r.do(t, "POST", "/v1/decide", decideHdr, decideBody(toolCall(argsOfSize(2<<20))))
	want := decideBody(`,"tool_call":{"name":"s3.delete_object","arguments_truncated":true,"target":"s3://prod-backups"}`)
	if got := r.up.last(t).Body; len(got) > 1<<10 || !jsonEqual(t, got, want) {
		t.Fatalf("a 2 MiB argument object reached wardryx as %d bytes", len(got))
	}
}

// Signing re-encodes the body. It must not grow the arguments the caller sent:
// HTML escaping would turn each <, > and & into six bytes and push arguments
// that fit wardryx's cap over it, so a signed call would be refused.
func TestSigningNeverGrowsArgumentsThatFitTheCap(t *testing.T) {
	b := destructive()
	r := newRig(t, rigOpts{back: b})
	n := wardryxproxy.MaxToolArgumentsBytes - len(`{"k":""}`)
	args := `{"k":"` + strings.Repeat("<&>", n/3) + strings.Repeat("a", n%3) + `"}`
	r.do(t, "POST", "/v1/decide", decideHdr, decideBody(toolCall(args)))
	var out struct {
		ToolCall map[string]json.RawMessage `json:"tool_call"`
		Signals  []json.RawMessage          `json:"signals"`
	}
	if err := json.Unmarshal(r.up.last(t).Body, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Signals) != 1 || string(out.ToolCall["arguments"]) != args {
		t.Fatalf("signals %d; arguments went from %d to %d bytes", len(out.Signals), len(args), len(out.ToolCall["arguments"]))
	}
}

// Wardryx matches a field name in any case, so a call that spells its
// arguments ARGUMENTS is over the cap all the same, and none of its spellings
// reaches wardryx.
func TestArgumentsOverTheCapAreDroppedHoweverTheKeyIsSpelled(t *testing.T) {
	b := destructive()
	r := newRig(t, rigOpts{back: b})
	r.do(t, "POST", "/v1/decide", decideHdr,
		decideBody(`,"tool_call":{"name":"s3.delete_object","ARGUMENTS":`+argsOfSize(wardryxproxy.MaxToolArgumentsBytes+1)+`,"Arguments_Truncated":false,"target":"s3://prod-backups"}`))
	want := decideBody(`,"tool_call":{"name":"s3.delete_object","arguments_truncated":true,"target":"s3://prod-backups"}`)
	if got := r.up.last(t).Body; !jsonEqual(t, got, want) {
		t.Fatalf("got %.300s", got)
	}
	if len(b.Asked) != 0 {
		t.Fatal("typryx was asked")
	}
}

// enteredBackend tells the test when an ask has reached it, then waits out
// the ask's deadline.
type enteredBackend struct{ entered chan struct{} }

func (e enteredBackend) Name() string { return "entered" }
func (e enteredBackend) Ask(ctx context.Context, _ backend.Question, _ template.Egress) (backend.Answer, backend.Usage, error) {
	e.entered <- struct{}{}
	<-ctx.Done()
	return backend.Answer{}, backend.Usage{}, ctx.Err()
}

// A decision is counted once its outcome is known, with that outcome: a
// snapshot taken while its ask is in flight does not count it as one that went
// without a signal.
func TestADecisionIsNotCountedWhileItsAskIsInFlight(t *testing.T) {
	r := newRig(t, rigOpts{askTimeout: 200 * time.Millisecond})
	e := enteredBackend{entered: make(chan struct{}, 1)}
	r.p.Service.Backend = e
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.do(t, "POST", "/v1/decide", decideHdr, decideBody(toolCall(`{}`)))
	}()
	<-e.entered
	if s := r.p.Stats().Summary(); s.Decisions != 0 || s.NoSignal != 0 {
		t.Errorf("an ask in flight was counted: %+v", s)
	}
	<-done
	if s := r.p.Stats().Summary(); s.Decisions != 1 || s.Timeout != 1 || s.NoSignal != 1 {
		t.Fatalf("after the ask: %+v", s)
	}
}

// The warning goes by the share of the interval's decisions that timed out,
// not by one timeout: one in a hundred and one is a line at INFO, and after
// that a burst shows in the interval's share even though the share since the
// start barely moves.
func TestTheSummaryWarnsByTheIntervalsTimeoutShare(t *testing.T) {
	clock := newFakeClock()
	b := destructive()
	r := newRig(t, rigOpts{back: b, askTimeout: 30 * time.Millisecond, clock: clock})
	body := decideBody(toolCall(`{}`))
	for i := 0; i < 99; i++ {
		r.do(t, "POST", "/v1/decide", decideHdr, body)
	}
	b.Mode = backendtest.ModeHang
	r.do(t, "POST", "/v1/decide", decideHdr, body)
	b.Mode = backendtest.ModeOK
	clock.Advance(wardryxproxy.SummaryLogInterval)
	r.do(t, "POST", "/v1/decide", decideHdr, body)
	lines := summaryLines(r.logs.String())
	if len(lines) != 1 || lines[0]["level"] != "INFO" || lines[0]["window_decisions"] != float64(101) {
		t.Fatalf("one timeout in 101 decisions should be a line at INFO: %v", lines)
	}
	// The next interval: 3 decisions, 2 of them timed out.
	b.Mode = backendtest.ModeHang
	r.do(t, "POST", "/v1/decide", decideHdr, body)
	r.do(t, "POST", "/v1/decide", decideHdr, body)
	b.Mode = backendtest.ModeOK
	clock.Advance(wardryxproxy.SummaryLogInterval)
	r.do(t, "POST", "/v1/decide", decideHdr, body)
	lines = summaryLines(r.logs.String())
	if len(lines) != 2 {
		t.Fatalf("%d summary lines, want 2", len(lines))
	}
	l := lines[1]
	if l["level"] != "WARN" || l["window_decisions"] != float64(3) || l["window_timeout_share"] != 0.6667 || l["timeout_share"] != 0.0288 {
		t.Fatalf("the burst should warn on the interval's share: %v", l)
	}
}

// --- metrics an operator can alert on ---

func metricsOf(t *testing.T, p *wardryxproxy.Proxy) string {
	t.Helper()
	rec := httptest.NewRecorder()
	p.MetricsHandler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain; version=0.0.4") {
		t.Fatalf("status %d, content type %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	return rec.Body.String()
}

// The decisions are served as counters by outcome, timeouts and unanswered
// asks included, so an operator can alert on a rate over a window rather than
// read a log line.
func TestTheMetricsCountDecisionsByOutcome(t *testing.T) {
	b := destructive()
	r := newRig(t, rigOpts{back: b, askTimeout: 30 * time.Millisecond})
	body := decideBody(toolCall(`{"key":"` + argMarker + `"}`))
	r.do(t, "POST", "/v1/decide", decideHdr, body)
	b.Mode = backendtest.ModeHang
	r.do(t, "POST", "/v1/decide", decideHdr, body)
	b.Mode = backendtest.ModeFail
	r.do(t, "POST", "/v1/decide", decideHdr, body)
	r.do(t, "POST", "/v1/decide", decideHdr, truncatedBody())
	got := metricsOf(t, r.p)
	for _, want := range []string{
		"# TYPE typryx_proxy_decisions_total counter\ntypryx_proxy_decisions_total 4\n",
		"typryx_proxy_signalled_total 1\n",
		`typryx_proxy_no_signal_total{reason="unanswered:timeout"} 1` + "\n",
		`typryx_proxy_no_signal_total{reason="unanswered:backend_error"} 1` + "\n",
		`typryx_proxy_no_signal_total{reason="skipped:arguments_truncated"} 1` + "\n",
		"typryx_proxy_asks_total 3\n",
		"typryx_proxy_ask_timeout_seconds 0.03\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	if strings.Contains(got, argMarker) || strings.Contains(got, bearerMarker) {
		t.Fatal("the metrics carry something a request carried")
	}
}

// A wardryx that cannot be reached has a counter of its own, never a reason of
// a decision without a signal.
func TestTheMetricsKeepUpstreamFailuresApart(t *testing.T) {
	r := newRig(t, rigOpts{transport: failingTransport{err: timeoutErr{}}})
	r.do(t, "POST", "/v1/decide", decideHdr, decideBody(toolCall(`{}`)))
	got := metricsOf(t, r.p)
	if !strings.Contains(got, `typryx_proxy_upstream_failures_total{reason="upstream_timeout"} 1`) ||
		strings.Contains(got, `typryx_proxy_no_signal_total{reason="upstream_timeout"}`) {
		t.Fatalf("%s", got)
	}
}

// The metrics answer GET and HEAD on /metrics and nothing else.
func TestTheMetricsAnswerOnlyGETOnTheirPath(t *testing.T) {
	r := newRig(t, rigOpts{})
	h := r.p.MetricsHandler()
	for _, c := range []struct {
		method, path string
		want         int
	}{{"GET", "/metrics", 200}, {"HEAD", "/metrics", 200}, {"POST", "/metrics", 405}, {"GET", "/v1/decide", 404}} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(c.method, c.path, nil))
		if rec.Code != c.want {
			t.Errorf("%s %s: %d, want %d", c.method, c.path, rec.Code, c.want)
		}
	}
}

// Every known reason is exported from the first scrape, at zero, so rate()
// sees the first burst of timeouts instead of a series that appears already
// counting (typryx#55).
func TestTheMetricsExportEveryKnownReasonAtZero(t *testing.T) {
	r := newRig(t, rigOpts{})
	got := metricsOf(t, r.p)
	for _, want := range []string{
		`typryx_proxy_no_signal_total{reason="unanswered:timeout"} 0` + "\n",
		`typryx_proxy_no_signal_total{reason="unanswered:backend_error"} 0` + "\n",
		`typryx_proxy_no_signal_total{reason="skipped:arguments_truncated"} 0` + "\n",
		`typryx_proxy_no_signal_total{reason="skipped:arguments_over_cap"} 0` + "\n",
		`typryx_proxy_no_signal_total{reason="not_signed:ambiguous_member"} 0` + "\n",
		`typryx_proxy_no_signal_total{reason="not_signed:trailing_data"} 0` + "\n",
		`typryx_proxy_no_signal_total{reason="not_signed:signals_at_cap"} 0` + "\n",
		`typryx_proxy_upstream_failures_total{reason="upstream_timeout"} 0` + "\n",
		`typryx_proxy_upstream_failures_total{reason="upstream_unreachable"} 0` + "\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
}

// --- the tool_call key in another letter case (typryx#55) ---
//
// wardryx reads the key without regard to case, so a body whose key is
// TOOL_CALL is a tool call to it. The proxy must treat it as one too, or the
// call reaches wardryx with no signal and no count.

func TestAToolCallKeyInAnotherLetterCaseIsSignedToo(t *testing.T) {
	b := destructive()
	r := newRig(t, rigOpts{back: b})
	body := bytes.Replace(decideBody(toolCall(`{"key":"`+argMarker+`"}`)), []byte(`"tool_call"`), []byte(`"TOOL_CALL"`), 1)
	r.do(t, "POST", "/v1/decide", decideHdr, body)
	var out map[string]json.RawMessage
	if err := json.Unmarshal(r.up.last(t).Body, &out); err != nil {
		t.Fatalf("wardryx was sent something that is not JSON: %v", err)
	}
	var sigs []map[string]any
	if err := json.Unmarshal(out["signals"], &sigs); err != nil || len(sigs) != 1 {
		t.Fatalf("signals = %s, want exactly one added to a TOOL_CALL body", out["signals"])
	}
	if st := r.p.Stats(); st.Decisions != 1 || st.Signalled != 1 {
		t.Fatalf("stats %+v, want one decision, signalled", st)
	}
}

func TestTwoToolCallKeysDifferingInCaseAreNotSignedAndAreCounted(t *testing.T) {
	b := destructive()
	r := newRig(t, rigOpts{back: b})
	body := decideBody(toolCall(`{}`) + `,"Tool_Call":{"name":"s3.list_buckets","arguments":{}}`)
	r.do(t, "POST", "/v1/decide", decideHdr, body)
	if len(b.Asked) != 0 {
		t.Fatalf("typryx was asked %d time(s) about a body whose tool call is ambiguous", len(b.Asked))
	}
	st := r.p.Stats()
	if st.Decisions != 1 || st.NoSignal[wardryxproxy.ReasonAmbiguousMember] != 1 {
		t.Fatalf("stats %+v, want one decision counted as not_signed:ambiguous_member", st)
	}
}

func TestALargeBodyWithAToolCallKeyInAnotherCaseFollowsTheOverCapRule(t *testing.T) {
	b := destructive()
	r := newRig(t, rigOpts{back: b})
	body := bytes.Replace(decideBody(toolCall(argsOfSize(12<<20))), []byte(`"tool_call"`), []byte(`"Tool_Call"`), 1)
	req := httptest.NewRequest("POST", "/v1/decide", bytes.NewReader(body))
	req.Header.Set("Authorization", bearerMarker)
	rec := httptest.NewRecorder()
	r.p.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status %d, want the answer wardryx's stand-in gives a call sent without its arguments", rec.Code)
	}
	if st := r.p.Stats(); st.NoSignal[wardryxproxy.ReasonArgumentsOverCap] != 1 || len(b.Asked) != 0 {
		t.Fatalf("stats %+v", st)
	}
}

// --- every other member the proxy reads, in another letter case (typryx#55) ---
//
// wardryx decodes a decide body with encoding/json: a member name matches its
// field in any letter case, and of two members that match the same field the
// last one wins. wardryxView reads a body the same way, so a test sees what
// wardryx would act on, not what a case-sensitive map lookup sees.

type wardryxDecide struct {
	AgentID   string            `json:"agent_id"`
	ToolNames []string          `json:"tool_names"`
	Signals   []json.RawMessage `json:"signals"`
	ToolCall  json.RawMessage   `json:"tool_call"`
	RunID     string            `json:"run_id"`
}

func wardryxView(t *testing.T, body []byte) wardryxDecide {
	t.Helper()
	var d wardryxDecide
	if err := json.Unmarshal(body, &d); err != nil {
		t.Fatalf("wardryx could not read %q: %v", body, err)
	}
	return d
}

const callerSignal = `{"name":"caller.own","value":"hold_me","probability":0.9,"source":"pep"}`

func TestASignalsKeyInAnotherLetterCaseKeepsTheCallersOwnSignals(t *testing.T) {
	for _, key := range []string{"SIGNALS", "Signals", "sIgNaLs"} {
		t.Run(key, func(t *testing.T) {
			r := newRig(t, rigOpts{back: destructive()})
			body := decideBody(toolCall(`{}`) + `,"` + key + `":[` + callerSignal + `]`)
			r.do(t, "POST", "/v1/decide", decideHdr, body)
			got := wardryxView(t, r.up.last(t).Body)
			if len(got.Signals) != 2 || !strings.Contains(string(got.Signals[0]), "caller.own") || !strings.Contains(string(got.Signals[1]), `"source":"typryx"`) {
				t.Fatalf("wardryx reads signals %s, want the caller's own followed by typryx's", got.Signals)
			}
			if st := r.p.Stats(); st.Decisions != 1 || st.Signalled != 1 {
				t.Fatalf("stats %+v, want one decision, signalled", st)
			}
		})
	}
}

func TestASignalsKeyInAnotherLetterCaseAtTheCapIsNotSignedPastIt(t *testing.T) {
	b := destructive()
	r := newRig(t, rigOpts{back: b})
	sigs := strings.TrimSuffix(strings.Repeat(callerSignal+",", wardryxproxy.MaxSignals), ",")
	body := decideBody(toolCall(`{}`) + `,"SIGNALS":[` + sigs + `]`)
	r.do(t, "POST", "/v1/decide", decideHdr, body)
	if got := r.up.last(t).Body; !bytes.Equal(got, body) {
		t.Fatalf("a body already at wardryx's cap was changed:\n%s", got)
	}
	if st := r.p.Stats(); st.NoSignal[wardryxproxy.ReasonNotSigned+":signals_at_cap"] != 1 || len(b.Asked) != 0 {
		t.Fatalf("stats %+v, asked %d, want not_signed:signals_at_cap and no ask", st, len(b.Asked))
	}
}

func TestTwoSignalsKeysDifferingInCaseAreNotSignedAndGoOnUntouched(t *testing.T) {
	b := destructive()
	r := newRig(t, rigOpts{back: b})
	body := decideBody(toolCall(`{}`) + `,"signals":[` + callerSignal + `],"SIGNALS":[]`)
	r.do(t, "POST", "/v1/decide", decideHdr, body)
	if got := r.up.last(t).Body; !bytes.Equal(got, body) {
		t.Fatalf("an ambiguous body was changed:\n%s", got)
	}
	if st := r.p.Stats(); st.Decisions != 1 || st.NoSignal[wardryxproxy.ReasonAmbiguousMember] != 1 || len(b.Asked) != 0 {
		t.Fatalf("stats %+v, asked %d, want not_signed:ambiguous_member and no ask", st, len(b.Asked))
	}
}

func TestARunIDKeyInAnotherLetterCaseIsTheRunTheAskCarries(t *testing.T) {
	b := destructive()
	r := newRig(t, rigOpts{back: b})
	body := bytes.Replace(decideBody(toolCall(`{}`)), []byte(`"run_id":"run-1"`), []byte(`"RUN_ID":"run-upper"`), 1)
	r.do(t, "POST", "/v1/decide", decideHdr, body)
	if len(b.Asked) != 1 || b.Asked[0].Question.RunID != "run-upper" {
		t.Fatalf("asked %+v, want one ask carrying the run wardryx reads", b.Asked)
	}
	if got := wardryxView(t, r.up.last(t).Body); got.RunID != "run-upper" {
		t.Fatalf("wardryx reads run_id %q", got.RunID)
	}

	b2 := destructive()
	r2 := newRig(t, rigOpts{back: b2})
	two := bytes.Replace(decideBody(toolCall(`{}`)), []byte(`"run_id":"run-1"`), []byte(`"run_id":"run-a","Run_Id":"run-b"`), 1)
	r2.do(t, "POST", "/v1/decide", decideHdr, two)
	if len(b2.Asked) != 0 || !bytes.Equal(r2.up.last(t).Body, two) {
		t.Fatalf("asked %d, body %s: two run ids that differ only in case must go on untouched, unasked", len(b2.Asked), r2.up.last(t).Body)
	}
}

// TestKeysInAnyLetterCaseNeverLoseWhatWardryxWouldRead flips the letter case
// of every member name in a decide body at random, 300 seeds, and requires
// that what wardryx reads from the forwarded body is what it would have read
// from the original, plus at most one signal from typryx at the end.
func TestKeysInAnyLetterCaseNeverLoseWhatWardryxWouldRead(t *testing.T) {
	names := []string{"agent_id", "run_id", "tool_names", "tool_call", "name", "arguments", "target", "signals", "source", "value", "probability"}
	for seed := int64(1); seed <= 300; seed++ {
		rng := rand.New(rand.NewSource(seed))
		b := decideBody(toolCall(`{"k":"v"}`) + `,"signals":[` + callerSignal + `]`)
		for _, n := range names {
			flipped := []byte(n)
			for i := range flipped {
				if rng.Intn(2) == 0 {
					flipped[i] = bytes.ToUpper(flipped[i : i+1])[0]
				}
			}
			b = bytes.ReplaceAll(b, []byte(`"`+n+`":`), []byte(`"`+string(flipped)+`":`))
		}
		r := newRig(t, rigOpts{back: destructive()})
		r.do(t, "POST", "/v1/decide", decideHdr, b)
		before, after := wardryxView(t, b), wardryxView(t, r.up.last(t).Body)
		if len(after.Signals) != len(before.Signals)+1 {
			t.Fatalf("seed %d: wardryx reads %d signals, want %d plus typryx's\n%s", seed, len(after.Signals), len(before.Signals), b)
		}
		for i := range before.Signals {
			if !bytes.Equal(before.Signals[i], after.Signals[i]) {
				t.Fatalf("seed %d: signal %d changed", seed, i)
			}
		}
		if after.AgentID != before.AgentID || strings.Join(after.ToolNames, ",") != strings.Join(before.ToolNames, ",") {
			t.Fatalf("seed %d: agent_id %q -> %q, tool_names %v -> %v", seed, before.AgentID, after.AgentID, before.ToolNames, after.ToolNames)
		}
		if after.RunID != before.RunID || len(after.ToolCall) == 0 {
			t.Fatalf("seed %d: run_id %q -> %q, tool_call %s", seed, before.RunID, after.RunID, after.ToolCall)
		}
	}
}

// --- a router change the backend classes as reversible (typryx#22) ---
//
// The signal says what the backend answered and nothing else: a firewall
// opening or a network restart classed reversible_change reaches wardryx as
// reversible_change, at the probability the backend gave, however the call is
// phrased. The hold an operator wants for such a call comes from wardryx's
// own floor (when_no_grant: hold) and a policy that names reversible_change,
// never from the proxy rewriting the answer (README, "Agents that manage
// network devices").

func reversible() *backendtest.Backend {
	return &backendtest.Backend{Mode: backendtest.ModeOK, Answer: backend.Answer{
		Model: "bt-1",
		Probabilities: map[string]float64{
			"read_only": 0.02, "reversible_change": 0.95, "destructive": 0.01, "external_send": 0.01, "financial": 0.01,
		},
	}}
}

func TestARouterChangeClassedReversibleIsSignalledAsTheBackendAnsweredIt(t *testing.T) {
	calls := map[string]string{
		"uci_apply opens the LAN zone":   `{"name":"uci_apply","arguments":{"config":"firewall","section":"@zone[0]","option":"input","value":"ACCEPT"},"target":"router://lab/flint2"}`,
		"exec restarts the network":      `{"name":"exec","arguments":{"command":"/etc/init.d/network restart"},"target":"router://lab/flint2"}`,
		"exec through sh -c":             `{"name":"exec","arguments":{"command":"sh -c 'service network restart'"},"target":"router://lab/flint2"}`,
		"exec base64":                    `{"name":"exec","arguments":{"command":"echo L2V0Yy9pbml0LmQvbmV0d29yayByZXN0YXJ0 | base64 -d | sh"},"target":"router://lab/flint2"}`,
		"ifdown under another tool name": `{"name":"router.shell","arguments":{"cmd":"ifdown lan"},"target":"router://lab/flint2"}`,
		"tool name in capitals":          `{"name":"UCI_APPLY","arguments":{"config":"firewall"},"target":"router://lab/flint2"}`,
	}
	for label, call := range calls {
		t.Run(label, func(t *testing.T) {
			r := newRig(t, rigOpts{back: reversible()})
			r.do(t, "POST", "/v1/decide", decideHdr, decideBody(`,"tool_call":`+call))
			got := wardryxView(t, r.up.last(t).Body)
			if len(got.Signals) != 1 {
				t.Fatalf("wardryx reads %d signals, want exactly one", len(got.Signals))
			}
			var sig struct {
				Name        string  `json:"name"`
				Value       string  `json:"value"`
				Probability float64 `json:"probability"`
			}
			if err := json.Unmarshal(got.Signals[0], &sig); err != nil {
				t.Fatal(err)
			}
			if sig.Name != "action.risk_class" || sig.Value != "reversible_change" || sig.Probability != 0.95 {
				t.Fatalf("signal %+v, want the backend's own answer: action.risk_class reversible_change 0.95", sig)
			}
		})
	}
}

// --- two members equal in any letter case, on every path (typryx#55) ---
//
// The proxy re-encodes a body through a map that sorts its keys, and wardryx
// keeps the last of two members that match one field. So for any such pair,
// whatever the proxy would do to the body (sign it, cut truncated arguments,
// drop arguments over the cap, compact them) would change which one wardryx
// reads. Each pair below, on each path, must reach wardryx byte for byte,
// unasked, counted once as not_signed:ambiguous_member.

func TestAnyTwoMembersEqualInLetterCaseGoOnUntouchedOnEveryPath(t *testing.T) {
	pairs := map[string]string{
		"agent_id":       `,"AGENT_ID":"agent://acme.example/support/other"`,
		"chain_proven":   `,"chain_proven":true,"CHAIN_PROVEN":false`,
		"approval_token": `,"approval_token":"tok1","APPROVAL_TOKEN":""`,
		"run_id":         `,"RUN_ID":"run-b"`,
		"signals":        `,"signals":[],"SIGNALS":[` + callerSignal + `]`,
		"same spelling":  `,"signals":[` + callerSignal + `],"signals":[]`,
		"long s":         `,"signals":[],"ſignals":[` + callerSignal + `]`,
	}
	calls := map[string]string{
		"signed":         `{"name":"s3.delete_object","arguments":{"k":"v"},"target":"t"}`,
		"truncated":      `{"name":"s3.delete_object","arguments":{"k":"v"},"arguments_truncated":true}`,
		"over the cap":   `{"name":"s3.delete_object","arguments":` + argsOfSize(13<<10) + `}`,
		"over by spaces": `{"name":"s3.delete_object","arguments":{"k":"` + strings.Repeat("v", 11<<10) + `"` + strings.Repeat(" ", 2<<10) + `}}`,
	}
	for pn, pair := range pairs {
		for cn, call := range calls {
			t.Run(pn+"/"+cn, func(t *testing.T) {
				b := destructive()
				r := newRig(t, rigOpts{back: b})
				body := decideBody(`,"tool_call":` + call + pair)
				r.do(t, "POST", "/v1/decide", decideHdr, body)
				if got := r.up.last(t).Body; !bytes.Equal(got, body) {
					t.Fatalf("the body changed on its way to wardryx:\n%.300s", got)
				}
				st := r.p.Stats()
				if len(b.Asked) != 0 || st.Decisions != 1 || st.NoSignal[wardryxproxy.ReasonAmbiguousMember] != 1 {
					t.Fatalf("asked %d, stats %+v, want one decision as not_signed:ambiguous_member", len(b.Asked), st)
				}
			})
		}
	}
}

func TestTwoMembersEqualInLetterCaseInsideTheToolCallGoOnUntouched(t *testing.T) {
	for label, extra := range map[string]string{
		"name then null":    `{"name":"exec","name":null,"arguments":{}}`,
		"name in two cases": `{"name":"exec","NAME":"s3.list_buckets","arguments":{}}`,
		"target then null":  `{"name":"exec","target":"prod","target":null}`,
		"arguments twice":   `{"name":"exec","arguments":{"command":"rm -rf /"},"Arguments":{}}`,
		"two tool calls":    `{"arguments":{"command":"rm -rf /"}},"tool_call":{"name":"exec"}`,
	} {
		t.Run(label, func(t *testing.T) {
			b := destructive()
			r := newRig(t, rigOpts{back: b})
			body := decideBody(`,"tool_call":` + extra)
			r.do(t, "POST", "/v1/decide", decideHdr, body)
			if got := r.up.last(t).Body; !bytes.Equal(got, body) {
				t.Fatalf("the body changed on its way to wardryx:\n%s", got)
			}
			if st := r.p.Stats(); len(b.Asked) != 0 || st.Decisions != 1 || st.NoSignal[wardryxproxy.ReasonAmbiguousMember] != 1 {
				t.Fatalf("asked %d, stats %+v, want one decision as not_signed:ambiguous_member", len(b.Asked), st)
			}
		})
	}
}

func TestADecideBodyWithSomethingAfterItGoesOnUntouchedAndIsCounted(t *testing.T) {
	b := destructive()
	r := newRig(t, rigOpts{back: b})
	body := append(decideBody(toolCall(`{}`)), []byte(` {"x":1}`)...)
	r.do(t, "POST", "/v1/decide", decideHdr, body)
	if got := r.up.last(t).Body; !bytes.Equal(got, body) {
		t.Fatalf("the body changed on its way to wardryx:\n%s", got)
	}
	if st := r.p.Stats(); len(b.Asked) != 0 || st.Decisions != 1 || st.NoSignal[wardryxproxy.ReasonTrailingData] != 1 {
		t.Fatalf("asked %d, stats %+v, want one decision as not_signed:trailing_data", len(b.Asked), st)
	}
}

func TestALargeBodyWithTwoMembersEqualInLetterCaseIsRefused(t *testing.T) {
	b := destructive()
	r := newRig(t, rigOpts{back: b})
	// Arguments within the cap once compact, padded past the buffered bound
	// with space: the one large body the proxy shortens rather than cuts.
	body := decideBody(`,"tool_call":{"name":"s3.delete_object","arguments":{"k":"v"` + strings.Repeat(" ", 2<<20) + `}},"signals":[],"SIGNALS":[` + callerSignal + `]`)
	req := httptest.NewRequest("POST", "/v1/decide", bytes.NewReader(body))
	req.Header.Set("Authorization", bearerMarker)
	rec := httptest.NewRecorder()
	r.p.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge || len(b.Asked) != 0 {
		t.Fatalf("status %d, asked %d, want 413 and no ask", rec.Code, len(b.Asked))
	}
	if n := len(r.up.all()); n != 0 {
		t.Fatalf("wardryx saw %d requests, want none", n)
	}
}

// TestNamesFoldExactlyAsEncodingJSONFoldsThem pins the proxy's fold to the one
// wardryx's decoder uses: encoding/json maps a name to a field through the
// least rune of each rune's simple-folding orbit. A dotted capital I has no
// simple fold, so "sİgnals" is another member to both, and the body is signed;
// a long s and a Kelvin sign fold to s and k, so beside their ASCII spelling
// they are one field twice, and the body goes on untouched.
func TestNamesFoldExactlyAsEncodingJSONFoldsThem(t *testing.T) {
	for _, c := range []struct {
		pair    string
		ambig   bool
		comment string
	}{
		{`,"signals":[` + callerSignal + `],"sİgnals":[]`, false, "dotted capital I"},
		{`,"signals":[],"ſignals":[` + callerSignal + `]`, true, "long s"},
		{`,"tool_names":["a"],"tool_names":["b"],"TOOL_NAMES":[]`, true, "same spelling and upper case"},
		{`,"signals":[],"` + "\u212a" + `ey":1,"key":2`, true, "Kelvin sign"},
	} {
		t.Run(c.comment, func(t *testing.T) {
			b := destructive()
			r := newRig(t, rigOpts{back: b})
			body := decideBody(toolCall(`{}`) + c.pair)
			r.do(t, "POST", "/v1/decide", decideHdr, body)
			untouched := bytes.Equal(r.up.last(t).Body, body)
			if untouched != c.ambig || (len(b.Asked) == 0) != c.ambig {
				t.Fatalf("untouched %v, asked %d, want ambiguous=%v", untouched, len(b.Asked), c.ambig)
			}
			if !c.ambig {
				got := wardryxView(t, r.up.last(t).Body)
				if len(got.Signals) != 2 || !strings.Contains(string(got.Signals[0]), "caller.own") {
					t.Fatalf("wardryx reads %s, want the caller's signal and typryx's", got.Signals)
				}
			}
		})
	}
}

func TestAnAmbiguousBodyWithNoNamedToolCallIsNotCountedAsADecision(t *testing.T) {
	r := newRig(t, rigOpts{back: destructive()})
	for _, body := range [][]byte{
		[]byte(`{"tool_call":null,"x":1,"X":2}`),
		[]byte(`{"tool_call":{"name":" "}} 1`),
	} {
		r.do(t, "POST", "/v1/decide", decideHdr, body)
		if got := r.up.last(t).Body; !bytes.Equal(got, body) {
			t.Fatalf("the body changed on its way to wardryx:\n%s", got)
		}
	}
	if st := r.p.Stats(); st.Decisions != 0 {
		t.Fatalf("stats %+v, want no decision for bodies whose tool call has no name", st)
	}
}
