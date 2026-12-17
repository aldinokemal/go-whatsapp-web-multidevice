package validations

import (
	"context"
	"fmt"
	"math"
	"mime/multipart"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainSend "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/dustin/go-humanize"
	validation "github.com/go-ozzo/ozzo-validation/v4"
	"github.com/go-ozzo/ozzo-validation/v4/is"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
)

// ValidDurationValues contains WhatsApp's allowed disappearing message durations in seconds.
// 0 = no expiry/disabled, 86400 = 24 hours, 604800 = 7 days, 7776000 = 90 days.
var ValidDurationValues = []int{
	0,       // No expiry / disabled
	86400,   // 24 hours
	604800,  // 7 days
	7776000, // 90 days
}

// validateDuration validates that the duration pointer is nil or one of WhatsApp's standard values.
func validateDuration(dur *int) error {
	if dur == nil {
		return nil
	}
	for _, valid := range ValidDurationValues {
		if *dur == valid {
			return nil
		}
	}
	return pkgError.ValidationError(
		"duration must be one of: 0 (no expiry), 86400 (24h), 604800 (7d), 7776000 (90d)",
	)
}

// validateAllowReshare rejects allow_reshare outside a status post: the
// reshare eligibility flag only has meaning on status@broadcast.
func validateAllowReshare(allow bool, phone string) error {
	if allow && strings.TrimSpace(phone) != types.StatusBroadcastJID.String() {
		return pkgError.ValidationError("allow_reshare is only supported when phone is status@broadcast")
	}
	return nil
}

func isNewsletterPhone(phone string) bool {
	return strings.HasSuffix(phone, "@"+types.NewsletterServer)
}

// validatePhoneNumber validates that the phone number is in international format (not starting with 0)
func validatePhoneNumber(phone string) error {
	phoneNumber := strings.TrimSpace(phone)
	if phoneNumber == "" {
		return pkgError.ValidationError("phone number cannot be empty")
	}

	// Remove + prefix if present for validation
	if len(phoneNumber) > 0 && phoneNumber[0] == '+' {
		phoneNumber = phoneNumber[1:]
	}
	if phoneNumber == "" {
		return pkgError.ValidationError("phone number cannot be empty")
	}

	// Check if phone number starts with 0 (indicating local format)
	if len(phoneNumber) > 0 && phoneNumber[0] == '0' {
		return pkgError.ValidationError("phone number must be in international format (should not start with 0). For Indonesian numbers, use 62xxx format instead of 08xxx")
	}

	return nil
}

var statusColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func ValidateSendMessage(ctx context.Context, request domainSend.MessageRequest) error {
	err := validation.ValidateStructWithContext(ctx, &request,
		validation.Field(&request.Phone, validation.Required),
		validation.Field(&request.Message, validation.Required),
	)

	if err != nil {
		return pkgError.ValidationError(err.Error())
	}

	// Custom validation for phone number format
	if err := validatePhoneNumber(request.Phone); err != nil {
		return err
	}

	// Custom validation for optional Duration
	if err := validateDuration(request.Duration); err != nil {
		return err
	}

	if err := validateAllowReshare(request.AllowReshare, request.Phone); err != nil {
		return err
	}

	if request.BackgroundColor != "" || request.TextColor != "" || request.Font != "" {
		if strings.TrimSpace(request.Phone) != types.StatusBroadcastJID.String() {
			return pkgError.ValidationError("text styling requires phone status@broadcast")
		}
		for _, color := range []string{request.BackgroundColor, request.TextColor} {
			if color != "" && !statusColor.MatchString(color) {
				return pkgError.ValidationError("status colors must use #RRGGBB")
			}
		}
		if _, ok := waE2E.ExtendedTextMessage_FontType_value[strings.ToUpper(request.Font)]; request.Font != "" && !ok {
			return pkgError.ValidationError("unknown status font")
		}
	}

	return validateMentions(request.Mentions)
}

// validateMentions checks explicit (ghost) mentions; "@everyone" is a keyword, not a phone.
func validateMentions(mentions []string) error {
	for _, mention := range mentions {
		if mention == "@everyone" {
			continue
		}
		if err := validatePhoneNumber(mention); err != nil {
			return pkgError.ValidationError(fmt.Sprintf("mention %s: phone number must be in international format", mention))
		}
	}
	return nil
}

