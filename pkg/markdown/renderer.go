package markdown

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/kumbuka-me/kumbuka/pkg/icons"
	"github.com/kumbuka-me/kumbuka/pkg/mention"
	"github.com/kumbuka-me/kumbuka/pkg/plugin"
	"github.com/kumbuka-me/kumbuka/pkg/pluginusage"
	"github.com/kumbuka-me/kumbuka/pkg/renderprofile"
	pluginmarkdown "github.com/kumbuka-me/sdk/markdown"
	"github.com/microcosm-cc/bluemonday"
	"github.com/yuin/goldmark/v2/parser"
	goldhtml "github.com/yuin/goldmark/v2/renderer/html"
	"github.com/yuin/goldmark/v2/util"
	xhtml "golang.org/x/net/html"
)

// Renderer converts Kumbuka Markdown into sanitized HTML.
type Renderer struct {
	// sourceResolver is the host-owned default source resolver, set before serving requests.
	sourceResolver SourceResolver
	// sourceAuthorize checks access before any source provider is invoked.
	sourceAuthorize SourceAuthorizer
	// sanitizer removes unsafe HTML from rendered output.
	sanitizer *bluemonday.Policy
	// registry stores the registry value used by renderer.
	registry *plugin.Registry
	// manager stores the manager value used by renderer.
	manager *plugin.Manager
	// artifactBuild stores the artifact build value used by renderer.
	artifactBuild string
	// iconCatalog stores the icon catalog value used by renderer.
	iconCatalog *icons.Catalog
}

// Heading describes one rendered Markdown heading used in a page table of contents.
type Heading struct {
	// Level is the HTML heading level from 1 through 6.
	Level int
	// ID is the rendered heading anchor identifier.
	ID string
	// Title is the plain-text heading label.
	Title string
}

// RenderedPage contains sanitized page HTML and its extracted heading structure.
type RenderedPage struct {
	// HasExternalSources prevents persistence of request-local resolved content.
	HasExternalSources bool
	// HTML is the sanitized rendered Markdown.
	HTML string
	// Contents contains headings in document order.
	Contents []Heading
	// Inspectors contains plugin-owned reading-page metadata for substitutions used by this page.
	Inspectors []plugin.Inspector
	// ExportFields contains plugin-owned request-local export controls used by this page.
	ExportFields []plugin.ExportField
}

// Functions supplies request-local plugin capabilities and export data. Bindings cannot activate an unregistered macro.
type Functions struct {
	// SourceResolver reads host-owned sources for this render.
	SourceResolver SourceResolver
	// SourceAuthorize checks request-local authorization for all source schemes.
	SourceAuthorize SourceAuthorizer
	// Locale is the canonical interface locale selected for this render.
	Locale string
	// Capabilities maps keys to capabilities values used by functions.
	Capabilities map[string]plugin.Capability
	// Context stores the context value used by functions.
	Context context.Context
	// Macros maps keys to macros values used by functions.
	Macros map[string]plugin.MacroRenderer
	// ExportParameters maps keys to export parameters values used by functions.
	ExportParameters map[string]map[string]map[string]string
	// PluginUsage is derived persisted metadata for saved pages. Nil requests transient analysis.
	PluginUsage *pluginusage.Index
	// DeferMacro selects slow macro modules whose expansion should happen after
	// the initial page response. It is used only by the interactive page view;
	// exports and previews continue to render complete documents synchronously.
	DeferMacro func(pluginID, moduleID string) bool
	// DeferredVersion identifies the exact saved page revision represented by
	// deferred macro placeholders.
	DeferredVersion string
}

// Close releases the attached plugin manager, if any. Renderers created with NewWithRegistry alone do not own plugin runtime resources.
func (r *Renderer) Close(ctx context.Context) error {
	if r.manager != nil {
		return r.manager.Close(ctx)
	}
	return nil
}

// NewWithRegistry uses an application-owned registry for every render path. An empty registry enables only the remaining core Markdown features.
func NewWithRegistry(registry *plugin.Registry) *Renderer {
	if registry == nil {
		registry = &plugin.Registry{}
	}

	return &Renderer{sanitizer: newSanitizer(), registry: registry, iconCatalog: icons.Builtin()}
}

// NewWithManager attaches a plugin manager to a renderer so lifecycle metadata and browser assets remain available through PluginManager. Closing the renderer closes the manager.
func NewWithManager(registry *plugin.Registry, manager *plugin.Manager) *Renderer {
	renderer := NewWithRegistry(registry)
	renderer.manager = manager
	renderer.iconCatalog = icons.NewCatalog(manager)
	return renderer
}

