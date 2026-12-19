package wardryxproxy

import (
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
)

// MetricsHandler serves GET /metrics in the Prometheus text format: the
// decisions the proxy could have signed, by outcome, as counters an operator
// can take a rate of and alert on. It is served on an address of its own
// (TYPRYX_PROXY_METRICS_ADDR), never on the proxy's, because every path the
// proxy answers belongs to wardryx. It carries counts and nothing a request
// carried.
//
// The share of decisions that went without a signal over the last five minutes,
// for an alert:
//
//	sum(rate(typryx_proxy_no_signal_total[5m])) / sum(rate(typryx_proxy_decisions_total[5m]))
//
// and the share that timed out:
//
//	sum(rate(typryx_proxy_no_signal_total{reason="unanswered:timeout"}[5m])) / sum(rate(typryx_proxy_decisions_total[5m]))
func (p *Proxy) MetricsHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/metrics" {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		p.writeMetrics(w)
	})
}

func (p *Proxy) writeMetrics(w io.Writer) {
	st := p.Stats()
	// Known reasons start at zero, so rate() sees the first burst of a reason
	// and not a series that first appears already counting.
	noSignal, upstream := map[string]int64{}, map[string]int64{}
	for _, k := range []string{"unanswered:timeout", "unanswered:backend_error", ReasonArgumentsTruncated, ReasonArgumentsOverCap, ReasonAmbiguousMember, ReasonTrailingData, ReasonNotSigned + ":signals_at_cap"} {
		noSignal[k] = 0
	}
	for _, k := range []string{"upstream_timeout", "upstream_unreachable"} {
		upstream[k] = 0
	}
	for k, v := range st.NoSignal {
		if strings.HasPrefix(k, "upstream_") {
			upstream[k] = v
		} else {
			noSignal[k] = v
		}
	}
	counter := func(name, help string, v int64) {
		fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s counter\n%s %d\n", name, help, name, name, v)
	}
	labelled := func(name, help string, by map[string]int64) {
		fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s counter\n", name, help, name)
		keys := make([]string, 0, len(by))
		for k := range by {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(w, "%s{reason=\"%s\"} %d\n", name, escapeLabel(k), by[k])
		}
	}
	counter("typryx_proxy_decisions_total", "Decide requests carrying a tool call the proxy could have signed, counted once their outcome is known.", st.Decisions)
	counter("typryx_proxy_signalled_total", "Decisions that reached wardryx with a typryx signal.", st.Signalled)
	labelled("typryx_proxy_no_signal_total", "Decisions that reached wardryx without a signal, by reason; unanswered:timeout is an ask that ran out of the ask timeout.", noSignal)
	counter("typryx_proxy_asks_total", "Asks started; an ask in flight is counted here before its decision is.", st.Asked)
	labelled("typryx_proxy_upstream_failures_total", "Requests that could not reach wardryx; the caller's own fail mode decides those.", upstream)
	fmt.Fprintf(w, "# HELP typryx_proxy_ask_timeout_seconds The most one ask may add to a decision.\n# TYPE typryx_proxy_ask_timeout_seconds gauge\ntypryx_proxy_ask_timeout_seconds %s\n",
		strconv.FormatFloat(p.AskTimeout.Seconds(), 'g', -1, 64))
}

// escapeLabel escapes a label value for the text format.
func escapeLabel(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(s)
}