// Only accept URLs the media and preview HTTP clients can fetch. Address
// and redirect checks still happen at download time, including scheduled sends.
var httpURL = validation.NewStringRuleWithError(func(raw string) bool {
	if is.URL.Validate(raw) != nil {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && u.Host != "" && (u.Scheme == "https" || (u.Scheme == "http" && u.User == nil))
}, is.ErrURL)

func validateMediaSource(kind string, file *multipart.FileHeader, rawURL *string) error {
	if rawURL != nil && *rawURL != "" {
		if file != nil {
			return pkgError.ValidationError(fmt.Sprintf("cannot provide both %s file and %sURL", kind, kind))
		}
		if err := httpURL.Validate(*rawURL); err != nil {
			return pkgError.ValidationError(kind + "URL must be a valid URL")
		}
		return nil
	}
	if file == nil {
		return pkgError.ValidationError(fmt.Sprintf("either %s or %sURL must be provided", kind, kind))
	}
	maxSize := config.MediaUploadLimit(strings.ToLower(kind))
	if file.Size > maxSize {
		if kind == "Sticker" {
			return pkgError.ValidationError("sticker exceeds the configured image size limit")
		}
		return pkgError.ValidationError(fmt.Sprintf("%s exceeds the configured size limit of %s", kind, humanize.Bytes(uint64(maxSize))))
	}
	return nil
}

func validateImageSource(file *multipart.FileHeader, rawURL *string) error {
	if err := validateMediaSource("Image", file, rawURL); err != nil {
		return err
	}

	if file != nil {
		availableMimes := map[string]bool{
			"image/jpeg": true,
			"image/jpg":  true,
			"image/png":  true,
		}

		if !availableMimes[file.Header.Get("Content-Type")] {
			return pkgError.ValidationError("your image is not allowed. please use jpg/jpeg/png")
		}
	}
	return nil
}

func ValidateSendImage(ctx context.Context, request domainSend.ImageRequest) error {
	err := validation.ValidateStructWithContext(ctx, &request,
		validation.Field(&request.Phone, validation.Required),
	)

	if err != nil {
		return pkgError.ValidationError(err.Error())
	}

	// Custom validation for phone number format
	if err := validatePhoneNumber(request.Phone); err != nil {
		return err
	}

	if err := validateImageSource(request.Image, request.ImageURL); err != nil {
		return err
	}

	// Validate duration
	if err := validateDuration(request.Duration); err != nil {
		return err
	}

	if err := validateAllowReshare(request.AllowReshare, request.Phone); err != nil {
		return err
	}

	return validateMentions(request.Mentions)
}

func ValidateSendSticker(ctx context.Context, request domainSend.StickerRequest) error {
	err := validation.ValidateStructWithContext(ctx, &request,
		validation.Field(&request.Phone, validation.Required),
	)

	if err != nil {
		return pkgError.ValidationError(err.Error())
	}

	// Custom validation for phone number format
	if err := validatePhoneNumber(request.Phone); err != nil {
		return err
	}

	if err := validateMediaSource("Sticker", request.Sticker, request.StickerURL); err != nil {
		return err
	}

	if request.Sticker != nil {
		availableMimes := map[string]bool{
			"image/jpeg": true,
			"image/jpg":  true,
			"image/png":  true,
			"image/webp": true, // Also accept WebP directly
			"image/gif":  true, // Support GIF for animated stickers
		}

		if !availableMimes[request.Sticker.Header.Get("Content-Type")] {
			return pkgError.ValidationError("your sticker is not allowed. please use jpg/jpeg/png/webp/gif")
		}
	}

	// Validate duration
	if err := validateDuration(request.Duration); err != nil {
		return err
	}

	return nil
}

func ValidateSendFile(ctx context.Context, request domainSend.FileRequest) error {
	err := validation.ValidateStructWithContext(ctx, &request,
		validation.Field(&request.Phone, validation.Required),
	)

	if err != nil {
		return pkgError.ValidationError(err.Error())
	}

	// Custom validation for phone number format
	if err := validatePhoneNumber(request.Phone); err != nil {
		return err
	}

	if err := validateMediaSource("File", request.File, request.FileURL); err != nil {
		return err
	}

	if err := validateDuration(request.Duration); err != nil {
		return err
	}

	return validateMentions(request.Mentions)
}

func validateVideoSource(file *multipart.FileHeader, rawURL *string) error {
	if err := validateMediaSource("Video", file, rawURL); err != nil {
		return err
	}

	if file != nil {
		availableMimes := map[string]bool{
			"video/mp4":        true,
			"video/x-matroska": true,
			"video/avi":        true,
			"video/x-msvideo":  true,
		}

		if !availableMimes[file.Header.Get("Content-Type")] {
			return pkgError.ValidationError("your video type is not allowed. please use mp4/mkv/avi/x-msvideo")
		}
	}
	return nil
}

func ValidateSendVideo(ctx context.Context, request domainSend.VideoRequest) error {
	// Validate common required fields
	err := validation.ValidateStructWithContext(ctx, &request,
		validation.Field(&request.Phone, validation.Required),
	)

	if err != nil {
		return pkgError.ValidationError(err.Error())
	}

	// Custom validation for phone number format
	if err := validatePhoneNumber(request.Phone); err != nil {
		return err
	}

	if err := validateVideoSource(request.Video, request.VideoURL); err != nil {
		return err
	}

	// Video notes have no caption, view-once or GIF rendering. whatsmeow gives
	// PTV no media type, which channels and the status sender-key path need.
	if request.AsNote {
		if request.Caption != "" || request.ViewOnce || request.GifPlayback {
			return pkgError.ValidationError("as_note cannot be combined with caption, view_once or gif_playback")
		}
		if phone := strings.TrimSpace(request.Phone); isNewsletterPhone(phone) || phone == types.StatusBroadcastJID.String() {
			return pkgError.ValidationError("as_note is not supported for channels or status")
		}
	}

	if err := validateDuration(request.Duration); err != nil {
		return err
	}

	if err := validateAllowReshare(request.AllowReshare, request.Phone); err != nil {
		return err
	}

	return validateMentions(request.Mentions)
}

func ValidateSendContact(ctx context.Context, request domainSend.ContactRequest) error {
	// Exactly one shape: contact_name and contact_phone, or the contacts list.
	single := len(request.Contacts) == 0
	err := validation.ValidateStructWithContext(ctx, &request,
		validation.Field(&request.Phone, validation.Required),
		validation.Field(&request.ContactPhone, validation.When(single, validation.Required).Else(validation.Empty)),
		validation.Field(&request.ContactName, validation.When(single, validation.Required).Else(validation.Empty)),
	)

	if err != nil {
		return pkgError.ValidationError(err.Error())
	}

	// Custom validation for phone number format
	if err := validatePhoneNumber(request.Phone); err != nil {
		return err
	}

	// Custom validation for contact phone number format
	if single {
		if err := validatePhoneNumber(request.ContactPhone); err != nil {
			return pkgError.ValidationError("contact " + err.Error())
		}
	}
	// Channels accept a single vcard but not a contact_array (Baileys NEWSLETTER_MEDIA_TYPES).
	if len(request.Contacts) > 1 && isNewsletterPhone(strings.TrimSpace(request.Phone)) {
		return pkgError.ValidationError("contacts with more than one entry are not supported for channels")
	}
	for i, contact := range request.Contacts {
		if strings.TrimSpace(contact.Name) == "" {
			return pkgError.ValidationError(fmt.Sprintf("contacts[%d].name: cannot be blank", i))
		}
		if err := validatePhoneNumber(contact.Phone); err != nil {
			return pkgError.ValidationError(fmt.Sprintf("contacts[%d].phone: %s", i, err.Error()))
		}
	}

	if err := validateDuration(request.Duration); err != nil {
		return err
	}

	return nil
}

func ValidateSendLink(ctx context.Context, request domainSend.LinkRequest) error {
	err := validation.ValidateStructWithContext(ctx, &request,
		validation.Field(&request.Phone, validation.Required),
		validation.Field(&request.Link, validation.Required, httpURL),
		validation.Field(&request.PreviewTitle, validation.RuneLength(0, 512)),
		validation.Field(&request.PreviewDescription, validation.RuneLength(0, 2048)),
		validation.Field(&request.PreviewThumbnailURL, httpURL),
		validation.Field(&request.Caption, validation.Required),
	)

	if err != nil {
		return pkgError.ValidationError(err.Error())
	}

	// Custom validation for phone number format
	if err := validatePhoneNumber(request.Phone); err != nil {
		return err
	}

	if err := validateDuration(request.Duration); err != nil {
		return err
	}

	return nil
}

func ValidateSendLocation(ctx context.Context, request domainSend.LocationRequest) error {
	err := validation.ValidateStructWithContext(ctx, &request,
		validation.Field(&request.Phone, validation.Required),
		validation.Field(&request.Latitude, validation.Required, is.Latitude),
		validation.Field(&request.Longitude, validation.Required, is.Longitude),
	)

	if err != nil {
		return pkgError.ValidationError(err.Error())
	}

	// Custom validation for phone number format
	if err := validatePhoneNumber(request.Phone); err != nil {
		return err
	}

	if err := validateDuration(request.Duration); err != nil {
		return err
	}

	return nil
}

func ValidateSendAudio(ctx context.Context, request domainSend.AudioRequest) error {
	err := validation.ValidateStructWithContext(ctx, &request,
		validation.Field(&request.Phone, validation.Required),
	)

	if err != nil {
		return pkgError.ValidationError(err.Error())
	}

	// Custom validation for phone number format
	if err := validatePhoneNumber(request.Phone); err != nil {
		return err
	}

	if err := validateMediaSource("Audio", request.Audio, request.AudioURL); err != nil {
		return err
	}

	if request.Audio != nil {
		availableMimes := []string{
			"audio/aac", "audio/amr", "audio/flac", "audio/m4a", "audio/m4r",
			"audio/mp3", "audio/mp4", "audio/mpeg", "audio/ogg", "audio/vnd.wav",
			"audio/vnd.wave", "audio/wav", "audio/wave", "audio/wma", "audio/x-ms-wma",
			"audio/x-pn-wav", "audio/x-wav",
		}
		if !slices.Contains(availableMimes, request.Audio.Header.Get("Content-Type")) {
			return pkgError.ValidationError(fmt.Sprintf("your audio type is not allowed. please use (%s,)", strings.Join(availableMimes, ",")))
		}
	}

	if err := validateDuration(request.Duration); err != nil {
		return err
	}

	return nil
}

func ValidateSendPoll(ctx context.Context, request domainSend.PollRequest) error {
	// Validate options first to ensure it is not blank before validating MaxAnswer
	if len(request.Options) == 0 {
		return pkgError.ValidationError("options: cannot be blank.")
	}
	if request.MaxAnswer > 0 && uint64(request.MaxAnswer) > uint64(math.MaxUint32) {
		return pkgError.ValidationError(fmt.Sprintf("max_answer: must be no greater than %d.", uint64(math.MaxUint32)))
	}

	err := validation.ValidateStructWithContext(ctx, &request,
		validation.Field(&request.Phone, validation.Required),
		validation.Field(&request.Question, validation.Required),

		validation.Field(&request.Options, validation.Each(validation.Required)),

		validation.Field(&request.MaxAnswer, validation.Required),
		validation.Field(&request.MaxAnswer, validation.Min(1)),
		validation.Field(&request.MaxAnswer, validation.Max(len(request.Options))),
	)

	if err != nil {
		return pkgError.ValidationError(err.Error())
	}

	// Custom validation for phone number format
	if err := validatePhoneNumber(request.Phone); err != nil {
		return err
	}

	if err := validateDuration(request.Duration); err != nil {
		return err
	}

	// validate options should be unique each other
	uniqueOptions := make(map[string]bool)
	for _, option := range request.Options {
		if _, ok := uniqueOptions[option]; ok {
			return pkgError.ValidationError("options should be unique")
		}
		uniqueOptions[option] = true
	}

	return nil
}

func ValidateSendPresence(ctx context.Context, request domainSend.PresenceRequest) error {
	err := validation.ValidateStructWithContext(ctx, &request,
		validation.Field(&request.Type, validation.In("available", "unavailable")),
	)

	if err != nil {
		return pkgError.ValidationError(err.Error())
	}

	return nil
}

func ValidateSendChatPresence(ctx context.Context, request domainSend.ChatPresenceRequest) error {
	err := validation.ValidateStructWithContext(ctx, &request,
		validation.Field(&request.Phone, validation.Required),
		validation.Field(&request.Action, validation.Required, validation.In("start", "stop", "recording")),
	)

	if err != nil {
		return pkgError.ValidationError(err.Error())
	}

	// Custom validation for phone number format
	if err := validatePhoneNumber(request.Phone); err != nil {
		return err
	}

	return nil
}

func ValidateForwardMessage(ctx context.Context, request domainSend.ForwardRequest) error {
	err := validation.ValidateStructWithContext(ctx, &request,
		validation.Field(&request.MessageID, validation.Required),
		validation.Field(&request.Phone, validation.Required),
	)

	if err != nil {
		return pkgError.ValidationError(err.Error())
	}

	if err := validatePhoneNumber(request.Phone); err != nil {
		return err
	}

	if err := validateDuration(request.Duration); err != nil {
		return err
	}

	return nil
}
