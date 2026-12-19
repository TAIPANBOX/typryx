package main

import (
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// `typryx wardryx-proxy` is the same typryx behind a reverse proxy: the same
// backend, templates, caps and credentials, validated the same way, plus an
// upstream, an ask timeout and a template of its own.

const starterTemplates = "../../examples/templates"

func proxyEnv(t *testing.T, extra map[string]string) {
	t.Helper()
	clearTyprxEnv(t)
	env := map[string]string{
		"TYPRYX_BACKEND":        "stub",
		"TYPRYX_TEMPLATES":      starterTemplates,
		"TYPRYX_PROXY_UPSTREAM": "http://wardryx:8090",
	}
	for k, v := range extra {
		env[k] = v
	}
	setEnv(t, env)
}

func TestTheProxyStartsOnLoopbackWithItsDefaults(t *testing.T) {
	proxyEnv(t, nil)
	pc, err := loadProxyConfig()
	if err != nil {
		t.Fatalf("a minimal configuration was refused: %v", err)
	}
	if pc.addr != "127.0.0.1:4330" || pc.askTimeout != 500*time.Millisecond || pc.template != "action.risk_class" || pc.upstream.Host != "wardryx:8090" {
		t.Fatalf("defaults: addr %q, timeout %s, template %q, upstream %s", pc.addr, pc.askTimeout, pc.template, pc.upstream)
	}
	rt, err := buildProxyRuntime(pc, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("buildProxyRuntime: %v", err)
	}
	// The proxy's summary of decisions without a signal is written once more
	// when the process stops, so the last minutes are not lost.
	if rt.onShutdown == nil {
		t.Fatal("the proxy runtime writes no summary at shutdown")
	}
}

// The default ask timeout has to fit a Jev call made from a cloud region far
// from the API. Two runs from AWS eu-central-1 on 2026-12-10: J1 timed 20
// direct calls (slowest 236 ms), and with the old default of 150 ms 11 of 20
// decisions reached wardryx with no signal; J3 timed 365 of typryx's own asks
// at p99 255 ms and slowest 384 ms. The default sits above every call
// measured with a quarter to spare and at least 1.9 times the p99, and stays
// under a second; the setting still overrides it.
func TestTheDefaultAskTimeoutFitsAJevCallFromAFarRegion(t *testing.T) {
	const (
		slowestMeasured = 384 * time.Millisecond // J3, the slowest of 385 calls
		p99Measured     = 255 * time.Millisecond // J3
	)
	proxyEnv(t, nil)
	pc, err := loadProxyConfig()
	if err != nil {
		t.Fatal(err)
	}
	if pc.askTimeout < slowestMeasured*5/4 {
		t.Fatalf("the default ask timeout %s leaves less than a quarter over the slowest Jev call measured from eu-central-1 (%s)", pc.askTimeout, slowestMeasured)
	}
	if pc.askTimeout < p99Measured*19/10 {
		t.Fatalf("the default ask timeout %s is under 1.9 times the p99 measured (%s)", pc.askTimeout, p99Measured)
	}
	if pc.askTimeout > time.Second {
		t.Fatalf("the default ask timeout %s would add more than a second to a decision when the backend is down", pc.askTimeout)
	}
	proxyEnv(t, map[string]string{"TYPRYX_PROXY_ASK_TIMEOUT_MS": "150"})
	pc, err = loadProxyConfig()
	if err != nil || pc.askTimeout != 150*time.Millisecond {
		t.Fatalf("an operator's own timeout was not kept: %v %v", pc, err)
	}
}

// The metrics are off unless an address is named, and named, they are served
// on that address alone, never on the proxy's own, where every path belongs to
// wardryx.
func TestTheProxyMetricsAreOffUnlessAnAddressIsNamed(t *testing.T) {
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	proxyEnv(t, nil)
	pc, err := loadProxyConfig()
	if err != nil {
		t.Fatal(err)
	}
	rt, err := buildProxyRuntime(pc, discard)
	if err != nil {
		t.Fatal(err)
	}
	if pc.metricsAddr != "" || rt.metrics != nil {
		t.Fatalf("metrics on with no address: %q %v", pc.metricsAddr, rt.metrics)
	}

	proxyEnv(t, map[string]string{"TYPRYX_PROXY_METRICS_ADDR": "127.0.0.1:9330"})
	pc, err = loadProxyConfig()
	if err != nil {
		t.Fatal(err)
	}
	var logs strings.Builder
	rt, err = buildProxyRuntime(pc, slog.New(slog.NewTextHandler(&logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if rt.metrics == nil || rt.metrics.Addr != "127.0.0.1:9330" {
		t.Fatalf("metrics server: %+v", rt.metrics)
	}
	rec := httptest.NewRecorder()
	rt.metrics.Handler.ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "typryx_proxy_decisions_total 0") {
		t.Fatalf("the metrics listener does not serve the counters: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(logs.String(), "metrics=127.0.0.1:9330") {
		t.Fatalf("the boot line does not name the metrics address: %s", logs.String())
	}
}

func TestAnUnusableMetricsAddressRefusesToStartNamingTheVariable(t *testing.T) {
	for _, v := range []string{"nope", "127.0.0.1:", "127.0.0.1:http", "127.0.0.1:70000", "127.0.0.1:4330"} {
		t.Run(v, func(t *testing.T) {
			proxyEnv(t, map[string]string{"TYPRYX_PROXY_METRICS_ADDR": v})
			_, err := loadProxyConfig()
			if err == nil || !strings.Contains(err.Error(), "TYPRYX_PROXY_METRICS_ADDR") {
				t.Fatalf("accepted or not named: %v", err)
			}
			var ce *configError
			if !isConfigError(err, &ce) {
				t.Errorf("not a configError (exit 2): %v", err)
			}
		})
	}
}

func TestAnUnusableProxySettingRefusesToStartNamingTheVariable(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"no upstream", map[string]string{"TYPRYX_PROXY_UPSTREAM": ""}, "TYPRYX_PROXY_UPSTREAM"},
		{"an upstream with no scheme", map[string]string{"TYPRYX_PROXY_UPSTREAM": "wardryx:8090"}, "TYPRYX_PROXY_UPSTREAM"},
		{"an upstream with userinfo", map[string]string{"TYPRYX_PROXY_UPSTREAM": "http://u:p@wardryx"}, "TYPRYX_PROXY_UPSTREAM"},
		{"an upstream with a query", map[string]string{"TYPRYX_PROXY_UPSTREAM": "http://wardryx?x=1"}, "TYPRYX_PROXY_UPSTREAM"},
		{"a timeout of zero", map[string]string{"TYPRYX_PROXY_ASK_TIMEOUT_MS": "0"}, "TYPRYX_PROXY_ASK_TIMEOUT_MS"},
		{"a negative timeout", map[string]string{"TYPRYX_PROXY_ASK_TIMEOUT_MS": "-1"}, "TYPRYX_PROXY_ASK_TIMEOUT_MS"},
		{"a timeout over the ceiling", map[string]string{"TYPRYX_PROXY_ASK_TIMEOUT_MS": "5001"}, "TYPRYX_PROXY_ASK_TIMEOUT_MS"},
		{"a timeout that is not a number", map[string]string{"TYPRYX_PROXY_ASK_TIMEOUT_MS": "soon"}, "TYPRYX_PROXY_ASK_TIMEOUT_MS"},
		{"a template that does not exist", map[string]string{"TYPRYX_PROXY_TEMPLATE": "nope"}, "TYPRYX_PROXY_TEMPLATE"},
		{"a template that is not a choice", map[string]string{"TYPRYX_PROXY_TEMPLATE": "eval.answer_quality"}, "TYPRYX_PROXY_TEMPLATE"},
		{"a template that names a field a tool call does not carry", map[string]string{"TYPRYX_PROXY_TEMPLATE": "request.complexity"}, "TYPRYX_PROXY_TEMPLATE"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			proxyEnv(t, c.env)
			if _, ok := c.env["TYPRYX_PROXY_UPSTREAM"]; ok && c.env["TYPRYX_PROXY_UPSTREAM"] == "" {
				t.Setenv("TYPRYX_PROXY_UPSTREAM", "")
			}
			_, err := loadProxyConfig()
			if err == nil {
				t.Fatal("accepted")
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("the refusal does not name %s: %v", c.want, err)
			}
			var ce *configError
			if !isConfigError(err, &ce) {
				t.Errorf("not a configError (exit 2): %v", err)
			}
		})
	}
}

func TestTheProxyRefusesAWideBindWithNoCredentialLikeTheServiceDoes(t *testing.T) {
	proxyEnv(t, map[string]string{"TYPRYX_PROXY_ADDR": "0.0.0.0:4330"})
	_, err := loadProxyConfig()
	if err == nil || !strings.Contains(err.Error(), "TYPRYX_PROXY_ADDR") || !strings.Contains(err.Error(), "TYPRYX_KEYS") {
		t.Fatalf("a wide bind with no credential was not refused by name: %v", err)
	}
	var ce *configError
	if isConfigError(err, &ce) {
		t.Error("an open-bind refusal is exit 1, not a configError (exit 2), as for the service")
	}
	proxyEnv(t, map[string]string{"TYPRYX_PROXY_ADDR": "0.0.0.0:4330", "TYPRYX_KEYS": "k=agent://demo.example/proxy"})
	if _, err := loadProxyConfig(); err != nil {
		t.Fatalf("a wide bind with a credential was refused: %v", err)
	}
	proxyEnv(t, map[string]string{"TYPRYX_PROXY_ADDR": "0.0.0.0:4330", "TYPRYX_ALLOW_OPEN_BIND": "1"})
	if _, err := loadProxyConfig(); err != nil {
		t.Fatalf("a wide bind the operator deliberately opened was refused: %v", err)
	}
}

// The service's own address variable is not the proxy's: setting only
// TYPRYX_ADDR to something wide must not make the proxy bind there.
func TestTheProxyReadsItsOwnAddressNotTheServices(t *testing.T) {
	proxyEnv(t, map[string]string{"TYPRYX_ADDR": "0.0.0.0:4320"})
	pc, err := loadProxyConfig()
	if err != nil {
		t.Fatal(err)
	}
	if pc.addr != "127.0.0.1:4330" {
		t.Fatalf("the proxy bound %s, want its own default", pc.addr)
	}
}

// A caller that opens a request and never finishes its body must not hold a
// connection for ever: the proxy's server bounds the whole read (typryx#55).
func TestTheProxyServerBoundsTheWholeRequestRead(t *testing.T) {
	proxyEnv(t, nil)
	pc, err := loadProxyConfig()
	if err != nil {
		t.Fatal(err)
	}
	rt, err := buildProxyRuntime(pc, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if rt.server.ReadTimeout <= 0 || rt.server.ReadTimeout > 2*time.Minute {
		t.Fatalf("ReadTimeout = %v, want a bound of at most two minutes", rt.server.ReadTimeout)
	}
}
