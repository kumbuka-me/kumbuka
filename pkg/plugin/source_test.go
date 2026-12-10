package plugin

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSourceResolverCollision(t *testing.T) {
	t.Parallel()
	registry := &Registry{}
	modules := Contributions{SourceResolvers: []SourceResolverModule{{ID: "source", Scheme: "repository", Resolve: func(Context, string) (string, error) { return "content", nil }}}}
	require.NoError(t, registry.Register(Descriptor{ID: "example.one", Name: "One"}, modules))
	require.Error(t, registry.Register(Descriptor{ID: "example.two", Name: "Two"}, modules))
	plan, release := registry.AcquireRenderPlan()
	defer release()
	require.Equal(t, "example.one", plan.SourceResolvers["repository"].Owner)
}
