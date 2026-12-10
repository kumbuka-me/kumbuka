package wasm

import (
	"context"
	"errors"

	"github.com/kumbuka-me/kumbuka/pkg/plugin"
	"github.com/kumbuka-me/sdk"
)

// resolveSource invokes the owning guest and accepts only one literal text fragment.
func (m rendererModule) resolveSource(ctx plugin.Context, reference string) (string, error) {
	if enabled, configured := ctx.Features[m.instance.manifest.ID]; configured && !enabled {
		return "", errors.New("source resolver is disabled")
	}
	execution := ctx.Context
	if execution == nil {
		execution = context.Background()
	}
	execution = context.WithValue(execution, capabilitiesKey{}, ctx.Capabilities)
	execution = withInvocationLocale(execution, ctx)
	result, err := m.instance.invoke(execution, sdk.RenderRequest{APIVersion: sdk.Version, Module: m.module.ID, Stage: "source-resolve", Source: reference})
	if err != nil {
		return "", err
	}
	if len(result.Parts) != 1 || result.Parts[0].Markdown != nil || result.Matched || len(result.Invocation) != 0 || len(result.Actions) != 0 || result.File != nil || result.WidgetCommand != nil {
		return "", errors.New("invalid source resolver result")
	}
	return result.Parts[0].Text, nil
}
