package markdown

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"

	"github.com/kumbuka-me/kumbuka/pkg/plugin"
	"github.com/kumbuka-me/kumbuka/pkg/pluginusage"
	pluginmarkdown "github.com/kumbuka-me/sdk/markdown"
	"github.com/kumbuka-me/sdk/pluginpackage"
	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/parser"
)

type usageSet map[string]bool

// usageKey returns the stable lookup key for one source-aware plugin module.
func usageKey(pluginID, moduleID string) string { return pluginID + "\x00" + moduleID }

// AnalyzeUsage derives rebuildable plugin usage metadata for persisted pages.
func (r *Renderer) AnalyzeUsage(source string) pluginusage.Index {
	plan, release := r.registry.AcquireRenderPlan()
	defer release()
	return analyzeUsage(source, plan)
}

// analyzeUsage indexes source usage for the active source-aware plugin modules.
func analyzeUsage(source string, plan *plugin.RenderPlan) pluginusage.Index {
	return analyzeUsageHashed(source, plan, usageSourceHash(source))
}

// analyzeUsageHashed indexes source usage while reusing an already computed source hash.
func analyzeUsageHashed(source string, plan *plugin.RenderPlan, sourceHash string) pluginusage.Index {
	scanner := newUsageScanner(source)
	index := pluginusage.Index{
		Version:     pluginusage.Version,
		Fingerprint: plan.UsageFingerprint,
		SourceHash:  sourceHash,
	}
	for _, descriptor := range plan.SourceUsage {
		matched, values := scanner.match(descriptor.Usage.Rules)
		if !matched {
			continue
		}
		index.Modules = append(index.Modules, pluginusage.Module{
			PluginID: descriptor.PluginID,
			ModuleID: descriptor.Usage.ModuleID,
			Values:   values,
		})
	}
	return index
}

// usageSetFromIndex converts a source-usage index into a membership set.
func usageSetFromIndex(index pluginusage.Index) usageSet {
	result := make(usageSet, len(index.Modules))
	for _, module := range index.Modules {
		result[usageKey(module.PluginID, module.ModuleID)] = true
	}
	return result
}

// currentUsageIndex returns a reusable source-usage index when its source hash is current.
func currentUsageIndex(index *pluginusage.Index, plan *plugin.RenderPlan, source string) bool {
	return currentUsageIndexHash(index, plan, usageSourceHash(source))
}

// currentUsageIndexHash checks one index against an already computed source hash.
func currentUsageIndexHash(index *pluginusage.Index, plan *plugin.RenderPlan, sourceHash string) bool {
	return index != nil &&
		index.Version == pluginusage.Version &&
		index.SourceHash == sourceHash &&
		index.Fingerprint == plan.UsageFingerprint
}

// usageSourceHash returns the stable hash used to identify indexed Markdown source.
func usageSourceHash(source string) string {
	digest := sha256.Sum256([]byte(source))
	return hex.EncodeToString(digest[:])
}

// usageScanner tracks scanning state for usage scanner.
type usageScanner struct {
	// source records the source associated with usage scanner.
	source string
	// outside contains the outside associated with usage scanner.
	outside []string
	// languages contains the languages associated with usage scanner.
	languages []string
}