// IconCatalog returns the icon catalog bound to this renderer plugin lifecycle.
func (r *Renderer) IconCatalog() *icons.Catalog { return r.iconCatalog }

// markdownEngine couples the independently configured Goldmark v2 parser and HTML renderer.
type markdownEngine struct {
	// parser builds the Markdown AST for one conversion.
	parser parser.Parser
	// renderer converts the parsed AST into HTML.
	renderer goldhtml.Renderer
}

// Convert parses source and renders the resulting AST to output.
func (e markdownEngine) Convert(source []byte, output io.Writer, resolve func(string) (string, error)) error {
	document := e.parser.Parse(source)
	if err := resolveSourceBlocks(document, source, resolve); err != nil {
		return err
	}
	return e.renderer.Render(output, source, document)
}

// engine constructs a Goldmark renderer from administrator-controlled options.
func engine(contributed []plugin.MarkdownComponents, annotationRanges []annotationRange, mentionRanges []mention.Range, routePrefix string) markdownEngine {
	parserExtensions := make([]parser.Extension, 0, len(contributed))
	rendererExtensions := make([]goldhtml.Extension, 0, len(contributed)+2)
	for _, components := range contributed {
		if components.Parser != nil {
			parserExtensions = append(parserExtensions, components.Parser)
		}
		if components.HTMLRenderer != nil {
			rendererExtensions = append(rendererExtensions, components.HTMLRenderer)
		}
	}
	rendererExtensions = append(rendererExtensions, mentionHTMLRendererExtension{}, annotationHTMLRendererExtension{ranges: annotationRanges})

	return markdownEngine{
		parser: parser.New(
			parser.WithAutoHeadingID(),
			parser.WithExtensions(parserExtensions...),
			parser.WithASTTransformers(
				util.Prioritized[parser.ASTTransformer](imageWidthTransformer{}, 100),
				util.Prioritized[parser.ASTTransformer](routeURLTransformer{prefix: routePrefix}, 110),
				util.Prioritized[parser.ASTTransformer](mentionTransformer{ranges: mentionRanges}, 200),
				util.Prioritized[parser.ASTTransformer](annotationTransformer{ranges: annotationRanges}, 210),
			),
		),
		renderer: goldhtml.New(
			goldhtml.WithUnsafe(),
			goldhtml.WithExtensions(rendererExtensions...),
		),
	}
}

// Links extracts unique canonical wiki-link targets from Markdown source.
func Links(source string) []string {
	seen := make(map[string]bool)
	var links []string

	walkWikiLinks(source, func(target, _ string) {
		pageTarget, _ := SplitHeadingTarget(target)
		slug := Slug(pageTarget)
		if slug == "" || seen[slug] {
			return
		}

		seen[slug] = true
		links = append(links, slug)
	})
	return links
}

// Render converts Markdown into sanitized HTML using default rendering options.
func (r *Renderer) Render(source string) (string, error) {
	return r.RenderResolvedWithOptions(source, DefaultWikiLink, DefaultOptions())
}

// RenderResolved converts Markdown into sanitized HTML using default rendering options and a custom wiki-link resolver.
func (r *Renderer) RenderResolved(
	source string,
	resolve func(string) string,
) (string, error) {
	return r.RenderResolvedWithOptions(source, resolve, DefaultOptions())
}

// RenderResolvedWithOptions converts Markdown using administrator-controlled rendering options.
func (r *Renderer) RenderResolvedWithOptions(
	source string,
	resolve func(string) string,
	options Options,
) (string, error) {
	rendered, err := r.RenderPageResolvedWithOptions(
		source,
		resolve,
		options,
	)
	if err != nil {
		return "", err
	}

	return rendered.HTML, nil
}

// RenderPageResolved renders Markdown using default options and returns both HTML and page contents.
func (r *Renderer) RenderPageResolved(
	source string,
	resolve func(string) string,
) (RenderedPage, error) {
	return r.RenderPageResolvedWithOptions(
		source,
		resolve,
		DefaultOptions(),
	)
}

// RenderPageResolvedWithOptions renders Markdown and returns both sanitized HTML and page contents.
func (r *Renderer) RenderPageResolvedWithOptions(
	source string,
	resolve func(string) string,
	options Options,
) (RenderedPage, error) {
	return r.RenderPageResolvedWithFunctions(
		source,
		resolve,
		options,
		Functions{},
	)
}

