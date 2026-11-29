package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestManagementMetricsDisabled(t *testing.T) {
	t.Parallel()

	response := httptest.NewRecorder()
	newManagement(Config{}).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	assert.Equal(t, http.StatusNotFound, response.Code)
}

func TestManagementRejectsUnsupportedMethods(t *testing.T) {
	t.Parallel()

	response := httptest.NewRecorder()
	newManagement(Config{}).ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/healthz", nil))

	assert.Equal(t, http.StatusMethodNotAllowed, response.Code)
	assert.Equal(t, "GET, HEAD", response.Header().Get("Allow"))
}

func TestManagementHeapProfileDisabledByDefault(t *testing.T) {
	t.Parallel()
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/debug/pprof/heap", nil)
	request.RemoteAddr = "127.0.0.1:12345"
	newManagement(Config{}).ServeHTTP(response, request)
	assert.Equal(t, http.StatusNotFound, response.Code)
}

func TestManagementHeapProfileLocalAccess(t *testing.T) {
	t.Run("IPv4 loopback", func(t *testing.T) {
		t.Parallel()
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/debug/pprof/heap", nil)
		request.RemoteAddr = "127.0.0.1:12345"
		newManagement(Config{InfrastructureConfig: InfrastructureConfig{EnableHeapProfiling: true}}).ServeHTTP(response, request)
		require.Equal(t, http.StatusOK, response.Code)
		assert.Equal(t, "no-store", response.Header().Get("Cache-Control"))
		assert.NotEmpty(t, response.Body.Bytes())
	})

	t.Run("IPv6 loopback", func(t *testing.T) {
		t.Parallel()
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/debug/pprof/heap", nil)
		request.RemoteAddr = "[::1]:12345"
		newManagement(Config{InfrastructureConfig: InfrastructureConfig{EnableHeapProfiling: true}}).ServeHTTP(response, request)
		require.Equal(t, http.StatusOK, response.Code)
		assert.Equal(t, "no-store", response.Header().Get("Cache-Control"))
		assert.NotEmpty(t, response.Body.Bytes())
	})

	t.Run("metrics can be disabled", func(t *testing.T) {
		t.Parallel()
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/debug/pprof/heap", nil)
		request.RemoteAddr = "127.0.0.1:12345"
		newManagement(Config{InfrastructureConfig: InfrastructureConfig{EnableHeapProfiling: true, MetricsEnabled: false}}).ServeHTTP(response, request)
		assert.Equal(t, http.StatusOK, response.Code)
	})
}

func TestManagementHeapProfileRejectsRemoteAccess(t *testing.T) {
	t.Parallel()
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/debug/pprof/heap", nil)
	request.RemoteAddr = "192.0.2.1:12345"
	request.Header.Set("X-Forwarded-For", "127.0.0.1")
	newManagement(Config{InfrastructureConfig: InfrastructureConfig{EnableHeapProfiling: true}}).ServeHTTP(response, request)
	assert.Equal(t, http.StatusForbidden, response.Code)
}

func TestManagementHeapProfileRejectsMissingRemoteAddress(t *testing.T) {
	t.Parallel()
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/debug/pprof/heap", nil)
	request.RemoteAddr = ""
	newManagement(Config{InfrastructureConfig: InfrastructureConfig{EnableHeapProfiling: true}}).ServeHTTP(response, request)
	assert.Equal(t, http.StatusForbidden, response.Code)
}

func TestManagementOnlyExposesHeapProfile(t *testing.T) {
	t.Parallel()
	config := Config{InfrastructureConfig: InfrastructureConfig{EnableHeapProfiling: true}}
	for _, path := range []string{"/debug/pprof/", "/debug/pprof/goroutine", "/debug/pprof/profile"} {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.RemoteAddr = "127.0.0.1:12345"
		newManagement(config).ServeHTTP(response, request)
		assert.Equal(t, http.StatusNotFound, response.Code, path)
	}
}
