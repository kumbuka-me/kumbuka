package markdown

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/kumbuka-me/kumbuka/pkg/plugin"
	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/parser"
	"github.com/yuin/goldmark/v2/text"
)

// MaxSourceBytes bounds one resolved UTF-8 source.
const MaxSourceBytes = 256 << 10

// maxPageSourceBytes bounds total source content expanded in one page render.
const maxPageSourceBytes = 1 << 20

// maxSourceReferences bounds the number of external reads in one page render.
const maxSourceReferences = 32

// SourceResolver reads one host-authorized source reference as raw text.
type SourceResolver func(context.Context, string) (string, error)

// SetSourceResolver sets the host source provider before the renderer is shared.
func (r *Renderer) SetSourceResolver(resolve SourceResolver) { r.sourceResolver = resolve }

// SourceAuthorizer checks the current render scope before any provider is invoked.
type SourceAuthorizer func(context.Context, string) error

// SetSourceAuthorizer configures host-wide source authorization before serving requests.
func (r *Renderer) SetSourceAuthorizer(authorize SourceAuthorizer) { r.sourceAuthorize = authorize }

// SourceReferences discovers valid source-backed fences without resolving any files.
func SourceReferences(markdown string) []string {
	if !strings.Contains(markdown, "source=") {
		return nil
	}
	source := []byte(markdown)
	var refs []string
	_ = ast.Walk(parser.New().Parse(source), func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		block, ok := node.(*ast.CodeBlock)
		if !entering || !ok {
			return ast.WalkContinue, nil
		}
		_, ref, matched, err := sourceBlockInfo(block, source)
		if matched && err == nil {
			refs = append(refs, ref)
		}
		return ast.WalkSkipChildren, nil
	})
	return refs
}

// sourceBlockInfo recognizes a language followed by exactly one quoted source attribute.
func sourceBlockInfo(block *ast.CodeBlock, source []byte) (language, reference string, matched bool, err error) {
	if block.CodeBlockKind != ast.CodeBlockKindFenced {
		return "", "", false, nil
	}
	info := strings.TrimSpace(string(block.Info.Bytes(source)))
	end := strings.IndexFunc(info, unicode.IsSpace)
	if end < 0 {
		return "", "", false, nil
	}
	language = info[:end]
	tail := strings.TrimSpace(info[end:])
	value, matched := strings.CutPrefix(tail, "source=")
	if !matched {
		return "", "", false, nil
	}
	if !strings.HasPrefix(value, `"`) || !strings.HasSuffix(value, `"`) {
		return "", "", true, errors.New("source must be double-quoted")
	}
	reference, err = strconv.Unquote(value)
	if err != nil || reference == "" || len(reference) > 2048 || !utf8.ValidString(reference) || strings.ContainsFunc(reference, unicode.IsControl) {
		return "", "", true, errors.New("invalid fenced source reference")
	}
	if strings.TrimSpace(block.Value.Str(source)) != "" {
		return "", "", true, errors.New("source-backed fence must have an empty body")
	}
	return language, reference, true, nil
}

// resolveSourceBlocks replaces parsed fence values with literal source text, never reparsed Markdown.
func resolveSourceBlocks(document ast.Node, source []byte, resolve func(string) (string, error)) error {
	if !strings.Contains(string(source), "source=") {
		return nil
	}
	return ast.Walk(document, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		block, ok := node.(*ast.CodeBlock)
		if !entering || !ok {
			return ast.WalkContinue, nil
		}
		language, reference, matched, err := sourceBlockInfo(block, source)
		if err != nil {
			return ast.WalkStop, err
		}
		if !matched {
			return ast.WalkSkipChildren, nil
		}
		if resolve == nil {
			return ast.WalkStop, errors.New("fenced source resolver is unavailable")
		}
		content, err := resolve(reference)
		if err != nil {
			return ast.WalkStop, err
		}
		block.Info = text.NewSingleLineValueFromString(language, text.NewDecoder())
		block.Value = text.NewLinesFromString(content)
		return ast.WalkSkipChildren, nil
	})
}

// resolveSource dispatches one reference through the leased plugin plan or the host provider.
func (p *renderPipeline) resolveSource(ctx plugin.Context, reference string) (string, error) {
	p.hasExternalSources = true
	if !p.allowedSourceRefs[reference] {
		return "", errors.New("source reference must be present in the original Markdown")
	}
	if p.sourceAuthorize != nil {
		if err := p.sourceAuthorize(p.context, reference); err != nil {
			return "", err
		}
	}
	p.resolvedSourceCount++
	if p.resolvedSourceCount > maxSourceReferences {
		return "", errors.New("too many fenced source blocks")
	}
	content, cached := p.resolvedSources[reference]
	if !cached {
		if len(p.resolvedSources) >= maxSourceReferences {
			return "", errors.New("too many fenced sources")
		}
		var err error
		content, err = p.readSource(ctx, reference)
		if err != nil {
			return "", err
		}
		if len(content) > MaxSourceBytes || !utf8.ValidString(content) || strings.ContainsRune(content, 0) {
			return "", errors.New("fenced source is not bounded UTF-8 text")
		}
		p.resolvedSources[reference] = content
	}
	if len(content) > maxPageSourceBytes-p.resolvedSourceBytes {
		return "", errors.New("fenced source page limit exceeded")
	}
	p.resolvedSourceBytes += len(content)
	return content, nil
}

// readSource dispatches by scheme without giving guest renderers host file access.
func (p *renderPipeline) readSource(ctx plugin.Context, reference string) (string, error) {
	scheme, target, hasScheme := strings.Cut(reference, ":")
	if hasScheme {
		if binding, ok := p.plan.SourceResolvers[scheme]; ok {
			return plugin.Guard(binding.Owner, func() (string, error) { return binding.Module.Resolve(ctx, target) })
		}
		if scheme != "file" && scheme != "attachment" {
			return "", fmt.Errorf("unsupported source scheme %q", scheme)
		}
	}
	if p.sourceResolver == nil {
		return "", errors.New("fenced source is unavailable in this host")
	}
	return p.sourceResolver(p.context, reference)
}