// newUsageScanner constructs a scanner for source-usage analysis.
func newUsageScanner(source string) usageScanner {
	scanner := usageScanner{source: source}
	fence := ""
	for position := 0; position <= len(source); {
		line, next, done := sourceLine(source, position)
		if fence != "" {
			if pluginmarkdown.Closes(line, fence) {
				fence = ""
			}
		} else if marker := pluginmarkdown.Fence(line); marker != "" {
			trimmed := strings.TrimSpace(line)
			info := strings.TrimSpace(trimmed[len(marker):])
			if fields := strings.Fields(info); len(fields) > 0 {
				scanner.languages = append(scanner.languages, strings.ToLower(fields[0]))
			} else {
				scanner.languages = append(scanner.languages, "")
			}
			fence = marker
		} else {
			scanner.outside = append(scanner.outside, line)
		}
		if done {
			break
		}
		position = next
	}
	if strings.Contains(source, "source=") {
		raw := []byte(source)
		_ = ast.Walk(parser.New().Parse(raw), func(node ast.Node, entering bool) (ast.WalkStatus, error) {
			block, ok := node.(*ast.CodeBlock)
			if !entering || !ok {
				return ast.WalkContinue, nil
			}
			language, _, matched, err := sourceBlockInfo(block, raw)
			if matched && err == nil {
				scanner.languages = append(scanner.languages, strings.ToLower(language))
			}
			return ast.WalkSkipChildren, nil
		})
	}
	return scanner
}

// sourceLine returns one line without its newline and the start position of the next line.
func sourceLine(source string, position int) (line string, next int, done bool) {
	if position > len(source) {
		return "", position, true
	}
	if newline := strings.IndexByte(source[position:], '\n'); newline >= 0 {
		end := position + newline
		return source[position:end], end + 1, false
	}
	return source[position:], len(source) + 1, true
}

// match reports whether the scanner matches any usage rule and returns unique selectors.
func (s usageScanner) match(rules []plugin.SourceUsageRule) (bool, []string) {
	matched := false
	var values []string
	seen := map[string]bool{}
	for _, rule := range rules {
		ruleMatched, ruleValues := s.matchRule(rule)
		matched = matched || ruleMatched
		for _, value := range ruleValues {
			if value == "" || seen[value] {
				continue
			}
			seen[value] = true
			values = append(values, value)
		}
	}
	return matched, values
}

// matchRule evaluates one source-usage rule against the pre-scanned source.
func (s usageScanner) matchRule(rule plugin.SourceUsageRule) (bool, []string) {
	switch {
	case rule.Contains != "":
		return strings.Contains(s.source, rule.Contains), nil
	case rule.Fence != "":
		return s.matchFenceRule(rule.Fence)
	case rule.Macro != "":
		return s.matchMacroRule(rule.Macro)
	case rule.Substitution != "":
		return s.matchSubstitutionRule(rule.Substitution)
	default:
		return false, nil
	}
}

// matchFenceRule returns languages matched by one fenced-code selector.
func (s usageScanner) matchFenceRule(fence string) (bool, []string) {
	var values []string
	for _, language := range s.languages {
		if fence == "*" || strings.EqualFold(language, fence) {
			values = append(values, language)
		}
	}
	return len(values) != 0, values
}

// matchMacroRule returns selectors from matching macro invocations outside fenced code.
func (s usageScanner) matchMacroRule(name string) (bool, []string) {
	var values []string
	matched := false
	for _, line := range s.outside {
		if value, ok := macroUsage(line, name); ok {
			matched = true
			values = append(values, value)
		}
	}
	return matched, values
}

// matchSubstitutionRule returns selectors from matching substitutions outside fenced code.
func (s usageScanner) matchSubstitutionRule(prefix string) (bool, []string) {
	var values []string
	for _, line := range s.outside {
		values = append(values, substitutionUsage(line, prefix)...)
	}
	return len(values) != 0, values
}

// macroUsage detects macro invocations and records matching usage selectors.
func macroUsage(line, name string) (string, bool) {
	line = strings.TrimSpace(line)
	opening := "{{" + name
	if !strings.HasPrefix(line, opening) || !strings.HasSuffix(line, "}}") {
		return "", false
	}
	rest := line[len(opening) : len(line)-2]
	if rest != "" && rest[0] != ' ' && rest[0] != '\t' {
		return "", false
	}
	return strings.TrimSpace(rest), true
}

