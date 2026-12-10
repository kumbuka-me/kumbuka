package pagecontent

import (
	"github.com/kumbuka-me/kumbuka/pkg/domain"
	md "github.com/kumbuka-me/kumbuka/pkg/markdown"
)

// FromArtifact converts a persisted render artifact into renderer output.
func FromArtifact(render domain.PageRender) md.RenderedPage {
	contents := make([]md.Heading, len(render.Contents))
	for index, heading := range render.Contents {
		contents[index] = md.Heading{Level: heading.Level, ID: heading.ID, Title: heading.Title}
	}
	return md.RenderedPage{HTML: render.HTML, Contents: contents}
}

// Artifact converts renderer output into a persistable artifact when it has no request-local contributions.
func Artifact(rendered md.RenderedPage, fingerprint string) (domain.PageRender, bool) {
	if rendered.HasExternalSources || len(rendered.Inspectors) != 0 || len(rendered.ExportFields) != 0 {
		return domain.PageRender{}, false
	}
	contents := make([]domain.PageHeading, len(rendered.Contents))
	for index, heading := range rendered.Contents {
		contents[index] = domain.PageHeading{Level: heading.Level, ID: heading.ID, Title: heading.Title}
	}
	return domain.PageRender{HTML: rendered.HTML, Contents: contents, Fingerprint: fingerprint}, true
}
