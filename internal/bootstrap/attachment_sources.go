package bootstrap

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/kumbuka-me/kumbuka/internal/http/auth"
	"github.com/kumbuka-me/kumbuka/pkg/domain"
	"github.com/kumbuka-me/kumbuka/pkg/markdown"
)

// attachmentSourceReader reads the same authenticated attachment resource used by downloads.
type attachmentSourceReader interface {
	// AttachmentContent returns the stored attachment bytes and metadata.
	AttachmentContent(context.Context, int64) (domain.AttachmentData, error)
}

// attachmentSourceResolver binds wiki sources to existing authenticated attachment access.
func attachmentSourceResolver(media attachmentSourceReader) markdown.SourceResolver {
	return func(ctx context.Context, reference string) (string, error) {
		if _, ok := auth.ContextUser(ctx); !ok {
			return "", errors.New("attachment source requires authentication")
		}
		reference = strings.TrimPrefix(reference, "attachment:")
		path, ok := strings.CutPrefix(reference, "/attachments/")
		if !ok {
			return "", errors.New("wiki source must reference an attachment download path")
		}
		rawID, name, ok := strings.Cut(path, "/")
		id, err := strconv.ParseInt(rawID, 10, 64)
		if !ok || err != nil || id <= 0 || name == "" || strings.ContainsAny(name, "/\\?#") {
			return "", errors.New("invalid attachment source")
		}
		item, err := media.AttachmentContent(ctx, id)
		if err != nil {
			return "", errors.New("attachment source unavailable")
		}
		if len(item.Data) > markdown.MaxSourceBytes {
			return "", errors.New("attachment source exceeds size limit")
		}
		return string(item.Data), nil
	}
}

// authorizeWikiSource requires an authenticated wiki viewer for every source provider.
func authorizeWikiSource(ctx context.Context, _ string) error {
	if _, ok := auth.ContextUser(ctx); !ok {
		return errors.New("wiki source requires authentication")
	}
	return nil
}