// substitutionUsage detects substitutions and records matching usage selectors.
func substitutionUsage(line, prefix string) []string {
	opening := "{{" + prefix + ":"
	var values []string
	for {
		start := strings.Index(line, opening)
		if start < 0 {
			return values
		}
		body := line[start+len(opening):]
		close := strings.Index(body, "}}")
		if close < 0 {
			return values
		}
		value := strings.TrimSpace(body[:close])
		if value != "" && !strings.ContainsAny(value, "{}\r\n") {
			values = append(values, value)
		}
		line = body[close+2:]
	}
}

// pagePlanForSource returns the page render plan and source-usage index for Markdown source.
func (p *renderPipeline) pagePlanForSource(source string) pageRenderPlan {
	if source == p.usageSource {
		return p.pagePlan
	}
	stop := p.trace.Measure("usage_analysis")
	index := analyzeUsage(source, p.plan)
	stop()
	stop = p.trace.Measure("page_plan")
	usage := usageSetFromIndex(index)
	page := newPageRenderPlan(p.plan, usage, p.exportParameters)
	stop()
	return page
}

// setUsageSource stores the source hash and immutable usage index on a render artifact.
func (p *renderPipeline) setUsageSource(source string) {
	if source == p.usageSource {
		return
	}
	p.usageSource = source
	stop := p.trace.Measure("usage_analysis")
	index := analyzeUsage(source, p.plan)
	stop()
	stop = p.trace.Measure("page_plan")
	usage := usageSetFromIndex(index)
	p.pagePlan = newPageRenderPlan(p.plan, usage, p.exportParameters)
	stop()
}

// RequiredPluginIDs returns declared plugin packages that can affect at least one source. Modules with no usage rules are intentionally treated as always active, matching the runtime selector semantics. Browser/admin/editor-only modules do not select a package.
func RequiredPluginIDs(sources []string, manifests []pluginpackage.Manifest) []string {
	scanners := make([]usageScanner, 0, len(sources))
	for _, source := range sources {
		scanners = append(scanners, newUsageScanner(source))
	}

	result := make([]string, 0, len(manifests))
	for _, manifest := range manifests {
		if manifestRequiredBySources(scanners, manifest) {
			result = append(result, manifest.ID)
		}
	}
	slices.Sort(result)
	return result
}

// manifestRequiredBySources reports whether any source requires a plugin declared by the manifest.
func manifestRequiredBySources(scanners []usageScanner, manifest pluginpackage.Manifest) bool {
	for _, module := range manifest.Modules {
		if plugin.ModuleType(module.Type) == plugin.ModuleTypeSourceResolver {
			for _, scanner := range scanners {
				for _, ref := range SourceReferences(scanner.source) {
					if strings.HasPrefix(ref, module.Scheme+":") {
						return true
					}
				}
			}
			continue
		}
		if !staticRenderModule(plugin.ModuleType(module.Type)) {
			continue
		}
		if len(module.Usage) == 0 {
			return true
		}
		rules := make([]plugin.SourceUsageRule, 0, len(module.Usage))
		for _, rule := range module.Usage {
			rules = append(rules, plugin.SourceUsageRule{
				Contains:     rule.Contains,
				Fence:        rule.Fence,
				Macro:        rule.Macro,
				Substitution: rule.Substitution,
			})
		}
		for _, scanner := range scanners {
			matched, _ := scanner.match(rules)
			if matched {
				return true
			}
		}
	}
	return false
}

// staticRenderModule returns static render metadata for a declarative plugin module.
func staticRenderModule(moduleType plugin.ModuleType) bool {
	switch moduleType {
	case plugin.ModuleTypeSourceResolver, plugin.ModuleTypeMarkdownSyntax, plugin.ModuleTypeCodeHighlighter, plugin.ModuleTypeContentStyle, plugin.ModuleTypeRenderPolicy, plugin.ModuleTypeRendererExtension, plugin.ModuleTypeMacro, plugin.ModuleTypeContentSubstitution, plugin.ModuleTypeIconResource:
		return true
	default:
		return false
	}
}