// RenderPageResolvedWithFunctions renders Markdown and expands trusted dynamic page functions.
func (r *Renderer) RenderPageResolvedWithFunctions(
	source string,
	resolve func(string) string,
	options Options,
	functions Functions,
) (rendered RenderedPage, err error) {
	execution := functions.Context
	if execution == nil {
		execution = context.Background()
	}
	execution, cancel := context.WithTimeout(execution, 30*time.Second)
	defer cancel()

	trace := renderprofile.FromContext(execution)
	functions.Context = execution
	if functions.SourceResolver == nil {
		functions.SourceResolver = r.sourceResolver
	}
	if functions.SourceAuthorize == nil {
		functions.SourceAuthorize = r.sourceAuthorize
	}

	stop := trace.Measure("render_plan_acquire")
	plan, release := r.registry.AcquireRenderPlan()
	stop()
	defer release()

	stop = trace.Measure("pipeline_setup")
	options.pipeline = newRenderPipeline(plan, r.pluginFeatures(), functions, source, r.iconCatalog)
	stop()

	stop = trace.Measure("content_preprocess")
	prepared, err := options.pipeline.prepareContent(source, r.moduleContext(resolve, options))
	stop()
	if err != nil {
		return RenderedPage{}, err
	}
	source = prepared.Markdown
	options.pipeline.setUsageSource(source)
	options.pipeline.opaqueReplacements = len(prepared.Replacements) != 0
	options.annotations = prepared.Replacements

	if len(prepared.Replacements) != 0 {
		stop = trace.Measure("render_with_annotations")
		rendered, err = r.renderPageWithAnnotations(source, resolve, options)
		stop()
	} else {
		stop = trace.Measure("render_page")
		rendered, err = r.renderPage(source, resolve, options)
		stop()
	}
	if err != nil {
		return RenderedPage{}, err
	}
	rendered.HasExternalSources = options.pipeline.hasExternalSources
	rendered.Inspectors = prepared.Inspectors
	rendered.ExportFields = prepared.ExportFields
	return rendered, nil
}

// renderPageWithAnnotations restores plugin substitutions and adds safe origin wrappers when semantics stay unchanged.
func (r *Renderer) renderPageWithAnnotations(
	source string,
	resolve func(string) string,
	options Options,
) (RenderedPage, error) {
	stop := options.pipeline.trace.Measure("annotation_resolve_plain")
	plain, _ := resolvePluginReplacements(source, options.annotations)
	stop()
	plainOptions := options
	plainOptions.annotations = nil
	stop = options.pipeline.trace.Measure("annotation_plain_render")
	normal, err := r.renderPage(plain, resolve, plainOptions)
	stop()
	if err != nil {
		return RenderedPage{}, err
	}
	stop = options.pipeline.trace.Measure("annotation_wrapped_render")
	annotated, err := r.renderPage(source, resolve, options)
	stop()
	if err != nil {
		return normal, nil
	}
	if equivalentAnnotationHTML(annotated.HTML, normal.HTML) {
		normal.HTML = annotated.HTML
	}
	return normal, nil
}

// renderPage renders one Markdown page with optional dynamic functions and heading extraction.
func (r *Renderer) renderPage(
	source string,
	resolve func(string) string,
	options Options,
) (RenderedPage, error) {
	pagePlan := options.pipeline.pagePlanForSource(source)
	stop := options.pipeline.trace.Measure("macro_preprocess")
	source, invocations, err := options.pipeline.preprocessMacros(source, r.moduleContext(resolve, options), pagePlan)
	stop()
	if err != nil {
		return RenderedPage{}, err
	}
	stop = options.pipeline.trace.Measure("markdown_render")
	raw, renderPlan, err := r.renderRawResolved(source, resolve, options)
	stop()
	if err != nil {
		return RenderedPage{}, err
	}
	// Preserve the established contents list: generated macro headings are not
	// part of the source page's navigation. Sanitize the document once before
	// extracting all headings; per-heading sanitization scales poorly.
	stop = options.pipeline.trace.Measure("heading_sanitize")
	headingHTML := r.sanitizer.Sanitize(raw)
	stop()
	stop = options.pipeline.trace.Measure("heading_extract")
	contents := extractHeadings(headingHTML)
	stop()
	stop = options.pipeline.trace.Measure("macro_expand")
	raw, err = options.pipeline.expandMacros(raw, invocations, r.moduleContext(resolve, options))
	stop()
	if err != nil {
		return RenderedPage{}, err
	}
	stop = options.pipeline.trace.Measure("postprocess")
	raw, err = options.pipeline.postprocess(
		raw,
		r.moduleContext(resolve, options),
		renderPlan,
		len(invocations) != 0 || options.pipeline.opaqueReplacements,
	)
	stop()
	if err != nil {
		return RenderedPage{}, err
	}
	stop = options.pipeline.trace.Measure("final_sanitize")
	html := r.sanitizer.Sanitize(raw)
	stop()
	return RenderedPage{HTML: html, Contents: contents}, nil
}

