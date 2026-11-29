package pluginruntime

import (
	"context"
	"log/slog"

	"github.com/kumbuka-me/kumbuka/pkg/markdown"
	"github.com/kumbuka-me/kumbuka/pkg/plugin"
	"github.com/kumbuka-me/kumbuka/pkg/plugin/wasm"
	"github.com/kumbuka-me/kumbuka/pkg/plugincap"
)

// Store combines the durable plugin lifecycle and namespaced plugin storage capabilities.
type Store interface {
	plugin.Store
	plugin.Storage
	plugincap.PublicUserSource
}

// RuntimeObserver provides invocation, guest-memory and compiled-code measurements without exposing Prometheus.
type RuntimeObserver interface {
	wasm.InvocationObserver
	wasm.MemoryObserver
	wasm.CompiledModuleObserver
}

// NewRenderer constructs the Markdown renderer and its WASM plugin runtime.
func NewRenderer(
	ctx context.Context,
	store Store,
	distribution plugin.Distribution,
	secretCodec plugin.SecretCodec,
	authorizeHTTP func(context.Context) bool,
	observer RuntimeObserver,
	logger *slog.Logger,
	version, commit string,
	useInterpreter bool,
) (*markdown.Renderer, error) {
	options := []wasm.Option{
		wasm.WithStorage(store),
		wasm.WithUserDirectory(plugincap.PublicUsers{Source: store}),
		wasm.WithSecretCodec(secretCodec),
		wasm.WithHTTPAuthorizer(authorizeHTTP),
		wasm.WithInvocationObserver(observer),
		wasm.WithMemoryObserver(observer),
		wasm.WithCompiledModuleObserver(observer),
		wasm.WithPermissions(
			// pages:write only permits packages to declare the capability. Actual
			// mutations stay request-scoped and require pages.update-content to be
			// bound by an authorized application workflow.
			"pages:write",
			"network:http",
			"network:private",
			"network:insecure-tls",
			"activity:read",
			"drafts:read",
			"settings:read",
			"settings:write",
			"storage:read",
			"storage:write",
			"users:read",
			"notifications:send",
			"artifacts:write",
		),
		wasm.WithLogger(logger),
	}
	if useInterpreter {
		options = append(options, wasm.WithInterpreter())
	}

	renderer, err := markdown.NewWithPluginStore(ctx, store, distribution, options...)
	if err != nil {
		return nil, err
	}

	renderer.PluginManager().SetSecretCodec(secretCodec)
	renderer.SetArtifactBuild(version, commit)
	return renderer, nil
}
