package metrics

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kumbuka-me/kumbuka/pkg/plugin"
	"github.com/kumbuka-me/sdk/pluginpackage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pluginProviderStub supplies deterministic plugin lifecycle state for metric tests.
type pluginProviderStub struct {
	// plugins contains the plugin metadata returned by the test double.
	plugins []plugin.LoadedPlugin
}

// Plugins returns the configured plugin metadata snapshot.
func (s pluginProviderStub) Plugins() []plugin.LoadedPlugin { return s.plugins }

func TestRegistryExposesBuildAndRuntimeMetrics(t *testing.T) {
	t.Parallel()

	registry := NewRegistry(true, "1.2.3", "abc123")
	output := scrapeMetrics(t, registry)

	assert.Contains(t, output, `kumbuka_build_info{commit="abc123",version="1.2.3"} 1`)
	assert.Contains(t, output, "go_goroutines")
	assert.Contains(t, output, "process_cpu_seconds_total")
}

func TestRegistryInstrumentsStableHTTPRoute(t *testing.T) {
	t.Parallel()

	registry := NewRegistry(true, "test", "test")
	mux := http.NewServeMux()
	mux.HandleFunc("GET /pages/{slug...}", func(response http.ResponseWriter, _ *http.Request) {
		response.WriteHeader(http.StatusNoContent)
	})
	handler := registry.InstrumentHTTP(mux)

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/pages/private/runbook", nil))
	require.Equal(t, http.StatusNoContent, response.Code)

	output := scrapeMetrics(t, registry)
	assert.Contains(t, output, `kumbuka_http_requests_total{code="204",method="GET",route="/pages/{slug...}"} 1`)
	assert.Contains(t, output, `kumbuka_http_request_duration_seconds_count{method="GET",route="/pages/{slug...}"} 1`)
	assert.NotContains(t, output, "private/runbook")
}

// TestRegistryDoesNotSpecialCaseOperationalRouteNames verifies route exclusions live in HTTP composition rather than metrics.
func TestRegistryDoesNotSpecialCaseOperationalRouteNames(t *testing.T) {
	t.Parallel()

	registry := NewRegistry(true, "test", "test")
	mux := http.NewServeMux()
	mux.HandleFunc("GET /metrics", func(response http.ResponseWriter, _ *http.Request) {
		response.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /healthz", func(response http.ResponseWriter, _ *http.Request) {
		response.WriteHeader(http.StatusNoContent)
	})
	handler := registry.InstrumentHTTP(mux)

	for _, path := range []string{"/metrics", "/healthz"} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusNoContent, response.Code)
	}

	output := scrapeMetrics(t, registry)
	assert.Contains(t, output, `kumbuka_http_requests_total{code="204",method="GET",route="/metrics"} 1`)
	assert.Contains(t, output, `kumbuka_http_requests_total{code="204",method="GET",route="/healthz"} 1`)
}

// TestRegistryUsesBoundedLabelBeforeRouting verifies middleware rejections never expose raw request paths.
func TestRegistryUsesBoundedLabelBeforeRouting(t *testing.T) {
	t.Parallel()

	registry := NewRegistry(true, "test", "test")
	handler := registry.InstrumentHTTP(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		response.WriteHeader(http.StatusForbidden)
	}))

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/private/user-supplied/path", nil))
	require.Equal(t, http.StatusForbidden, response.Code)

	output := scrapeMetrics(t, registry)
	assert.Contains(t, output, `kumbuka_http_requests_total{code="403",method="POST",route="unmatched"} 1`)
	assert.NotContains(t, output, "user-supplied")
}

func TestRegistryObservesPluginInvocations(t *testing.T) {
	t.Parallel()

	registry := NewRegistry(true, "test", "test")
	registry.ObservePluginInvocation("me.kumbuka.callouts", "callouts", "preprocess", 25*time.Millisecond, nil)
	registry.ObservePluginInvocation("me.kumbuka.callouts", "callouts", "preprocess", 10*time.Millisecond, errors.New("failed"))

	output := scrapeMetrics(t, registry)
	assert.Contains(t, output, `kumbuka_plugin_invocations_total{module="callouts",plugin="me.kumbuka.callouts",stage="preprocess"} 2`)
	assert.Contains(t, output, `kumbuka_plugin_invocation_errors_total{module="callouts",plugin="me.kumbuka.callouts",stage="preprocess"} 1`)
	assert.Contains(t, output, `kumbuka_plugin_invocation_duration_seconds_count{module="callouts",plugin="me.kumbuka.callouts",stage="preprocess"} 2`)
}