// renderRawResolved renders Markdown extensions into unsanitized HTML for recursive block rendering.
func (r *Renderer) renderRawResolved(
	source string,
	resolve func(string) string,
	options Options,
) (string, pageRenderPlan, error) {
	if err := options.pipeline.context.Err(); err != nil {
		return "", pageRenderPlan{}, err
	}
	if options.depth >= 64 {
		return "", pageRenderPlan{}, errors.New("markdown nesting limit exceeded")
	}
	options.depth++

	ctx := r.moduleContext(resolve, options)
	pagePlan := options.pipeline.pagePlanForSource(source)
	var err error
	stop := options.pipeline.trace.Measure("markdown_preprocess")
	source, pagePlan, err = options.pipeline.preprocess(source, ctx, pagePlan)
	stop()
	if err != nil {
		return "", pageRenderPlan{}, err
	}

	if options.WikiLinks {
		stop = options.pipeline.trace.Measure("wiki_links")
		source = rewriteWikiLinks(source, resolve)
		stop()
	}

	stop = options.pipeline.trace.Measure("replacement_resolve")
	source, annotationRanges := resolvePluginReplacements(source, options.annotations)
	stop()

	var output strings.Builder
	output.Grow(len(source))

	stop = options.pipeline.trace.Measure("extensions")
	extensions, err := options.pipeline.extensions(ctx, pagePlan, options.pipeline.opaqueReplacements)
	stop()
	if err != nil {
		return "", pageRenderPlan{}, err
	}
	// Conversion invokes contributed parsers, transformers, and node renderers.
	stop = options.pipeline.trace.Measure("goldmark")
	_, err = plugin.Guard("Markdown conversion", func() (struct{}, error) {
		return struct{}{}, engine(extensions, annotationRanges, mention.Ranges(source), options.RoutePrefix).Convert([]byte(source), &output, func(reference string) (string, error) {
			return options.pipeline.resolveSource(ctx, reference)
		})
	})
	stop()
	if err != nil {
		return "", pageRenderPlan{}, err
	}

	raw := output.String()

	return raw, pagePlan, nil
}

// fenceDelimiter returns the Markdown fence marker when a line starts a fenced code block.
func fenceDelimiter(line string) string { return pluginmarkdown.Fence(line) }

// walkWikiLinks visits wiki links outside fenced code blocks in source order.
func walkWikiLinks(
	source string,
	visit func(target, label string),
) {
	fence := ""

	for line := range strings.SplitSeq(source, "\n") {
		marker := fenceDelimiter(line)

		if fence != "" {
			if pluginmarkdown.Closes(line, fence) {
				fence = ""
			}

			continue
		}

		if marker != "" {
			fence = marker
			continue
		}

		walkWikiLinksLine(line, visit)
	}
}

// walkWikiLinksLine visits syntactically valid wiki links in one Markdown line.
func walkWikiLinksLine(
	line string,
	visit func(target, label string),
) {
	for offset := 0; offset < len(line); {
		match, found := nextWikiLink(line, offset)
		if !found {
			return
		}
		offset = match.end
		if match.valid {
			visit(match.target, match.label)
		}
	}
}

// wikiLinkMatch contains one complete, unescaped wiki-link token and its parsed destination.
type wikiLinkMatch struct {
	// start is the byte offset of the opening delimiter.
	start int
	// end is the byte offset immediately after the closing delimiter.
	end int
	// target is the requested page and optional heading.
	target string
	// label is the human-readable link text.
	label string
	// valid reports whether the link contains a non-empty target.
	valid bool
}

// nextWikiLink returns the next complete, unescaped wiki-link token at or after offset.
func nextWikiLink(line string, offset int) (wikiLinkMatch, bool) {
	for offset < len(line) {
		relativeStart := strings.Index(line[offset:], "[[")
		if relativeStart < 0 {
			return wikiLinkMatch{}, false
		}
		start := offset + relativeStart
		if start > 0 && line[start-1] == '\\' {
			offset = start + len("[[")
			continue
		}

		relativeClose := strings.Index(line[start+len("[["):], "]]")
		if relativeClose < 0 {
			return wikiLinkMatch{}, false
		}
		close := start + len("[[") + relativeClose
		target, label, valid := parseWikiLink(line[start+len("[[") : close])
		return wikiLinkMatch{
			start:  start,
			end:    close + len("]]"),
			target: target,
			label:  label,
			valid:  valid,
		}, true
	}
	return wikiLinkMatch{}, false
}

