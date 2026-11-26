package validations

import (
	"context"
	"regexp"

	domainChat "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chat"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	validation "github.com/go-ozzo/ozzo-validation/v4"
)

func ValidateListChats(ctx context.Context, request *domainChat.ListChatsRequest) error {
	err := validation.ValidateStructWithContext(ctx, request,
		listLimit(&request.Limit),
		validation.Field(&request.Offset, validation.Min(0)),
	)

	if err != nil {
		return pkgError.ValidationError(err.Error())
	}

	return nil
}

func ValidateGetChatMessages(ctx context.Context, request *domainChat.GetChatMessagesRequest) error {
	err := validation.ValidateStructWithContext(ctx, request,
		validation.Field(&request.ChatJID, validation.Required),
		listLimit(&request.Limit),
		validation.Field(&request.Offset, validation.Min(0)),
	)

	if err != nil {
		return pkgError.ValidationError(err.Error())
	}

	return nil
}

func ValidatePinChat(ctx context.Context, request *domainChat.PinChatRequest) error {
	err := validation.ValidateStructWithContext(ctx, request,
		validation.Field(&request.ChatJID, validation.Required),
	)

	if err != nil {
		return pkgError.ValidationError(err.Error())
	}

	return nil
}

// ValidTimerValues contains WhatsApp's allowed disappearing message durations in seconds
var ValidTimerValues = []uint32{
	0,       // Disabled
	86400,   // 24 hours
	604800,  // 7 days
	7776000, // 90 days
}

func ValidateSetDisappearingTimer(ctx context.Context, request *domainChat.SetDisappearingTimerRequest) error {
	err := validation.ValidateStructWithContext(ctx, request,
		validation.Field(&request.ChatJID, validation.Required),
		validation.Field(&request.TimerSeconds, validation.By(validateTimerValue)),
	)

	if err != nil {
		return pkgError.ValidationError(err.Error())
	}

	return nil
}

func validateTimerValue(value any) error {
	timer, ok := value.(uint32)
	if !ok {
		return pkgError.ValidationError("timer_seconds must be a valid number")
	}
	for _, valid := range ValidTimerValues {
		if timer == valid {
			return nil
		}
	}
	return pkgError.ValidationError("timer_seconds must be one of: 0 (off), 86400 (24h), 604800 (7d), 7776000 (90d)")
}

func ValidateMarkChatAsRead(ctx context.Context, request *domainChat.MarkChatAsReadRequest) error {
	err := validation.ValidateStructWithContext(ctx, request,
		validation.Field(&request.ChatJID, validation.Required),
		validation.Field(&request.Read, validation.NotNil),
	)

	if err != nil {
		return pkgError.ValidationError(err.Error())
	}

	return nil
}

// ValidMuteDurations contains the mute durations WhatsApp offers, in seconds.
var ValidMuteDurations = []int64{
	0,      // Always
	28800,  // 8 hours
	604800, // 1 week
}

func ValidateMuteChat(ctx context.Context, request *domainChat.MuteChatRequest) error {
	err := validation.ValidateStructWithContext(ctx, request,
		validation.Field(&request.ChatJID, validation.Required),
		validation.Field(&request.Muted, validation.NotNil),
	)
	if err != nil {
		return pkgError.ValidationError(err.Error())
	}

	for _, valid := range ValidMuteDurations {
		if request.DurationSeconds == valid {
			return nil
		}
	}
	return pkgError.ValidationError("duration_seconds must be one of: 28800 (8h), 604800 (1 week), 0 (always)")
}

// MaxRequestChatHistoryCount caps how many older messages can be requested
// from the phone in a single on-demand history sync request.
const MaxRequestChatHistoryCount = 500

func ValidateRequestChatHistory(ctx context.Context, request *domainChat.RequestChatHistoryRequest) error {
	// Set default count if not provided
	if request.Count == 0 {
		request.Count = 50
	}

	err := validation.ValidateStructWithContext(ctx, request,
		validation.Field(&request.ChatJID, validation.Required),
		validation.Field(&request.Count, validation.Min(1), validation.Max(MaxRequestChatHistoryCount)),
	)

	if err != nil {
		return pkgError.ValidationError(err.Error())
	}

	return nil
}

func ValidateArchiveChat(ctx context.Context, request *domainChat.ArchiveChatRequest) error {
	err := validation.ValidateStructWithContext(ctx, request,
		validation.Field(&request.ChatJID, validation.Required),
	)

	if err != nil {
		return pkgError.ValidationError(err.Error())
	}

	return nil
}

var deletableChat = regexp.MustCompile(`^([1-9][0-9]{0,14}@s\.whatsapp\.net|[0-9]+@lid|[0-9]+(-[0-9]+)?@g\.us)$`)

func ValidateDeleteChat(ctx context.Context, request domainChat.DeleteChatRequest) error {
	if err := validation.ValidateStructWithContext(ctx, &request,
		validation.Field(&request.ChatJID, validation.Required, validation.Match(deletableChat)),
	); err != nil {
		return pkgError.ValidationError(err.Error())
	}
	return nil
}