func TestRegistryCollectsCurrentPluginCounts(t *testing.T) {
	t.Parallel()

	registry := NewRegistry(true, "test", "test")
	registry.RegisterPluginProvider(pluginProviderStub{plugins: []plugin.LoadedPlugin{
		{Enabled: true, Manifest: pluginpackage.Manifest{ID: "me.kumbuka.enabled"}},
		{Enabled: false, Manifest: pluginpackage.Manifest{ID: "me.kumbuka.disabled"}},
	}})

	output := scrapeMetrics(t, registry)
	assert.Contains(t, output, "kumbuka_plugins_installed 2")
	assert.Contains(t, output, "kumbuka_plugins_enabled 1")
}

// TestDisabledRegistryIsNoop verifies the deployment switch disables collection without altering request handling.
func TestDisabledRegistryIsNoop(t *testing.T) {
	t.Parallel()

	registry := NewRegistry(false, "test", "test")
	called := false
	handler := registry.InstrumentHTTP(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		called = true
		response.WriteHeader(http.StatusNoContent)
	}))

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/example", nil))

	assert.True(t, called)
	assert.Equal(t, http.StatusNoContent, response.Code)

	metricsResponse := httptest.NewRecorder()
	registry.Metrics().ServeHTTP(metricsResponse, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	assert.Equal(t, http.StatusNotFound, metricsResponse.Code)
}

// scrapeMetrics returns the text exposition produced by the registry handler.
func scrapeMetrics(t *testing.T, registry *Registry) string {
	t.Helper()

	request := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	response := httptest.NewRecorder()
	registry.Metrics().ServeHTTP(response, request)

	require.Equal(t, http.StatusOK, response.Code)
	body, err := io.ReadAll(response.Result().Body)
	require.NoError(t, err)
	require.NoError(t, response.Result().Body.Close())
	return strings.TrimSpace(string(body))
}

func TestRegistryTracksWASMGuestMemoryAcrossOverlappingVersions(t *testing.T) {
	t.Parallel()

	registry := NewRegistry(true, "test", "test")
	pluginID := "me.kumbuka.fixture"

	registry.ObservePluginWASMInstance(pluginID, 101, true, 2<<20)
	output := scrapeMetrics(t, registry)
	assert.Contains(t, output, `kumbuka_plugin_wasm_memory_bytes{plugin_id="me.kumbuka.fixture"} 2.097152e+06`)
	assert.Contains(t, output, `kumbuka_plugin_wasm_active{plugin_id="me.kumbuka.fixture"} 1`)
	assert.Contains(t, output, `kumbuka_plugin_wasm_memory_peak_bytes{plugin_id="me.kumbuka.fixture"} 2.097152e+06`)

	// A rolling upgrade can have both guest versions alive at once.
	registry.ObservePluginWASMInstance(pluginID, 102, true, 3<<20)
	output = scrapeMetrics(t, registry)
	assert.Contains(t, output, `kumbuka_plugin_wasm_memory_bytes{plugin_id="me.kumbuka.fixture"} 5.24288e+06`)
	assert.Contains(t, output, `kumbuka_plugin_wasm_active{plugin_id="me.kumbuka.fixture"} 2`)
	assert.Contains(t, output, `kumbuka_plugin_wasm_memory_peak_bytes{plugin_id="me.kumbuka.fixture"} 5.24288e+06`)

	// A guest can be discarded after a trap without disabling its plugin.
	registry.ObservePluginWASMInstance(pluginID, 101, false, 999)
	output = scrapeMetrics(t, registry)
	assert.Contains(t, output, `kumbuka_plugin_wasm_memory_bytes{plugin_id="me.kumbuka.fixture"} 3.145728e+06`)
	assert.Contains(t, output, `kumbuka_plugin_wasm_active{plugin_id="me.kumbuka.fixture"} 1`)
	assert.Contains(t, output, `kumbuka_plugin_wasm_memory_peak_bytes{plugin_id="me.kumbuka.fixture"} 5.24288e+06`)

	// Closing the old guest must not remove the replacement's metrics.
	registry.RemovePluginWASMInstance(pluginID, 101)
	assert.Contains(t, scrapeMetrics(t, registry), `kumbuka_plugin_wasm_active{plugin_id="me.kumbuka.fixture"} 1`)

	registry.RemovePluginWASMInstance(pluginID, 102)
	output = scrapeMetrics(t, registry)
	assert.NotContains(t, output, `kumbuka_plugin_wasm_memory_bytes{plugin_id="me.kumbuka.fixture"}`)
	assert.NotContains(t, output, `kumbuka_plugin_wasm_active{plugin_id="me.kumbuka.fixture"}`)
	assert.NotContains(t, output, `kumbuka_plugin_wasm_memory_peak_bytes{plugin_id="me.kumbuka.fixture"}`)
}

func TestRegistryWASMMetricsIgnoreDisabledCollectionAndUnknownRemoval(t *testing.T) {
	t.Parallel()

	registry := NewRegistry(false, "test", "test")
	registry.ObservePluginWASMInstance("example", 1, true, 1<<20)
	registry.RemovePluginWASMInstance("example", 1)

	enabled := NewRegistry(true, "test", "test")
	enabled.RemovePluginWASMInstance("example", 999)
	assert.NotContains(t, scrapeMetrics(t, enabled), `kumbuka_plugin_wasm_active{plugin_id="example"}`)
}

