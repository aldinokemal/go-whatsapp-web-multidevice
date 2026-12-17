package validations

import (
	"context"
	"regexp"
	"strings"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainCall "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/call"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	validation "github.com/go-ozzo/ozzo-validation/v4"
)

// Restrict calls to a single international number, phone JID or LID.
var voiceTarget = regexp.MustCompile(`^(\+?[1-9][0-9]{4,14}(@s\.whatsapp\.net)?|[1-9][0-9]{0,19}@lid)$`)

func ValidateStartCall(ctx context.Context, request domainCall.StartCallRequest) error {
	if err := validation.ValidateStructWithContext(ctx, &request,
		validation.Field(&request.Target, validation.Required, validation.Match(voiceTarget).Error("expected an international phone number, phone JID or LID")),
	); err != nil {
		return pkgError.ValidationError(err.Error())
	}
	return validateCallOptions(request.TestTone, request.BrowserAudio, request.MediaControl, request.Video)
}

func ValidateAnswerCall(ctx context.Context, request domainCall.AnswerCallRequest) error {
	if err := ValidateCallID(ctx, request.CallID); err != nil {
		return err
	}
	return validateCallOptions(request.TestTone, request.BrowserAudio, request.MediaControl, request.Video)
}

func validateCallOptions(tone, browser, media, video bool) error {
	if video && !browser {
		return pkgError.ValidationError("video requires browser_audio")
	}
	if tone && (browser || media) {
		return pkgError.ValidationError("test_tone cannot be combined with browser_audio or media_control")
	}
	return nil
}

func ValidateCallMedia(ctx context.Context, req domainCall.MediaRequest) error {
	if err := ValidateCallID(ctx, req.CallID); err != nil {
		return err
	}
	switch req.Action {
	case "play":
		if req.Audio == nil || req.Audio.Size <= 0 {
			return pkgError.ValidationError("audio upload is required")
		}
		if req.Audio.Size > min(config.MediaUploadLimit("audio"), 8<<20) {
			return pkgError.ValidationError("audio exceeds the call playback upload limit")
		}
	case "start_recording":
		if !req.Consent {
			return pkgError.ValidationError("confirm participant consent before recording")
		}
	case "stop_playback", "stop_recording", "discard_recording":
	default:
		return pkgError.ValidationError("invalid call media action")
	}
	return nil
}

func ValidateCallID(ctx context.Context, callID string) error {
	req := domainCall.AnswerCallRequest{CallID: strings.TrimSpace(callID)}
	if err := validation.ValidateStructWithContext(ctx, &req,
		validation.Field(&req.CallID, validation.Required, validation.Length(1, 128)),
	); err != nil {
		return pkgError.ValidationError(err.Error())
	}
	return nil
}

func ValidateRejectCall(ctx context.Context, callerJID string, callID string) error {
	callerJID = strings.TrimSpace(callerJID)
	callID = strings.TrimSpace(callID)
	request := domainCall.RejectCallRequest{
		CallerJID: callerJID,
		CallID:    callID,
	}
	err := validation.ValidateStructWithContext(ctx, &request,
		validation.Field(&request.CallerJID, validation.Required),
		validation.Field(&request.CallID, validation.Required),
	)

	if err != nil {
		return pkgError.ValidationError(err.Error())
	}

	return nil
}

func ValidateListCallLogs(ctx context.Context, request *domainCall.ListCallLogsRequest) error {
	err := validation.ValidateStructWithContext(ctx, request,
		listLimit(&request.Limit),
		validation.Field(&request.Offset, validation.Min(0)),
	)

	if err != nil {
		return pkgError.ValidationError(err.Error())
	}

	return nil
}
