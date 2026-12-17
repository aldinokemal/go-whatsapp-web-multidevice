package validations

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	validation "github.com/go-ozzo/ozzo-validation/v4"
)

// ValidateBlast accepts a CSV-only first preview so the composer can discover
// columns before the user supplies a template.
func ValidateBlast(ctx context.Context, r send.BlastRequest, now time.Time, headersOnly bool) (time.Time, error) {
	if r.CSV == nil || !strings.EqualFold(filepath.Ext(r.CSV.Filename), ".csv") {
		return time.Time{}, pkgError.ValidationError("recipients_csv must be a CSV file")
	}
	if headersOnly {
		return now, nil
	}
	err := validation.ValidateStructWithContext(ctx, &r,
		validation.Field(&r.Name, validation.Required),
		validation.Field(&r.MessageType, validation.Required, validation.In("text", "image", "video", "file")),
	)
	if err != nil {
		return time.Time{}, pkgError.ValidationError(err.Error())
	}
	if !validBlastText(r.Name) {
		return time.Time{}, pkgError.ValidationError("blast name must be UTF-8 without NUL bytes")
	}
	if strings.TrimSpace(r.Name) == "" {
		return time.Time{}, pkgError.ValidationError("name is required")
	}
	if r.IntervalSeconds != nil && (*r.IntervalSeconds < 2 || *r.IntervalSeconds > 60) {
		return time.Time{}, pkgError.ValidationError("interval_seconds must be between 2 and 60")
	}
	if r.MessageType == "text" {
		if r.Media != nil || strings.TrimSpace(r.Template) == "" {
			return time.Time{}, pkgError.ValidationError("text requires a template and no attachment")
		}
	} else if r.Media == nil || r.Media.Size == 0 || filepath.Base(r.Media.Filename) != r.Media.Filename {
		return time.Time{}, pkgError.ValidationError("a nonempty " + r.MessageType + " attachment is required")
	}
	// Validate the shared attachment once, independently of the sampled rows.
	switch r.MessageType {
	case "image":
		err = validateImageSource(r.Media, nil)
	case "video":
		err = validateVideoSource(r.Media, nil)
	case "file":
		err = validateMediaSource("File", r.Media, nil)
	}
	if err != nil {
		return time.Time{}, err
	}
	spec, err := ParseScheduleOptions(send.ScheduleOptions{ScheduledAt: r.ScheduledAt, Timezone: r.Timezone}, now)
	if err != nil {
		return time.Time{}, err
	}
	if spec.ScheduledAt.IsZero() {
		return now, nil
	}
	return spec.ScheduledAt.UTC(), nil
}

func ValidateBlastFilter(ctx context.Context, f *send.BlastFilter, recipients bool) error {
	if f.Limit == 0 {
		f.Limit = defaultPageSize
	}
	statuses := validation.In("queued", "running", "paused", "completed", "cancelled")
	if recipients {
		statuses = validation.In("pending", "sending", "sent", "failed", "unknown", "cancelled")
	}
	err := validation.ValidateStructWithContext(ctx, f, validation.Field(&f.Status, statuses), validation.Field(&f.Limit, validation.Min(1), validation.Max(1000)), validation.Field(&f.Offset, validation.Min(0)))
	if err != nil {
		return pkgError.ValidationError(err.Error())
	}
	return nil
}
