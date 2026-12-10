package markdown

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSourceBackedFence(t *testing.T) {
	t.Parallel()
	t.Run("literal content and request-local reuse", func(t *testing.T) {
		t.Parallel()
		renderer := NewWithRegistry(nil)
		calls := 0
		fence := "```go source=\"docs/example.go\"\n```\n"
		page, err := renderer.RenderPageResolvedWithFunctions(fence+"\n"+fence, DefaultWikiLink, DefaultOptions(), Functions{SourceResolver: func(_ context.Context, ref string) (string, error) {
			calls++
			assert.Equal(t, "docs/example.go", ref)
			return "```\n<script>alert(1)</script>\n# Literal\n", nil
		}})
		require.NoError(t, err)
		assert.Equal(t, 1, calls)
		assert.Contains(t, page.HTML, "language-go")
		assert.Contains(t, page.HTML, "&lt;script&gt;")
		assert.NotContains(t, page.HTML, "<script>")
		assert.NotContains(t, page.HTML, "<h1")
		assert.True(t, page.HasExternalSources)
		assert.False(t, renderer.CanPersist(fence, nil))
	})
	t.Run("authorization precedes resolution", func(t *testing.T) {
		t.Parallel()
		renderer := NewWithRegistry(nil)
		denied := errors.New("denied")
		_, err := renderer.RenderPageResolvedWithFunctions("```go source=\"example.go\"\n```", DefaultWikiLink, DefaultOptions(), Functions{
			SourceAuthorize: func(context.Context, string) error { return denied },
			SourceResolver:  func(context.Context, string) (string, error) { t.Fatal("unauthorized resolution"); return "", nil },
		})
		require.Error(t, err)
	})
	t.Run("nonempty source fence is rejected", func(t *testing.T) {
		t.Parallel()
		_, err := NewWithRegistry(nil).Render("```go source=\"example.go\"\ninline\n```")
		require.Error(t, err)
	})
}

func TestSourceReferences(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{"docs/example.go"}, SourceReferences("> ```go source=\"docs/example.go\"\n> ```\n\n````text\n```go source=\"ignored\"\n```\n````"))
}
