package markdown

import (
	"context"
	"crypto/rand"
	"maps"
	"sort"
	"strconv"
	"strings"

	"github.com/kumbuka-me/kumbuka/pkg/icons"
	"github.com/kumbuka-me/kumbuka/pkg/plugin"
	"github.com/kumbuka-me/kumbuka/pkg/plugincap"
	"github.com/kumbuka-me/kumbuka/pkg/renderprofile"
	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/parser"
)

// renderPipeline pins one immutable global render plan for the whole document, including nested Markdown and the variable-provenance rendering pass.
type renderPipeline struct {
	// sourceResolver is the request-local host source provider.
	sourceResolver SourceResolver
	// sourceAuthorize checks host access to all providers.
	sourceAuthorize SourceAuthorizer
	// allowedSourceRefs contains only references explicitly authored in the original Markdown.
	allowedSourceRefs map[string]bool
	// resolvedSources caches raw source bytes only within this render.
	resolvedSources map[string]string
	// resolvedSourceCount bounds total block resolutions, including repeats.
	resolvedSourceCount int
	// resolvedSourceBytes bounds cumulative resolved content, including repeated blocks.
	resolvedSourceBytes int
	// hasExternalSources marks request-dependent output.
	hasExternalSources bool
	// context carries cancellation through the complete render.
	context context.Context
	// locale is the canonical interface locale selected for this render.
	locale string
	// trace collects optional per-render diagnostics.
	trace *renderprofile.Trace
	// capabilities contains request-local host capabilities exposed to plugins.
	capabilities map[string]plugin.Capability
	// plan is the immutable render-only contribution set for this lifecycle generation.
	plan *plugin.RenderPlan
	// features contains presentation feature flags visible to plugin modules.
	features map[string]bool
	// macros contains request-local macro render bindings.
	macros map[string]plugin.MacroRenderer
	// exportParameters contains request-local plugin export overrides.
	exportParameters map[string]map[string]map[string]string
	// deferMacro selects macro modules expanded by the authenticated fragment endpoint.
	deferMacro func(pluginID, moduleID string) bool
	// deferredVersion binds fragment requests to one saved page revision.
	deferredVersion string
	// usageSource is the Markdown source represented by pagePlan.
	usageSource string
	// pagePlan contains only modules selected for usageSource.
	pagePlan pageRenderPlan
	// opaqueReplacements reports whether plugin substitutions may add parser/postprocessor syntax.
	opaqueReplacements bool
}

// macroInvocation records one deferred macro expansion and its owner.
type macroInvocation struct {
	// owner identifies the plugin that recognized this invocation.
	owner string
	// module identifies the plugin module that recognized this invocation.
	module string
	// macro is the contribution that will render the deferred invocation.
	macro plugin.Macro
	// arguments contains serialized macro arguments.
	arguments plugin.Invocation
	// placeholder marks the invocation position in intermediate HTML.
	placeholder string
}

// newRenderPipeline binds one leased global render plan to request-local state.
func newRenderPipeline(plan *plugin.RenderPlan, features map[string]bool, functions Functions, source string, iconCatalog *icons.Catalog) *renderPipeline {
	capabilities := plugincap.Capabilities(nil, nil, "", iconCatalog)
	maps.Copy(capabilities, functions.Capabilities)
	exportParameters := cloneExportParameters(functions.ExportParameters)

	trace := renderprofile.FromContext(functions.Context)
	sourceHash := usageSourceHash(source)
	index := functions.PluginUsage
	if !currentUsageIndexHash(index, plan, sourceHash) {
		stop := trace.Measure("usage_analysis")
		derived := analyzeUsageHashed(source, plan, sourceHash)
		stop()
		index = &derived
	}
	stop := trace.Measure("page_plan")
	usage := usageSetFromIndex(*index)
	pagePlan := newPageRenderPlan(plan, usage, exportParameters)
	stop()

	allowedSourceRefs := make(map[string]bool)
	for _, reference := range SourceReferences(source) {
		allowedSourceRefs[reference] = true
	}

	return &renderPipeline{
		sourceAuthorize:   functions.SourceAuthorize,
		allowedSourceRefs: allowedSourceRefs,
		context:           functions.Context,
		sourceResolver:    functions.SourceResolver,
		resolvedSources:   make(map[string]string),
		locale:            functions.Locale,
		trace:             trace,
		capabilities:      capabilities,
		plan:              plan,
		features:          plan.RenderFeatures(features),
		macros:            maps.Clone(functions.Macros),
		exportParameters:  exportParameters,
		deferMacro:        functions.DeferMacro,
		deferredVersion:   functions.DeferredVersion,
		usageSource:       source,
		pagePlan:          pagePlan,
	}
}