func TestRegistryTracksCompiledModulesAcrossSharedLeasesAndUpgrades(t *testing.T) {
	t.Parallel()

	registry := NewRegistry(true, "test", "test")
	firstPlugin := "me.kumbuka.first"
	secondPlugin := "me.kumbuka.second"

	registry.ObservePluginCompiledModule(firstPlugin, 101, "shared", 2<<20)
	registry.ObservePluginCompiledModule(firstPlugin, 102, "shared", 2<<20)
	registry.ObservePluginCompiledModule(secondPlugin, 201, "shared", 2<<20)
	output := scrapeMetrics(t, registry)
	assert.Contains(t, output, `kumbuka_plugin_wasm_compiled_modules{plugin_id="me.kumbuka.first"} 1`)
	assert.Contains(t, output, `kumbuka_plugin_wasm_compiled_source_bytes{plugin_id="me.kumbuka.first"} 2.097152e+06`)
	assert.Contains(t, output, `kumbuka_plugin_wasm_compiled_leases{plugin_id="me.kumbuka.first"} 2`)
	assert.Contains(t, output, `kumbuka_wasm_compiled_modules 1`)
	assert.Contains(t, output, `kumbuka_wasm_compiled_source_bytes 2.097152e+06`)
	assert.Contains(t, output, `kumbuka_wasm_compiled_leases 3`)

	// A new version with different code contributes a second distinct module.
	registry.ObservePluginCompiledModule(firstPlugin, 103, "replacement", 3<<20)
	output = scrapeMetrics(t, registry)
	assert.Contains(t, output, `kumbuka_plugin_wasm_compiled_modules{plugin_id="me.kumbuka.first"} 2`)
	assert.Contains(t, output, `kumbuka_plugin_wasm_compiled_source_bytes{plugin_id="me.kumbuka.first"} 5.24288e+06`)
	assert.Contains(t, output, `kumbuka_wasm_compiled_modules 2`)
	assert.Contains(t, output, `kumbuka_wasm_compiled_source_bytes 5.24288e+06`)
	assert.Contains(t, output, `kumbuka_wasm_compiled_leases 4`)

	registry.RemovePluginCompiledModule(firstPlugin, 101)
	registry.RemovePluginCompiledModule(firstPlugin, 102)
	output = scrapeMetrics(t, registry)
	assert.Contains(t, output, `kumbuka_plugin_wasm_compiled_modules{plugin_id="me.kumbuka.first"} 1`)
	assert.Contains(t, output, `kumbuka_wasm_compiled_modules 2`)

	registry.RemovePluginCompiledModule(secondPlugin, 201)
	output = scrapeMetrics(t, registry)
	assert.NotContains(t, output, `kumbuka_plugin_wasm_compiled_modules{plugin_id="me.kumbuka.second"}`)
	assert.Contains(t, output, `kumbuka_wasm_compiled_modules 1`)
	assert.Contains(t, output, `kumbuka_wasm_compiled_source_bytes 3.145728e+06`)

	registry.RemovePluginCompiledModule(firstPlugin, 103)
	output = scrapeMetrics(t, registry)
	assert.NotContains(t, output, `kumbuka_plugin_wasm_compiled_modules{plugin_id="me.kumbuka.first"}`)
	assert.NotContains(t, output, `kumbuka_plugin_wasm_compiled_source_bytes{plugin_id="me.kumbuka.first"}`)
	assert.NotContains(t, output, `kumbuka_plugin_wasm_compiled_leases{plugin_id="me.kumbuka.first"}`)
	assert.Contains(t, output, `kumbuka_wasm_compiled_modules 0`)
	assert.Contains(t, output, `kumbuka_wasm_compiled_source_bytes 0`)
	assert.Contains(t, output, `kumbuka_wasm_compiled_leases 0`)
}

func TestCompiledModuleMetricsIgnoreDisabledCollectionAndUnknownRemoval(t *testing.T) {
	t.Parallel()

	disabled := NewRegistry(false, "test", "test")
	disabled.ObservePluginCompiledModule("example", 1, "code", 42)
	disabled.RemovePluginCompiledModule("example", 1)

	enabled := NewRegistry(true, "test", "test")
	enabled.RemovePluginCompiledModule("example", 999)
	enabled.ObservePluginCompiledModule("example", 1, "code", 42)
	enabled.RemovePluginCompiledModule("example", 999)
	output := scrapeMetrics(t, enabled)
	assert.Contains(t, output, `kumbuka_plugin_wasm_compiled_source_bytes{plugin_id="example"} 42`)
	assert.Contains(t, output, `kumbuka_wasm_compiled_modules 1`)
}
