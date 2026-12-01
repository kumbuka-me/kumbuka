package postgres

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/kumbuka-me/kumbuka/pkg/domain"
)

// NavigationItems returns every page and synthetic folder that can appear in navigation.
func (s *Store) NavigationItems(ctx context.Context) ([]domain.NavigationItem, error) {
	rows, err := s.pool.Query(ctx, `
WITH source AS (
  SELECT string_to_array(slug,'/') AS parts
  FROM pages
  WHERE deleted_at IS NULL AND slug <> ''
), paths AS (
  SELECT DISTINCT array_to_string(parts[1:depth],'/') AS path
  FROM source
  CROSS JOIN LATERAL generate_series(1,array_length(parts,1)) AS depth
)
SELECT
  paths.path,
  coalesce(p.title, regexp_replace(paths.path,'^.*/','')),
  coalesce(i.icon,''),
  p.id IS NOT NULL,
  o.position
FROM paths
LEFT JOIN pages p ON p.slug=paths.path AND p.deleted_at IS NULL
LEFT JOIN navigation_icons i ON i.path=paths.path
LEFT JOIN navigation_order o ON o.path=paths.path
ORDER BY paths.path`)
	if err != nil {
		return nil, err
	}

	defer rows.Close()

	var items []domain.NavigationItem

	for rows.Next() {
		var item domain.NavigationItem
		if err := rows.Scan(&item.Path, &item.Title, &item.Icon, &item.Page, &item.Order); err != nil {
			return nil, err
		}

		items = append(items, item)
	}

	return items, rows.Err()
}

// NavigationIcons returns icons keyed by their complete navigation paths.
func (s *Store) NavigationIcons(ctx context.Context) (map[string]string, error) {
	rows, err := s.pool.Query(ctx, `
SELECT path,icon
FROM navigation_icons
WHERE icon <> ''`)
	if err != nil {
		return nil, err
	}

	defer rows.Close()

	icons := make(map[string]string)

	for rows.Next() {
		var path, icon string
		if err := rows.Scan(&path, &icon); err != nil {
			return nil, err
		}

		icons[path] = icon
	}

	return icons, rows.Err()
}

// SetNavigationIcon stores or clears the icon assigned to any navigation path.
func (s *Store) SetNavigationIcon(ctx context.Context, path, icon string) error {
	path = strings.Trim(strings.TrimSpace(path), "/")
	icon = strings.TrimSpace(icon)
	if path == "" {
		return domain.ErrNotFound
	}
	if icon == "" {
		_, err := s.pool.Exec(ctx, `
DELETE FROM navigation_icons
WHERE path=$1`, path)
		return err
	}

	_, err := s.pool.Exec(ctx, `
INSERT INTO navigation_icons(path,icon)
VALUES($1,$2)
ON CONFLICT(path) DO UPDATE SET icon=EXCLUDED.icon`, path, icon)

	return err
}

// NavigationOrder returns explicit sibling positions keyed by full navigation path.
func (s *Store) NavigationOrder(ctx context.Context) (map[string]int, error) {
	rows, err := s.pool.Query(ctx, `SELECT path,position FROM navigation_order`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[string]int)
	for rows.Next() {
		var path string
		var position int
		if err := rows.Scan(&path, &position); err != nil {
			return nil, err
		}
		result[path] = position
	}
	return result, rows.Err()
}

// ReorderNavigation atomically replaces the positions for a complete sibling group.
// A nil order clears the group's explicit positions and restores default sorting.
func (s *Store) ReorderNavigation(ctx context.Context, parent string, order []string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Serialize concurrent reorder requests for this sibling group.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(674, hashtext($1))`, parent); err != nil {
		return err
	}

	current, err := navigationSiblingPaths(ctx, tx, parent)
	if err != nil {
		return err
	}
	if order != nil && !sameNavigationSiblings(current, order) {
		return domain.NewValidationError("order", "Navigation has changed; reload and try again.")
	}
	if err := saveNavigationOrder(ctx, tx, current, order); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// navigationSiblingPaths returns all actual and synthetic direct children of a parent folder.
func navigationSiblingPaths(ctx context.Context, tx pgx.Tx, parent string) (map[string]bool, error) {
	rows, err := tx.Query(ctx, `
WITH source AS (
  SELECT string_to_array(slug, '/') AS parts
  FROM pages
  WHERE deleted_at IS NULL AND slug <> ''
), paths AS (
  SELECT DISTINCT array_to_string(parts[1:depth], '/') AS path
  FROM source
  CROSS JOIN LATERAL generate_series(1, array_length(parts, 1)) AS depth
)
SELECT path FROM paths
WHERE ($1 = '' AND strpos(path, '/') = 0)
   OR ($1 <> '' AND starts_with(path, $1 || '/') AND strpos(substr(path, length($1) + 2), '/') = 0)`, parent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	current := make(map[string]bool)
	for rows.Next() {
		var route string
		if err := rows.Scan(&route); err != nil {
			return nil, err
		}
		current[route] = true
	}
	return current, rows.Err()
}

// saveNavigationOrder replaces persisted positions while preserving all sibling paths.
func saveNavigationOrder(ctx context.Context, tx pgx.Tx, current map[string]bool, order []string) error {
	paths := make([]string, 0, len(current))
	for route := range current {
		paths = append(paths, route)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM navigation_order WHERE path = ANY($1::text[])`, paths); err != nil {
		return err
	}
	if len(order) == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, `
INSERT INTO navigation_order(path, position)
SELECT route, (ordinality - 1)::int
FROM unnest($1::text[]) WITH ORDINALITY AS entries(route, ordinality)
WHERE true
ON CONFLICT(path) DO UPDATE SET position = EXCLUDED.position`, order)
	return err
}

// sameNavigationSiblings reports whether the proposed order is a permutation of the current sibling set.
func sameNavigationSiblings(current map[string]bool, order []string) bool {
	if len(current) != len(order) {
		return false
	}
	seen := make(map[string]bool, len(order))
	for _, route := range order {
		if !current[route] || seen[route] {
			return false
		}
		seen[route] = true
	}
	return true
}
