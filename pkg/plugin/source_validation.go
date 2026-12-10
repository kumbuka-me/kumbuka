package plugin

import (
	"fmt"

	"github.com/kumbuka-me/sdk"
)

// validateSourceResolvers rejects invalid, reserved, or duplicate resolver schemes.
func validateSourceResolvers(modules []SourceResolverModule, entries []Entry) error {
	seen := make(map[string]bool)
	for _, entry := range entries {
		for _, module := range entry.Contributions.SourceResolvers {
			seen[module.Scheme] = true
		}
	}
	for _, module := range modules {
		if !sdk.ValidSourceScheme(module.Scheme) || !validID.MatchString(module.ID) || module.Resolve == nil || seen[module.Scheme] {
			return fmt.Errorf("invalid or duplicate source resolver scheme %q", module.Scheme)
		}
		seen[module.Scheme] = true
	}
	return nil
}