// parseWikiLink splits a wiki-link body into target and optional label.
func parseWikiLink(
	value string,
) (target string, label string, ok bool) {
	target, label, hasLabel := strings.Cut(value, "|")
	target = strings.TrimSpace(target)

	if target == "" {
		return "", "", false
	}

	label = strings.TrimSpace(label)

	if !hasLabel || label == "" {
		label = target
	}

	return target, label, true
}

// SplitHeadingTarget separates a wiki page target from an optional heading fragment.
func SplitHeadingTarget(target string) (page string, heading string) {
	page, heading, _ = strings.Cut(strings.TrimSpace(target), "#")
	return strings.TrimSpace(page), strings.TrimSpace(heading)
}

// HeadingID converts a human-readable heading reference into Kumbuka's heading anchor form.
func HeadingID(value string) string {
	return Slug(strings.ReplaceAll(value, "/", " "))
}

// DefaultWikiLink returns the legacy slug route used for unresolved wiki links.
func DefaultWikiLink(target string) string { return "/pages/" + Slug(target) }

// rewriteWikiLinks converts wiki-link syntax outside fenced code blocks into Markdown links.
func rewriteWikiLinks(
	source string,
	resolve func(string) string,
) string {
	lines := strings.Split(source, "\n")
	fence := ""

	for index, line := range lines {
		marker := fenceDelimiter(line)

		if fence != "" {
			if pluginmarkdown.Closes(line, fence) {
				fence = ""
			}

			continue
		}

		if marker != "" {
			fence = marker
			continue
		}

		lines[index] = rewriteWikiLinksLine(
			line,
			resolve,
		)
	}

	return strings.Join(lines, "\n")
}

// rewriteWikiLinksLine converts wiki links in one Markdown line without regular expressions.
func rewriteWikiLinksLine(
	line string,
	resolve func(string) string,
) string {
	var output strings.Builder

	offset := 0

	for offset < len(line) {
		match, found := nextWikiLink(line, offset)
		if !found {
			output.WriteString(line[offset:])
			break
		}
		if !match.valid {
			output.WriteString(line[offset:match.end])
			offset = match.end
			continue
		}

		output.WriteString(line[offset:match.start])
		output.WriteByte('[')
		output.WriteString(match.label)
		output.WriteString("](")
		pageTarget, heading := SplitHeadingTarget(match.target)
		resolved := resolve(pageTarget)
		output.WriteString(resolved)
		if heading != "" {
			output.WriteByte('#')
			output.WriteString(HeadingID(heading))
		}
		output.WriteByte(')')

		offset = match.end
	}

	return output.String()
}

// htmlHeadingLevel returns the numeric level of an h1-h6 element.
func htmlHeadingLevel(node *xhtml.Node) (level int, ok bool) {
	if node.Type != xhtml.ElementNode || len(node.Data) != 2 || node.Data[0] != 'h' {
		return 0, false
	}
	digit := node.Data[1]
	if digit < '1' || digit > '6' {
		return 0, false
	}
	return int(digit - '0'), true
}

// extractHeadings extracts heading IDs and labels from already sanitized HTML.
func extractHeadings(rendered string) []Heading {
	document, err := xhtml.Parse(strings.NewReader(rendered))
	if err != nil {
		return nil
	}

	var contents []Heading
	var walk func(*xhtml.Node)
	walk = func(node *xhtml.Node) {
		if level, ok := htmlHeadingLevel(node); ok {
			if id := htmlAttribute(node, "id"); id != "" {
				contents = append(contents, Heading{Level: level, ID: id, Title: strings.TrimSpace(htmlText(node))})
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(document)
	return contents
}

// htmlAttribute returns one HTML node attribute by key.
func htmlAttribute(node *xhtml.Node, key string) string {
	for _, attribute := range node.Attr {
		if attribute.Key == key {
			return attribute.Val
		}
	}
	return ""
}

// htmlText returns the concatenated text content below an HTML node.
func htmlText(node *xhtml.Node) string {
	var output strings.Builder
	var walk func(*xhtml.Node)
	walk = func(current *xhtml.Node) {
		if current.Type == xhtml.TextNode {
			output.WriteString(current.Data)
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(node)
	return output.String()
}