// moduleContext builds the request-local context passed to plugin contributions.
func (r *Renderer) moduleContext(resolve func(string) string, options Options) plugin.Context {
	return plugin.Context{
		Context:          options.pipeline.context,
		Locale:           options.pipeline.locale,
		Capabilities:     maps.Clone(options.pipeline.capabilities),
		Features:         maps.Clone(options.pipeline.features),
		Macros:           maps.Clone(options.pipeline.macros),
		ExportParameters: cloneExportParameters(options.pipeline.exportParameters),
		RenderMarkdown: func(source string) (string, error) {
			raw, _, err := r.renderRawResolved(source, resolve, options)
			return raw, err
		},
	}
}

// prepareContent runs selected content preprocessors once in pre-sorted priority order. If one module transforms Markdown, later modules are reselected from the new source without rerunning modules whose priority/order has already passed.
func (p *renderPipeline) prepareContent(source string, ctx plugin.Context) (plugin.PreparedContent, error) {
	prepared := plugin.PreparedContent{Markdown: source}
	page := p.pagePlanForSource(prepared.Markdown)
	modules := page.contentPreprocessors

	for position := 0; position < len(modules); position++ {
		binding := modules[position]
		before := prepared.Markdown
		result, err := plugin.Guard(binding.Selector.PluginID, func() (plugin.PreparedContent, error) {
			return binding.Module.PreprocessContent(ctx, prepared.Markdown)
		})
		if err != nil {
			return plugin.PreparedContent{}, err
		}
		prepared.Markdown = result.Markdown
		prepared.Replacements = append(prepared.Replacements, result.Replacements...)
		prepared.Inspectors = append(prepared.Inspectors, result.Inspectors...)
		prepared.ExportFields = append(prepared.ExportFields, result.ExportFields...)
		if prepared.Markdown == before {
			continue
		}

		page = p.pagePlanForSource(prepared.Markdown)
		modules = page.contentPreprocessors
		position = firstContentPreprocessorAfter(modules, binding.Order) - 1
	}
	return prepared, nil
}

// firstContentPreprocessorAfter returns the first selected content preprocessor after the supplied order.
func firstContentPreprocessorAfter(modules []plugin.ContentPreprocessorBinding, order int) int {
	for index, binding := range modules {
		if binding.Order > order {
			return index
		}
	}
	return len(modules)
}

// cloneExportParameters deep-copies request-local export values before plugin callbacks receive them.
func cloneExportParameters(source map[string]map[string]map[string]string) map[string]map[string]map[string]string {
	if source == nil {
		return nil
	}
	result := make(map[string]map[string]map[string]string, len(source))
	for pluginID, modules := range source {
		moduleCopy := make(map[string]map[string]string, len(modules))
		for moduleID, values := range modules {
			moduleCopy[moduleID] = maps.Clone(values)
		}
		result[pluginID] = moduleCopy
	}
	return result
}

