package endpoint

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// navigationMoveServiceStub records administrative reorder requests.
type navigationMoveServiceStub struct {
	// navigationService embeds the unrelated reader and icon operations.
	navigationService
	// path identifies the requested page or folder.
	path string
	// direction is the requested movement or reset action.
	direction string
}

// MoveNavigationItem records the submitted navigation move.
func (s *navigationMoveServiceStub) MoveNavigationItem(_ context.Context, path, direction string) error {
	s.path, s.direction = path, direction
	return nil
}

// TestMoveAdminNavigationItem verifies that form controls send the intended path and direction.
func TestMoveAdminNavigationItem(t *testing.T) {
	t.Parallel()
	for name, direction := range map[string]string{
		"move up":     "up",
		"move down":   "down",
		"reset group": "reset",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			service := &navigationMoveServiceStub{}
			request := httptest.NewRequest(http.MethodPost, "/admin/navigation/move", strings.NewReader("path=guides%2Fbasic&direction="+direction))
			request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			response := httptest.NewRecorder()
			MoveAdminNavigationItem(service, slog.Default()).ServeHTTP(response, request)
			require.Equal(t, http.StatusSeeOther, response.Code)
			assert.Equal(t, "guides/basic", service.path)
			assert.Equal(t, direction, service.direction)
			assert.Equal(t, "/admin/navigation", response.Header().Get("Location"))
		})
	}
}
