package navigation

import (
	"context"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/kumbuka-me/kumbuka/pkg/domain"
	navtree "github.com/kumbuka-me/kumbuka/pkg/navigation"
)

// navigationRepository contains navigation tree and icon operations.
type navigationRepository interface {
	NavigationPages(context.Context) ([]domain.Page, error)
	NavigationItems(context.Context) ([]domain.NavigationItem, error)
	NavigationIcons(context.Context) (map[string]string, error)
	NavigationOrder(context.Context) (map[string]int, error)
	ReorderNavigation(context.Context, string, []string) error
	SetNavigationIcon(context.Context, string, string) error
}

// pageFilter removes pages the actor may not view.
type pageFilter interface {
	FilterPages(context.Context, domain.User, []domain.Page) ([]domain.Page, error)
}

type iconValidator interface {
	IsIcon(string) bool
}

// Navigation exposes navigation tree and icon use cases.
type Navigation struct {
	// repository provides the persistence operations required by navigation.
	repository navigationRepository
	// access filters navigation collections for the current actor.
	access pageFilter
	// iconValidator validates navigation icons against the active catalog.
	iconValidator iconValidator

	// iconsMu protects icons and iconsLoaded.
	iconsMu sync.RWMutex
	// icons caches navigation icons by normalized page path.
	icons map[string]string
	// iconsLoaded distinguishes an empty loaded cache from an unloaded cache.
	iconsLoaded bool
}

// NewNavigation constructs the navigation service.
func NewNavigation(repository navigationRepository, access pageFilter) *Navigation {
	return &Navigation{repository: repository, access: access}
}

// WithIconValidator uses the active icon capability for navigation validation.
func (s *Navigation) WithIconValidator(validator iconValidator) *Navigation {
	s.iconValidator = validator
	return s
}

// NavigationPages returns the page projection needed to build navigation.
func (s *Navigation) NavigationPages(ctx context.Context) ([]domain.Page, error) {
	return s.repository.NavigationPages(ctx)
}

// VisiblePages returns only navigation pages visible to the actor.
func (s *Navigation) VisiblePages(ctx context.Context, actor domain.User) ([]domain.Page, error) {
	pages, err := s.NavigationPages(ctx)
	if err != nil {
		return nil, err
	}
	return s.access.FilterPages(ctx, actor, pages)
}

// NavigationItems returns navigation entries in the same order users see in the sidebar.
func (s *Navigation) NavigationItems(ctx context.Context) ([]domain.NavigationItem, error) {
	items, err := s.repository.NavigationItems(ctx)
	if err != nil {
		return nil, err
	}
	return orderNavigationItems(items), nil
}

// orderNavigationItems arranges administrative entries using the shared navigation tree.
func orderNavigationItems(items []domain.NavigationItem) []domain.NavigationItem {
	if len(items) == 0 {
		return items
	}

	byPath := make(map[string]domain.NavigationItem, len(items))
	pages := make([]navtree.Page, 0, len(items))
	positions := make(map[string]int)
	for _, item := range items {
		byPath[item.Path] = item
		if item.Page {
			pages = append(pages, navtree.Page{Slug: item.Path, Title: item.Title})
		}
		if item.Order != nil {
			positions[item.Path] = *item.Order
		}
	}

	ordered := make([]domain.NavigationItem, 0, len(items))
	var appendNodes func([]navtree.Node)
	appendNodes = func(nodes []navtree.Node) {
		for _, node := range nodes {
			if item, ok := byPath[node.Slug]; ok {
				ordered = append(ordered, item)
			}
			appendNodes(node.Children)
		}
	}
	appendNodes(navtree.Build(pages, navtree.Options{Order: positions}))
	return ordered
}

// NavigationIcons returns configured icons keyed by navigation path. The icon set changes only through the navigation administration workflow, so cache it after the first load instead of querying the database for every page view.
func (s *Navigation) NavigationIcons(ctx context.Context) (map[string]string, error) {
	s.iconsMu.RLock()
	if s.iconsLoaded {
		icons := maps.Clone(s.icons)
		s.iconsMu.RUnlock()
		return icons, nil
	}
	s.iconsMu.RUnlock()

	// Serialize the first load so concurrent page requests do not all issue the
	// same database query while the cache is still cold.
	s.iconsMu.Lock()
	defer s.iconsMu.Unlock()

	if s.iconsLoaded {
		return maps.Clone(s.icons), nil
	}

	icons, err := s.repository.NavigationIcons(ctx)
	if err != nil {
		return nil, err
	}

	s.icons = maps.Clone(icons)
	if s.icons == nil {
		s.icons = make(map[string]string)
	}
	s.iconsLoaded = true
	return maps.Clone(s.icons), nil
}

// InvalidateIcons discards cached navigation icons after another workflow changes their persisted state.
func (s *Navigation) InvalidateIcons() {
	s.iconsMu.Lock()
	defer s.iconsMu.Unlock()

	s.icons = nil
	s.iconsLoaded = false
}

// SetNavigationIcon sets or clears the icon for a navigation path.
func (s *Navigation) SetNavigationIcon(ctx context.Context, path, icon string) error {
	path = strings.Trim(strings.TrimSpace(path), "/")
	icon = strings.TrimSpace(icon)
	if path == "" {
		return domain.NewValidationError("path", "Choose a navigation path.")
	}
	if icon != "" && (s.iconValidator == nil || !s.iconValidator.IsIcon(icon)) {
		return domain.NewValidationError("icon", "Choose an icon from the available icon catalog.")
	}
	if err := s.repository.SetNavigationIcon(ctx, path, icon); err != nil {
		return err
	}

	// Keep an already-loaded cache coherent with successful admin writes. A
	// cold cache remains cold and will load the complete set on first use.
	s.iconsMu.Lock()
	if s.iconsLoaded {
		if icon == "" {
			delete(s.icons, path)
		} else {
			s.icons[path] = icon
		}
	}
	s.iconsMu.Unlock()

	return nil
}

// NavigationOrder reads shared ordering without caching so moves and administrator writes take effect immediately.
func (s *Navigation) NavigationOrder(ctx context.Context) (map[string]int, error) {
	return s.repository.NavigationOrder(ctx)
}

// MoveNavigationItem moves a page or folder within its sibling group, or resets that group.
func (s *Navigation) MoveNavigationItem(ctx context.Context, route, direction string) error {
	if direction != "up" && direction != "down" && direction != "reset" {
		return domain.NewValidationError("direction", "Choose up, down, or reset.")
	}

	items, err := s.NavigationItems(ctx)
	if err != nil {
		return err
	}

	parent := navigationParent(route)
	siblings := make([]string, 0)
	for _, item := range items {
		if navigationParent(item.Path) == parent {
			siblings = append(siblings, item.Path)
		}
	}

	index := slices.Index(siblings, route)
	if index < 0 {
		return domain.ErrNotFound
	}
	if direction == "reset" {
		return s.repository.ReorderNavigation(ctx, parent, nil)
	}

	target := index - 1
	if direction == "down" {
		target = index + 1
	}
	if target < 0 || target >= len(siblings) {
		return nil
	}
	siblings[index], siblings[target] = siblings[target], siblings[index]
	return s.repository.ReorderNavigation(ctx, parent, siblings)
}

// navigationParent returns the complete path of the containing folder, or empty for root entries.
func navigationParent(route string) string {
	index := strings.LastIndexByte(route, '/')
	if index < 0 {
		return ""
	}
	return route[:index]
}