// preprocess runs selected source preprocessors in registry order. A transform may activate later modules, so the page plan is refreshed only when source changes.
func (p *renderPipeline) preprocess(source string, ctx plugin.Context, page pageRenderPlan) (string, pageRenderPlan, error) {
	modules := page.preprocessors
	for position := 0; position < len(modules); position++ {
		binding := modules[position]
		before := source
		var err error
		source, err = plugin.Guard(binding.Selector.PluginID, func() (string, error) {
			return binding.Module.Preprocess(ctx, source)
		})
		if err != nil {
			return "", pageRenderPlan{}, err
		}
		if source == before {
			continue
		}

		page = p.pagePlanForSource(source)
		modules = page.preprocessors
		position = firstPreprocessorAfter(modules, binding.Order) - 1
	}
	return source, page, nil
}

// firstPreprocessorAfter returns the first selected source preprocessor after the supplied order.
func firstPreprocessorAfter(modules []plugin.PreprocessorBinding, order int) int {
	for index, binding := range modules {
		if binding.Order > order {
			return index
		}
	}
	return len(modules)
}

// extensions creates active Goldmark parser and HTML renderer components for the current page plan.
func (p *renderPipeline) extensions(ctx plugin.Context, page pageRenderPlan, includeAll bool) ([]plugin.MarkdownComponents, error) {
	result := make([]plugin.MarkdownComponents, 0, len(page.markdownExtensions)+1)
	modules := page.markdownExtensions
	if includeAll {
		modules = p.plan.MarkdownExtensions
	}
	for _, binding := range modules {
		components, err := plugin.Guard(binding.Selector.PluginID, func() (plugin.MarkdownComponents, error) {
			return binding.Module.Components(ctx), nil
		})
		if err != nil {
			return nil, err
		}
		if components.Parser != nil || components.HTMLRenderer != nil {
			result = append(result, components)
		}
	}

	highlighter := page.codeHighlighter
	if includeAll {
		highlighter = p.plan.CodeHighlighter
	}
	extension := codeHighlighterExtension{}
	if highlighter != nil {
		extension = codeHighlighterExtension{
			owner:   highlighter.Selector.PluginID,
			module:  highlighter.Module,
			context: ctx,
		}
	}
	result = append(result, plugin.MarkdownComponents{HTMLRenderer: extension})
	return result, nil
}

// postprocess runs selected plugin HTML postprocessors in registry order.
func (p *renderPipeline) postprocess(source string, ctx plugin.Context, page pageRenderPlan, includeAll bool) (string, error) {
	modules := page.postprocessors
	if includeAll {
		modules = p.plan.Postprocessors
	}
	for _, binding := range modules {
		var err error
		source, err = plugin.Guard(binding.Selector.PluginID, func() (string, error) {
			return binding.Module.Postprocess(ctx, source)
		})
		if err != nil {
			return "", err
		}
	}
	return source, nil
}

// preprocessMacros protects code using CommonMark's own parser, including long fences, blockquote/list fences, and indented code. Macro names are globally unique, so candidate lines dispatch directly through the page plan's name map.
func (p *renderPipeline) preprocessMacros(source string, ctx plugin.Context, page pageRenderPlan) (string, []macroInvocation, error) {
	if len(page.macros) == 0 || !strings.Contains(source, "{{") {
		return source, nil, nil
	}

	hasCandidate := false
	for position := 0; position <= len(source); {
		line, next, done := sourceLine(source, position)
		if name, ok := macroInvocationName(line); ok {
			_, hasCandidate = page.macros[name]
		}
		if hasCandidate || done {
			break
		}
		position = next
	}
	if !hasCandidate {
		return source, nil, nil
	}

	lines := strings.Split(source, "\n")
	protected := codeLines(source)

	var invocations []macroInvocation
	nonce := rand.Text()

	for index, line := range lines {
		if protected[index] {
			continue
		}
		name, ok := macroInvocationName(line)
		if !ok {
			continue
		}
		binding, ok := page.macros[name]
		if !ok {
			continue
		}

		// parsed keeps a macro match and its arguments together across the panic guard.
		type parsed struct {
			// arguments contains the plugin-specific invocation parameters.
			arguments plugin.Invocation
			// matched reports whether the plugin accepted this source line.
			matched bool
		}
		invocation, err := plugin.Guard(binding.Selector.PluginID, func() (parsed, error) {
			if conditional, ok := binding.Module.(plugin.ConditionalMacro); ok && !conditional.Available(ctx) {
				return parsed{}, nil
			}
			if contextual, ok := binding.Module.(plugin.ContextualMacro); ok {
				args, matched, err := contextual.ParseContext(ctx, line)
				return parsed{args, matched}, err
			}
			args, matched := binding.Module.Parse(line)
			return parsed{args, matched}, nil
		})
		if err != nil {
			return "", nil, err
		}
		if !invocation.matched {
			continue
		}

		placeholder := `<div data-kumbuka-macro="` + nonce + "-" + strconv.Itoa(len(invocations)) + `"></div>`
		invocations = append(invocations, macroInvocation{
			owner: binding.Selector.PluginID, module: binding.Selector.ModuleID,
			macro: binding.Module, arguments: invocation.arguments, placeholder: placeholder,
		})
		lines[index] = placeholder
	}

	return strings.Join(lines, "\n"), invocations, nil
}

