package postgres

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestReorderNavigationAtomicallyUpdatesSiblings verifies ordered, rejected, and reset operations.
func TestReorderNavigationAtomicallyUpdatesSiblings(t *testing.T) {
	ctx := context.Background()
	database, err := Open(ctx, integrationDatabase(t), slog.New(slog.NewTextHandler(io.Discard, nil)))
	require.NoError(t, err)
	t.Cleanup(database.Close)
	user, err := database.EnsureAdministrator(ctx, "navigation-reorder", "", "Navigation Reorder")
	require.NoError(t, err)

	insertMoveTestPage(t, ctx, database, "docs/first", user.ID)
	insertMoveTestPage(t, ctx, database, "docs/second/nested", user.ID)
	insertMoveTestPage(t, ctx, database, "docs/third", user.ID)
	insertMoveTestPage(t, ctx, database, "outside", user.ID)

	order := []string{"docs/third", "docs/first", "docs/second"}
	require.NoError(t, database.ReorderNavigation(ctx, "docs", order))
	positions, err := database.NavigationOrder(ctx)
	require.NoError(t, err)
	assert.Equal(t, 0, positions["docs/third"])
	assert.Equal(t, 1, positions["docs/first"])
	assert.Equal(t, 2, positions["docs/second"])
	assert.NotContains(t, positions, "outside")

	// Invalid or stale sibling lists must leave the previous positions intact.
	require.Error(t, database.ReorderNavigation(ctx, "docs", []string{"docs/first", "docs/first", "docs/third"}))
	unchanged, err := database.NavigationOrder(ctx)
	require.NoError(t, err)
	assert.Equal(t, positions, unchanged)

	require.NoError(t, database.ReorderNavigation(ctx, "docs", nil))
	cleared, err := database.NavigationOrder(ctx)
	require.NoError(t, err)
	assert.NotContains(t, cleared, "docs/first")
	assert.NotContains(t, cleared, "docs/second")
	assert.NotContains(t, cleared, "docs/third")
}

// TestSameNavigationSiblings verifies that every current sibling must appear exactly once.
func TestSameNavigationSiblings(t *testing.T) {
	t.Parallel()
	current := map[string]bool{"alpha": true, "beta": true}
	assert.True(t, sameNavigationSiblings(current, []string{"beta", "alpha"}))
	assert.False(t, sameNavigationSiblings(current, []string{"beta", "beta"}))
	assert.False(t, sameNavigationSiblings(current, []string{"alpha"}))
	assert.False(t, sameNavigationSiblings(current, []string{"alpha", "gamma"}))
}
