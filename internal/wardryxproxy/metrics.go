package wardryxproxy

import "net/http"

// MetricsHandler is not built yet: this commit carries the tests that define
// it, so they can be seen failing in CI before the implementation lands.
func (p *Proxy) MetricsHandler() http.Handler { return http.NotFoundHandler() }

func escapeLabel(s string) string { return s }
