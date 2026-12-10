package plugin

// SourceResolverBinding attributes a resolver to its owning plugin.
type SourceResolverBinding struct {
	// Owner identifies the plugin.
	Owner string
	// Module is the registered resolver.
	Module SourceResolverModule
}

// SourceResolverModule provides raw text for one registered source scheme.
type SourceResolverModule struct {
	// ID identifies the manifest module.
	ID string
	// Scheme identifies the source scheme without its colon.
	Scheme string
	// Resolve reads one source through the plugin's existing permissions.
	Resolve func(Context, string) (string, error)
}
