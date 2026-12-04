package utils

import (
	"context"
	"fmt"
)

const InlineMediaMaxBytes = 5 << 20

type inlineMediaKey struct{}

// WithInlineMediaLimit carries the response limit through both the initial
// download and any re-upload requested from the phone.
func WithInlineMediaLimit(ctx context.Context, mediaType string) context.Context {
	return context.WithValue(ctx, inlineMediaKey{}, mediaType)
}

func inlineMediaType(ctx context.Context) string {
	mediaType, _ := ctx.Value(inlineMediaKey{}).(string)
	return mediaType
}

// InlineMediaSizeError reports a lower bound when a bounded read stopped early.
func InlineMediaSizeError(mediaType string, size uint64, atLeast bool) error {
	qualifier := ""
	if atLeast {
		qualifier = "at least "
	}
	return fmt.Errorf("%s is %s%d bytes. The inline limit is 5 MiB. Use return=path.", mediaType, qualifier, size)
}