// macroInvocationName extracts the invoked macro name at the supplied source position.
func macroInvocationName(line string) (string, bool) {
	line = strings.TrimSpace(line)
	if len(line) < 5 || !strings.HasPrefix(line, "{{") || !strings.HasSuffix(line, "}}") {
		return "", false
	}
	body := strings.TrimSpace(line[2 : len(line)-2])
	if body == "" {
		return "", false
	}
	if end := strings.IndexAny(body, " \t"); end >= 0 {
		body = body[:end]
	}
	if body == "" || strings.ContainsAny(body, "{}\r\n") {
		return "", false
	}
	return body, true
}

// expandMacros renders deferred macros and replaces their placeholders in order.
func (p *renderPipeline) expandMacros(source string, invocations []macroInvocation, ctx plugin.Context) (string, error) {
	for index, invocation := range invocations {
		if p.deferMacro != nil && p.deferMacro(invocation.owner, invocation.module) {
			replacement := deferredMacroPlaceholder(invocation, index, p.deferredVersion, p.locale)
			source = strings.Replace(source, invocation.placeholder, replacement, 1)
			continue
		}
		replacement, err := plugin.Guard(invocation.owner, func() (string, error) {
			return invocation.macro.Render(ctx, invocation.arguments)
		})
		if err != nil {
			return "", err
		}
		source = strings.Replace(source, invocation.placeholder, replacement, 1)
	}
	return source, nil
}

// deferredMacroPlaceholder emits only bounded host metadata. The invocation remains on the server and is re-derived from authorized canonical Markdown.
func deferredMacroPlaceholder(invocation macroInvocation, index int, version, locale string) string {
	return `<div class="kumbuka-deferred-fragment" role="status" aria-live="polite"` +
		` data-kumbuka-deferred-plugin="` + invocation.owner + `"` +
		` data-kumbuka-deferred-module="` + invocation.module + `"` +
		` data-kumbuka-deferred-index="` + strconv.Itoa(index) + `"` +
		` data-kumbuka-deferred-version="` + version + `"` +
		` data-kumbuka-deferred-locale="` + locale + `">` +
		`<span class="kumbuka-spinner kumbuka-spinner--small" aria-hidden="true"></span>` +
		`<span>Loading external content…</span></div>`
}

// codeLines records code body lines, not fences themselves, whose delimiters cannot match a standalone macro invocation.
func codeLines(source string) map[int]bool {
	document := parser.New().Parse([]byte(source))
	protected := make(map[int]bool)
	starts := []int{0}

	for index, char := range source {
		if char == '\n' {
			starts = append(starts, index+1)
		}
	}

	_ = ast.Walk(document, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering || node.Kind() != ast.KindCodeBlock {
			return ast.WalkContinue, nil
		}
		block := node.(*ast.CodeBlock)
		for _, segment := range block.Value.Segments() {
			line := sort.Search(len(starts), func(i int) bool { return starts[i] > segment.Start }) - 1
			protected[line] = true
		}
		return ast.WalkSkipChildren, nil
	})

	return protected
}
