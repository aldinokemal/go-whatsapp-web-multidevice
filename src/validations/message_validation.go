package validations

import (
	"context"
	"strings"

	domainMessage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/message"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	validation "github.com/go-ozzo/ozzo-validation/v4"
)

func ValidateMarkAsRead(ctx context.Context, request domainMessage.MarkAsReadRequest) error {
	err := validation.ValidateStructWithContext(ctx, &request,
		validation.Field(&request.MessageID, validation.Required),
		validation.Field(&request.Phone, validation.Required),
	)

	if err != nil {
		return pkgError.ValidationError(err.Error())
	}

	return nil

}

func ValidateRevokeMessage(ctx context.Context, request domainMessage.RevokeRequest) error {
	err := validation.ValidateStructWithContext(ctx, &request,
		validation.Field(&request.Phone, validation.Required),
		validation.Field(&request.MessageID, validation.Required),
	)

	if err != nil {
		return pkgError.ValidationError(err.Error())
	}

	return validateGroupStatusPhone(request.AsGroupStatus, request.Phone)
}

// ValidateUpdateMessage checks an edit request. MediaType, when set, must be
// image or document, and it cannot be combined with Link, which only applies to
// text edits.
func ValidateUpdateMessage(ctx context.Context, request domainMessage.UpdateMessageRequest) error {
	err := validation.ValidateStructWithContext(ctx, &request,
		validation.Field(&request.Phone, validation.Required),
		validation.Field(&request.MessageID, validation.Required),
		validation.Field(&request.Message, validation.Required),
		validation.Field(&request.Link, httpURL),
		validation.Field(&request.MediaType, validation.In("image", "document")),
	)

	if err != nil {
		return pkgError.ValidationError(err.Error())
	}

	if request.MediaType != "" && strings.TrimSpace(request.Link) != "" {
		return pkgError.ValidationError("link: cannot be combined with media_type.")
	}

	return nil
}

func ValidateReactMessage(ctx context.Context, request domainMessage.ReactionRequest) error {
	err := validation.ValidateStructWithContext(ctx, &request,
		validation.Field(&request.Phone, validation.Required),
		validation.Field(&request.MessageID, validation.Required),
		validation.Field(&request.Emoji),
	)

	if err != nil {
		return pkgError.ValidationError(err.Error())
	}

	return nil
}

func ValidateDeleteMessage(ctx context.Context, request domainMessage.DeleteRequest) error {
	err := validation.ValidateStructWithContext(ctx, &request,
		validation.Field(&request.Phone, validation.Required),
		validation.Field(&request.MessageID, validation.Required),
	)

	if err != nil {
		return pkgError.ValidationError(err.Error())
	}

	return nil
}

func ValidateStarMessage(ctx context.Context, request domainMessage.StarRequest) error {
	err := validation.ValidateStructWithContext(ctx, &request,
		validation.Field(&request.Phone, validation.Required),
		validation.Field(&request.MessageID, validation.Required),
		validation.Field(&request.IsStarred),
	)

	if err != nil {
		return pkgError.ValidationError(err.Error())
	}

	return nil
}

// ValidatePinMessage checks the target and any explicit pin duration.
func ValidatePinMessage(ctx context.Context, request domainMessage.PinRequest) error {
	err := validation.ValidateStructWithContext(ctx, &request,
		validation.Field(&request.Phone, validation.Required),
		validation.Field(&request.MessageID, validation.Required),
		validation.Field(&request.Duration, validation.When(request.IsPinned && request.Duration != nil,
			validation.Required,
			validation.In(domainMessage.PinDuration24Hours, domainMessage.PinDuration7Days, domainMessage.PinDuration30Days).
				Error("duration must be 86400 (24h), 604800 (7d) or 2592000 (30d)"),
		)),
	)

	if err != nil {
		return pkgError.ValidationError(err.Error())
	}

	return nil
}

func ValidateDownloadMedia(ctx context.Context, request domainMessage.DownloadMediaRequest) error {
	err := validation.ValidateStructWithContext(ctx, &request,
		validation.Field(&request.Phone, validation.Required),
		validation.Field(&request.MessageID, validation.Required),
	)

	if err != nil {
		return pkgError.ValidationError(err.Error())
	}

	return nil
}

func ValidatePollVote(ctx context.Context, request domainMessage.PollVoteRequest) error {
	if err := validation.ValidateStructWithContext(ctx, &request,
		validation.Field(&request.Phone, validation.Required),
		validation.Field(&request.MessageID, validation.Required),
		validation.Field(&request.Options, validation.NotNil, validation.Each(validation.Required)),
	); err != nil {
		return pkgError.ValidationError(err.Error())
	}
	return nil
}
