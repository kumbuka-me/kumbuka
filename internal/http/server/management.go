package server

import (
	"net"
	"net/http"
	"net/http/pprof"
	"net/netip"

	appkithttpserver "github.com/containeroo/appkit/httpserver"
	"github.com/kumbuka-me/kumbuka/internal/http/endpoint"
)

// newManagement constructs operational routes outside application middleware.
func newManagement(config Config) http.Handler {
	routes := appkithttpserver.ManagementRoutes{
		Health:    endpoint.Health(),
		Readiness: endpoint.Ready(config.System),
	}
	if config.MetricsEnabled {
		routes.Metrics = config.Metrics.Metrics()
	}
	management := appkithttpserver.NewManagement(routes)
	if !config.EnableHeapProfiling {
		return management
	}

	mux := http.NewServeMux()
	mux.Handle("/", management)
	mux.Handle("GET /debug/pprof/heap", loopbackOnly(pprof.Handler("heap")))
	return mux
}

// loopbackOnly restricts sensitive heap profiles to direct localhost connections.
func loopbackOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			http.Error(w, "heap profiling requires a loopback connection", http.StatusForbidden)
			return
		}
		addr, err := netip.ParseAddr(host)
		if err != nil || !addr.Unmap().IsLoopback() {
			http.Error(w, "heap profiling requires a loopback connection", http.StatusForbidden)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}
