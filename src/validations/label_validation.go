package validations

import (
	"context"
	"regexp"

	domainChat "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chat"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	validation "github.com/go-ozzo/ozzo-validation/v4"
)

var notBlank = validation.Match(regexp.MustCompile(`\S`)).Error("must not be blank")

// labelColor indexes WhatsApp's 20-color label palette.
var labelColor = []validation.Rule{validation.Min(0), validation.Max(19)}

func ValidateCreateLabel(ctx context.Context, request *domainChat.CreateLabelRequest) error {
	if err := validation.ValidateStructWithContext(ctx, request,
		validation.Field(&request.Name, validation.Required, notBlank),
		validation.Field(&request.Color, labelColor...),
	); err != nil {
		return pkgError.ValidationError(err.Error())
	}
	return nil
}

func ValidateUpdateLabel(ctx context.Context, request *domainChat.UpdateLabelRequest) error {
	if err := validation.ValidateStructWithContext(ctx, request,
		validation.Field(&request.LabelID, validation.Required),
		validation.Field(&request.Name, validation.NilOrNotEmpty, notBlank),
		validation.Field(&request.Color, labelColor...),
	); err != nil {
		return pkgError.ValidationError(err.Error())
	}
	if request.Name == nil && request.Color == nil {
		return pkgError.ValidationError("name or color is required")
	}
	return nil
}

func ValidateDeleteLabel(ctx context.Context, request *domainChat.DeleteLabelRequest) error {
	if err := validation.ValidateStructWithContext(ctx, request,
		validation.Field(&request.LabelID, validation.Required),
	); err != nil {
		return pkgError.ValidationError(err.Error())
	}
	return nil
}

func ValidateLabelChat(ctx context.Context, request *domainChat.LabelChatRequest) error {
	if err := validation.ValidateStructWithContext(ctx, request,
		validation.Field(&request.ChatJID, validation.Required),
		validation.Field(&request.LabelID, validation.Required),
		validation.Field(&request.Labeled, validation.NotNil),
	); err != nil {
		return pkgError.ValidationError(err.Error())
	}
	return nil
}
