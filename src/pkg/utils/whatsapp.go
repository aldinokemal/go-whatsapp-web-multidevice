package utils

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/sirupsen/logrus"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/socket"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"go.mau.fi/whatsmeow/util/cbcutil"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/mediastore"
	"go.mau.fi/whatsmeow"
)

var knownDocumentMIMEByExtension = map[string]string{
	".doc":  "application/msword",
	".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	".xls":  "application/vnd.ms-excel",
	".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	".ppt":  "application/vnd.ms-powerpoint",
	".pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
}

var knownDocumentExtensionByMIME map[string]string

func init() {
	knownDocumentExtensionByMIME = make(map[string]string, len(knownDocumentMIMEByExtension))
	for ext, mimeType := range knownDocumentMIMEByExtension {
		knownDocumentExtensionByMIME[strings.ToLower(mimeType)] = ext
	}
}

func resolveKnownDocumentMIME(ext string) (string, bool) {
	ext = strings.ToLower(ext)
	if !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}
	mimeType, ok := knownDocumentMIMEByExtension[ext]
	return mimeType, ok
}

func resolveKnownDocumentExtension(mimeType string) (string, bool) {
	ext, ok := knownDocumentExtensionByMIME[strings.ToLower(mimeType)]
	return ext, ok
}

// ExtractPhoneFromVCard returns the first phone number found in a vCard's TEL field.
func ExtractPhoneFromVCard(vcard string) string {
	if vcard == "" {
		return ""
	}

	normalized := strings.ReplaceAll(vcard, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")

	var lines []string
	var current strings.Builder
	for _, rawLine := range strings.Split(normalized, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if strings.HasPrefix(rawLine, " ") || strings.HasPrefix(rawLine, "\t") {
			if current.Len() > 0 {
				current.WriteString(line)
			}
			continue
		}
		if current.Len() > 0 {
			lines = append(lines, current.String())
			current.Reset()
		}
		current.WriteString(line)
	}
	if current.Len() > 0 {
		lines = append(lines, current.String())
	}

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if !isVCardTelProperty(line) {
			continue
		}
		if idx := strings.LastIndex(line, ":"); idx >= 0 {
			return strings.TrimSpace(line[idx+1:])
		}
	}
	return ""
}

// isVCardTelProperty reports whether a vCard content line is a TEL property.
// vCard allows any property name to carry a group prefix, and iOS exports every
// phone that way ("item1.TEL;waid=...:+55 11 99999-0006"), so the group is
// dropped before comparing the name.
func isVCardTelProperty(line string) bool {
	name := line
	if idx := strings.IndexAny(name, ";:"); idx >= 0 {
		name = name[:idx]
	}
	if idx := strings.LastIndex(name, "."); idx >= 0 {
		name = name[idx+1:]
	}
	return strings.EqualFold(strings.TrimSpace(name), "TEL")
}

// FormatLocationSummary builds a one-liner for an incoming location or live-location pin.
// The maps link is always included so content is never empty for coordinate-only pins.
// name and address are optional prefixes.
func FormatLocationSummary(name, address string, lat, long float64) string {
	var parts []string
	if n := strings.TrimSpace(name); n != "" {
		parts = append(parts, n)
	}
	if a := strings.TrimSpace(address); a != "" {
		parts = append(parts, a)
	}
	mapsLink := fmt.Sprintf("https://maps.google.com/?q=%g,%g", lat, long)
	parts = append(parts, mapsLink)
	return strings.Join(parts, " — ")
}

// FormatContactSummary builds a one-liner for a shared contact card.
// Pass plural=true for ContactsArrayMessage to use the "Contacts" prefix.
func FormatContactSummary(name, phone string, plural bool) string {
	name = strings.TrimSpace(name)
	phone = strings.TrimSpace(phone)

	prefix := "Contact"
	if plural {
		prefix = "Contacts"
	}
	switch {
	case name != "" && phone != "":
		return fmt.Sprintf("%s: %s (%s)", prefix, name, phone)
	case name != "":
		return prefix + ": " + name
	case phone != "":
		return prefix + ": " + phone
	default:
		return prefix + " shared"
	}
}

// KnownDocumentMIMEByExtension returns a known MIME type for a given Office document extension.
func KnownDocumentMIMEByExtension(ext string) (string, bool) {
	return resolveKnownDocumentMIME(ext)
}

// knownMediaExtensionByMIME pins the extension of common WhatsApp media types
// that the lookups below get wrong: without a MIME database (the Alpine image)
// the subtype fallback turns audio/mpeg into ".mpeg" and audio/mp4 into ".mp4",
// and with one ExtensionsByType's sorted first match is ".m2a" or ".m4v".
var knownMediaExtensionByMIME = map[string]string{
	"audio/amr-wb": ".awb",
	"audio/mpeg":   ".mp3",
	"audio/mp4":    ".m4a",
	"video/mp4":    ".mp4",
}

func determineMediaExtension(originalFilename, mimeType string) string {
	if originalFilename != "" {
		if ext := filepath.Ext(originalFilename); ext != "" {
			return ext
		}
	}

	if idx := strings.Index(mimeType, ";"); idx >= 0 {
		mimeType = strings.TrimSpace(mimeType[:idx])
	}

	if ext, ok := resolveKnownDocumentExtension(mimeType); ok {
		return ext
	}

	if ext, ok := knownMediaExtensionByMIME[strings.ToLower(mimeType)]; ok {
		return ext
	}

	if ext, err := mime.ExtensionsByType(mimeType); err == nil && len(ext) > 0 {
		return ext[0]
	}

	if parts := strings.Split(mimeType, "/"); len(parts) > 1 {
		return "." + parts[len(parts)-1]
	}

	return ""
}

// ExtractMessageTextFromProto extracts text content from a WhatsApp proto message
func ExtractMessageTextFromProto(msg *waE2E.Message) string {
	if msg == nil {
		return ""
	}

	// History sync passes raw messages, still inside the ephemeral/view-once
	// wrappers that whatsmeow strips from live events.
	msg = UnwrapMessage(msg)

	// Check for regular text message
	if text := msg.GetConversation(); text != "" {
		return text
	}

	// Check for extended text message (with link preview, etc.)
	if extendedText := msg.GetExtendedTextMessage(); extendedText != nil {
		if t := extendedText.GetText(); t != "" {
			return t
		}
		// Fall back to the matched URL text when the text field is empty
		// (e.g., pure link-preview messages with no accompanying caption).
		if m := extendedText.GetMatchedText(); m != "" {
			return m
		}
	}

	// Check for image with caption
	if img := msg.GetImageMessage(); img != nil && img.GetCaption() != "" {
		return img.GetCaption()
	}

	// Check for video with caption
	if vid := msg.GetVideoMessage(); vid != nil && vid.GetCaption() != "" {
		return vid.GetCaption()
	}

	// Check for document with caption
	if doc := msg.GetDocumentMessage(); doc != nil && doc.GetCaption() != "" {
		return doc.GetCaption()
	}

	// Check for a private group invite with caption
	if invite := msg.GetGroupInviteMessage(); invite != nil && invite.GetCaption() != "" {
		return invite.GetCaption()
	}

	// Check for business messages (template, interactive, buttons, list,
	// product, order) and the button/list replies to them
	if text := extractBusinessMessageText(msg); text != "" {
		return text
	}

	// Check for shared contact card
	if contact := msg.GetContactMessage(); contact != nil {
		return FormatContactSummary(contact.GetDisplayName(), ExtractPhoneFromVCard(contact.GetVcard()), false)
	}

	// Check for shared multiple contact cards
	if contactsArray := msg.GetContactsArrayMessage(); contactsArray != nil {
		if contacts := contactsArray.GetContacts(); len(contacts) > 0 && contacts[0] != nil {
			first := contacts[0]
			return FormatContactSummary(first.GetDisplayName(), ExtractPhoneFromVCard(first.GetVcard()), true)
		}
		return "Contacts shared"
	}

	// Check for location pin
	if loc := msg.GetLocationMessage(); loc != nil {
		return FormatLocationSummary(loc.GetName(), loc.GetAddress(), loc.GetDegreesLatitude(), loc.GetDegreesLongitude())
	}

	// Check for live location
	if live := msg.GetLiveLocationMessage(); live != nil {
		return FormatLocationSummary(live.GetCaption(), "", live.GetDegreesLatitude(), live.GetDegreesLongitude())
	}

	return ""
}

// ExtractPollCreationMessage returns the poll creation payload regardless of
// which versioned Message field WhatsApp used. V4 is a FutureProofMessage
// wrapper whose inner message carries the actual poll creation.
func ExtractPollCreationMessage(msg *waE2E.Message) (*waE2E.PollCreationMessage, string) {
	msg = UnwrapMessage(msg)
	if msg == nil {
		return nil, ""
	}

	switch {
	case msg.GetPollCreationMessage() != nil:
		return msg.GetPollCreationMessage(), "v1"
	case msg.GetPollCreationMessageV2() != nil:
		return msg.GetPollCreationMessageV2(), "v2"
	case msg.GetPollCreationMessageV3() != nil:
		return msg.GetPollCreationMessageV3(), "v3"
	case msg.GetPollCreationMessageV4().GetMessage() != nil:
		inner, _ := ExtractPollCreationMessage(msg.GetPollCreationMessageV4().GetMessage())
		return inner, "v4"
	case msg.GetPollCreationMessageV5() != nil:
		return msg.GetPollCreationMessageV5(), "v5"
	case msg.GetPollCreationMessageV6() != nil:
		return msg.GetPollCreationMessageV6(), "v6"
	default:
		return nil, ""
	}
}

// ExtractMediaCaption extracts caption text from media messages (image, video, document, PTV) and group invites.
func ExtractMediaCaption(msg *waE2E.Message) string {
	if msg == nil {
		return ""
	}
	if img := msg.GetImageMessage(); img != nil {
		return img.GetCaption()
	}
	if vid := msg.GetVideoMessage(); vid != nil {
		return vid.GetCaption()
	}
	if doc := msg.GetDocumentMessage(); doc != nil {
		return doc.GetCaption()
	}
	if ptv := msg.GetPtvMessage(); ptv != nil {
		return ptv.GetCaption()
	}
	return msg.GetGroupInviteMessage().GetCaption()
}

// ExtractMediaInfo extracts media information from a WhatsApp message
func ExtractMediaInfo(msg *waE2E.Message) (mediaType string, filename string, mediaURL string, directPath string, mediaKey []byte, fileSHA256 []byte, fileEncSHA256 []byte, fileLength uint64) {
	if msg == nil {
		return "", "", "", "", nil, nil, nil, 0
	}

	// Unwrap like ExtractMessageTextFromProto, so a wrapped captioned media
	// message is never stored as caption-only text.
	msg = UnwrapMessage(msg)

	// Check for image message
	if img := msg.GetImageMessage(); img != nil {
		filename = GenerateMediaFilename("image", "jpg", img.GetCaption())
		return "image", filename,
			img.GetURL(), img.GetDirectPath(), img.GetMediaKey(), img.GetFileSHA256(),
			img.GetFileEncSHA256(), img.GetFileLength()
	}

	// Check for video message
	if vid := msg.GetVideoMessage(); vid != nil {
		filename = GenerateMediaFilename("video", "mp4", vid.GetCaption())
		return "video", filename,
			vid.GetURL(), vid.GetDirectPath(), vid.GetMediaKey(), vid.GetFileSHA256(),
			vid.GetFileEncSHA256(), vid.GetFileLength()
	}

	// Check for PTV (video note) message - circular video messages
	if ptv := msg.GetPtvMessage(); ptv != nil {
		filename = GenerateMediaFilename("video_note", "mp4", ptv.GetCaption())
		return "video_note", filename,
			ptv.GetURL(), ptv.GetDirectPath(), ptv.GetMediaKey(), ptv.GetFileSHA256(),
			ptv.GetFileEncSHA256(), ptv.GetFileLength()
	}

	// Check for audio message
	if aud := msg.GetAudioMessage(); aud != nil {
		extension := "ogg"
		if aud.GetPTT() {
			extension = "ogg" // Voice notes are typically ogg
		}
		filename = GenerateMediaFilename("audio", extension, "")
		return "audio", filename,
			aud.GetURL(), aud.GetDirectPath(), aud.GetMediaKey(), aud.GetFileSHA256(),
			aud.GetFileEncSHA256(), aud.GetFileLength()
	}

	// Check for document message
	if doc := msg.GetDocumentMessage(); doc != nil {
		filename = doc.GetFileName()
		if filename == "" {
			filename = GenerateMediaFilename("document", "", doc.GetTitle())
		}
		return "document", filename,
			doc.GetURL(), doc.GetDirectPath(), doc.GetMediaKey(), doc.GetFileSHA256(),
			doc.GetFileEncSHA256(), doc.GetFileLength()
	}

	// Check for sticker message
	if sticker := msg.GetStickerMessage(); sticker != nil {
		filename = GenerateMediaFilename("sticker", "webp", "")
		return "sticker", filename,
			sticker.GetURL(), sticker.GetDirectPath(), sticker.GetMediaKey(), sticker.GetFileSHA256(),
			sticker.GetFileEncSHA256(), sticker.GetFileLength()
	}

	return "", "", "", "", nil, nil, nil, 0
}

// ResolveMediaDirectPath returns storedDirectPath, or derives a direct path
// from legacy rows that only persisted the full WhatsApp media URL.
func ResolveMediaDirectPath(storedDirectPath, mediaURL string) string {
	storedDirectPath = strings.TrimSpace(storedDirectPath)
	if storedDirectPath != "" {
		return storedDirectPath
	}

	mediaURL = strings.TrimSpace(mediaURL)
	if mediaURL == "" {
		return ""
	}

	parsed, err := url.Parse(mediaURL)
	if err != nil {
		return ""
	}
	requestURI := parsed.RequestURI()
	if strings.HasPrefix(requestURI, "/") {
		return requestURI
	}
	return ""
}

// ErrUnsupportedForwardType is returned when a stored message cannot be rebuilt for forward-by-ID.
const ErrUnsupportedForwardType = "unsupported message type for forward"

// ForwardBuildOptions controls proto rebuild for forward-by-ID sends.
type ForwardBuildOptions struct {
	Duration *int
	Upload   *whatsmeow.UploadResponse
	MimeType string
}

var forwardableMediaTypes = map[string]struct{}{
	"image":      {},
	"video":      {},
	"video_note": {},
	"audio":      {},
	"ptt":        {},
	"document":   {},
	"sticker":    {},
}

// SentLocationPrefix marks the text summary stored by SendLocation.
const SentLocationPrefix = "📍 "

// IsForwardableStorageMessage reports whether a stored row can be forwarded by ID.
func IsForwardableStorageMessage(message *domainChatStorage.Message) bool {
	if message == nil || message.MediaType != "" {
		return IsForwardMediaMessage(message)
	}
	text := strings.TrimSpace(message.Content)
	if text == "" || strings.HasPrefix(text, "Contact:") || strings.HasPrefix(text, "Contacts:") {
		return false
	}
	if strings.Contains(text, "https://maps.google.com/?q=") {
		// A sent pin can contain a Maps link in its name or address.
		return message.IsFromMe && strings.HasPrefix(text, SentLocationPrefix)
	}
	return true
}

// IsForwardMediaMessage reports whether the stored row represents forwardable media (not plain text).
func IsForwardMediaMessage(message *domainChatStorage.Message) bool {
	if message == nil {
		return false
	}
	_, ok := forwardableMediaTypes[message.MediaType]
	return ok
}

func newForwardContextInfo(duration *int) *waE2E.ContextInfo {
	ci := &waE2E.ContextInfo{
		IsForwarded:     proto.Bool(true),
		ForwardingScore: proto.Uint32(100),
	}
	if duration != nil && *duration > 0 {
		ci.Expiration = proto.Uint32(uint32(*duration))
	}
	return ci
}

// defaultForwardMimeType returns a mime type for stored media whose original
// mime type was not persisted.
func defaultForwardMimeType(message *domainChatStorage.Message) string {
	switch message.MediaType {
	case "audio":
		return "audio/mpeg"
	case "ptt":
		return "audio/ogg; codecs=opus"
	}
	return defaultStoredMediaMimeType(message.MediaType, message.Filename)
}

// defaultStoredMediaMimeType returns a mime type for stored media whose
// original mime type was not persisted. Audio filenames are generated as .ogg
// regardless of their original format, so audio must be detected after download.
func defaultStoredMediaMimeType(mediaType, filename string) string {
	switch mediaType {
	case "image":
		return "image/jpeg"
	case "video", "video_note":
		return "video/mp4"
	case "sticker":
		return "image/webp"
	case "document":
		ext := strings.ToLower(filepath.Ext(filename))
		if mimeType, ok := knownDocumentMIMEByExtension[ext]; ok {
			return mimeType
		}
		if mimeType := mime.TypeByExtension(ext); mimeType != "" {
			return mimeType
		}
		return "application/octet-stream"
	default:
		return ""
	}
}

// BuildForwardMessageFromStorage rebuilds a sendable WhatsApp proto from chat storage.
func BuildForwardMessageFromStorage(message *domainChatStorage.Message, opts ForwardBuildOptions) (*waE2E.Message, error) {
	if message == nil {
		return nil, fmt.Errorf("message is nil")
	}
	if !IsForwardableStorageMessage(message) {
		return nil, errors.New(ErrUnsupportedForwardType)
	}

	contextInfo := newForwardContextInfo(opts.Duration)

	if message.MediaType == "" {
		return &waE2E.Message{
			ExtendedTextMessage: &waE2E.ExtendedTextMessage{
				Text:        proto.String(message.Content),
				ContextInfo: contextInfo,
			},
		}, nil
	}

	var (
		mediaURL      string
		directPath    string
		mediaKey      []byte
		fileSHA256    []byte
		fileEncSHA256 []byte
		fileLength    uint64
	)

	if opts.Upload != nil {
		mediaURL = opts.Upload.URL
		directPath = opts.Upload.DirectPath
		mediaKey = opts.Upload.MediaKey
		fileSHA256 = opts.Upload.FileSHA256
		fileEncSHA256 = opts.Upload.FileEncSHA256
		fileLength = opts.Upload.FileLength
	} else {
		mediaURL = message.URL
		directPath = ResolveMediaDirectPath(message.DirectPath, message.URL)
		mediaKey = message.MediaKey
		fileSHA256 = message.FileSHA256
		fileEncSHA256 = message.FileEncSHA256
		fileLength = message.FileLength
		if directPath == "" && mediaURL == "" {
			return nil, fmt.Errorf("message %s has no media references", message.ID)
		}
	}

	caption := message.Content
	filename := message.Filename

	mimeType := opts.MimeType
	if mimeType == "" {
		mimeType = defaultForwardMimeType(message)
	}
	if message.MediaType == "ptt" && mimeType == "audio/ogg" {
		mimeType = "audio/ogg; codecs=opus"
	}

	switch message.MediaType {
	case "image":
		img := &waE2E.ImageMessage{
			URL:           proto.String(mediaURL),
			DirectPath:    proto.String(directPath),
			MediaKey:      mediaKey,
			FileSHA256:    fileSHA256,
			FileEncSHA256: fileEncSHA256,
			FileLength:    proto.Uint64(fileLength),
			Caption:       proto.String(caption),
			ContextInfo:   contextInfo,
		}
		if mimeType != "" {
			img.Mimetype = proto.String(mimeType)
		}
		return &waE2E.Message{ImageMessage: img}, nil
	case "video":
		vid := &waE2E.VideoMessage{
			URL:           proto.String(mediaURL),
			DirectPath:    proto.String(directPath),
			MediaKey:      mediaKey,
			FileSHA256:    fileSHA256,
			FileEncSHA256: fileEncSHA256,
			FileLength:    proto.Uint64(fileLength),
			Caption:       proto.String(caption),
			ContextInfo:   contextInfo,
		}
		if mimeType != "" {
			vid.Mimetype = proto.String(mimeType)
		}
		return &waE2E.Message{VideoMessage: vid}, nil
	case "video_note":
		ptv := &waE2E.VideoMessage{
			URL:           proto.String(mediaURL),
			DirectPath:    proto.String(directPath),
			MediaKey:      mediaKey,
			FileSHA256:    fileSHA256,
			FileEncSHA256: fileEncSHA256,
			FileLength:    proto.Uint64(fileLength),
			Caption:       proto.String(caption),
			ContextInfo:   contextInfo,
		}
		if mimeType != "" {
			ptv.Mimetype = proto.String(mimeType)
		}
		return &waE2E.Message{PtvMessage: ptv}, nil
	case "audio", "ptt":
		aud := &waE2E.AudioMessage{
			URL:           proto.String(mediaURL),
			DirectPath:    proto.String(directPath),
			MediaKey:      mediaKey,
			FileSHA256:    fileSHA256,
			FileEncSHA256: fileEncSHA256,
			FileLength:    proto.Uint64(fileLength),
			ContextInfo:   contextInfo,
		}
		if message.MediaType == "ptt" {
			aud.PTT = proto.Bool(true)
		}
		if mimeType != "" {
			aud.Mimetype = proto.String(mimeType)
		}
		return &waE2E.Message{AudioMessage: aud}, nil
	case "document":
		doc := &waE2E.DocumentMessage{
			URL:           proto.String(mediaURL),
			DirectPath:    proto.String(directPath),
			MediaKey:      mediaKey,
			FileSHA256:    fileSHA256,
			FileEncSHA256: fileEncSHA256,
			FileLength:    proto.Uint64(fileLength),
			FileName:      proto.String(filename),
			Caption:       proto.String(caption),
			ContextInfo:   contextInfo,
		}
		if mimeType != "" {
			doc.Mimetype = proto.String(mimeType)
		}
		return &waE2E.Message{DocumentMessage: doc}, nil
	case "sticker":
		sticker := &waE2E.StickerMessage{
			URL:           proto.String(mediaURL),
			DirectPath:    proto.String(directPath),
			MediaKey:      mediaKey,
			FileSHA256:    fileSHA256,
			FileEncSHA256: fileEncSHA256,
			FileLength:    proto.Uint64(fileLength),
			ContextInfo:   contextInfo,
		}
		if mimeType != "" {
			sticker.Mimetype = proto.String(mimeType)
		}
		return &waE2E.Message{StickerMessage: sticker}, nil
	default:
		return nil, errors.New(ErrUnsupportedForwardType)
	}
}

// BuildDownloadableMessage reconstructs a whatsmeow downloadable media proto
// from stored chat media metadata.
func BuildDownloadableMessage(mediaType, mediaURL, directPath, filename string, mediaKey, fileSHA256, fileEncSHA256 []byte, fileLength uint64) (whatsmeow.DownloadableMessage, error) {
	resolvedDirectPath := ResolveMediaDirectPath(directPath, mediaURL)
	// Audio MIME is left unknown until ExtractMedia has the decrypted bytes.
	mimeType := proto.String(defaultStoredMediaMimeType(mediaType, filename))

	switch mediaType {
	case "image":
		return &waE2E.ImageMessage{
			URL:           proto.String(mediaURL),
			DirectPath:    proto.String(resolvedDirectPath),
			MediaKey:      mediaKey,
			FileSHA256:    fileSHA256,
			FileEncSHA256: fileEncSHA256,
			FileLength:    proto.Uint64(fileLength),
			Mimetype:      mimeType,
		}, nil
	case "video", "video_note":
		return &waE2E.VideoMessage{
			URL:           proto.String(mediaURL),
			DirectPath:    proto.String(resolvedDirectPath),
			MediaKey:      mediaKey,
			FileSHA256:    fileSHA256,
			FileEncSHA256: fileEncSHA256,
			FileLength:    proto.Uint64(fileLength),
			Mimetype:      mimeType,
		}, nil
	case "audio", "ptt":
		return &waE2E.AudioMessage{
			URL:           proto.String(mediaURL),
			DirectPath:    proto.String(resolvedDirectPath),
			MediaKey:      mediaKey,
			FileSHA256:    fileSHA256,
			FileEncSHA256: fileEncSHA256,
			FileLength:    proto.Uint64(fileLength),
			Mimetype:      mimeType,
		}, nil
	case "document":
		return &waE2E.DocumentMessage{
			URL:           proto.String(mediaURL),
			DirectPath:    proto.String(resolvedDirectPath),
			MediaKey:      mediaKey,
			FileSHA256:    fileSHA256,
			FileEncSHA256: fileEncSHA256,
			FileLength:    proto.Uint64(fileLength),
			Mimetype:      mimeType,
			FileName:      proto.String(filename),
		}, nil
	case "sticker":
		return &waE2E.StickerMessage{
			URL:           proto.String(mediaURL),
			DirectPath:    proto.String(resolvedDirectPath),
			MediaKey:      mediaKey,
			FileSHA256:    fileSHA256,
			FileEncSHA256: fileEncSHA256,
			FileLength:    proto.Uint64(fileLength),
			Mimetype:      mimeType,
		}, nil
	default:
		return nil, fmt.Errorf("unsupported media type: %s", mediaType)
	}
}

// BuildStoredDownloadableMessage builds the whatsmeow media message for a
// stored row, downloading from directPath.
func BuildStoredDownloadableMessage(message *domainChatStorage.Message, directPath string) (whatsmeow.DownloadableMessage, error) {
	return BuildDownloadableMessage(
		message.MediaType,
		message.URL,
		directPath,
		message.Filename,
		message.MediaKey,
		message.FileSHA256,
		message.FileEncSHA256,
		message.FileLength,
	)
}

// Keep deterministic precedence even for a malformed message with several
// content fields. A present field with no context still wins.
type contextGetter func(*waE2E.Message) (*waE2E.ContextInfo, bool)

func contextOf[T interface {
	comparable
	GetContextInfo() *waE2E.ContextInfo
}](get func(*waE2E.Message) T) contextGetter {
	return func(msg *waE2E.Message) (*waE2E.ContextInfo, bool) {
		var absent T
		part := get(msg)
		if part == absent {
			return nil, false
		}
		return part.GetContextInfo(), true
	}
}

var messageContextGetters = [...]contextGetter{
	contextOf((*waE2E.Message).GetExtendedTextMessage),
	contextOf((*waE2E.Message).GetImageMessage),
	contextOf((*waE2E.Message).GetVideoMessage),
	contextOf((*waE2E.Message).GetAudioMessage),
	contextOf((*waE2E.Message).GetDocumentMessage),
	contextOf((*waE2E.Message).GetStickerMessage),
	contextOf((*waE2E.Message).GetContactMessage),
	contextOf((*waE2E.Message).GetLocationMessage),
	contextOf((*waE2E.Message).GetPtvMessage),
	contextOf((*waE2E.Message).GetLiveLocationMessage),
	contextOf((*waE2E.Message).GetInteractiveMessage),
	contextOf((*waE2E.Message).GetButtonsResponseMessage),
	contextOf((*waE2E.Message).GetListResponseMessage),
	contextOf((*waE2E.Message).GetTemplateButtonReplyMessage),
	contextOf((*waE2E.Message).GetInteractiveResponseMessage),
	contextOf((*waE2E.Message).GetContactsArrayMessage),
	contextOf((*waE2E.Message).GetButtonsMessage),
	contextOf((*waE2E.Message).GetListMessage),
	contextOf((*waE2E.Message).GetTemplateMessage),
	contextOf((*waE2E.Message).GetProductMessage),
	contextOf((*waE2E.Message).GetOrderMessage),
	contextOf((*waE2E.Message).GetGroupInviteMessage),
	contextOf((*waE2E.Message).GetEventMessage),
	contextOf((*waE2E.Message).GetAlbumMessage),
}

// ExtractContextInfo returns the context of the first present message part.
func ExtractContextInfo(msg *waE2E.Message) *waE2E.ContextInfo {
	if msg == nil {
		return nil
	}
	for _, get := range messageContextGetters {
		if ci, present := get(msg); present {
			return ci
		}
	}
	// Poll v4 wraps its creation message in a FutureProofMessage.
	poll, _ := ExtractPollCreationMessage(msg)
	return poll.GetContextInfo()
}

// ExtractEphemeralExpiration extracts ephemeral expiration from a WhatsApp message
func ExtractEphemeralExpiration(msg *waE2E.Message) uint32 {
	if msg == nil {
		return 0
	}

	if ci := ExtractContextInfo(msg); ci != nil {
		if exp := ci.GetExpiration(); exp != 0 {
			return exp
		}
	}

	if pm := msg.GetProtocolMessage(); pm != nil {
		if exp := pm.GetEphemeralExpiration(); exp != 0 {
			return exp
		}
	}

	return 0
}

var reNonAlphanumeric = regexp.MustCompile(`[^a-zA-Z0-9_\-]`)

// GenerateMediaFilename creates a filename for media files
func GenerateMediaFilename(mediaType, extension, caption string) string {
	timestamp := time.Now().Format("20060102_150405")
	name := mediaType + "_" + timestamp

	if caption != "" {
		cleanCaption := reNonAlphanumeric.ReplaceAllString(caption, "_")
		if len(cleanCaption) > 30 {
			cleanCaption = cleanCaption[:30]
		}
		name += "_" + cleanCaption
	}

	if extension != "" {
		name += "." + extension
	}
	return name
}

var reDigits = regexp.MustCompile(`\d+`)

// ExtractPhoneNumber is a helper function to extract the phone number from a JID
func ExtractPhoneNumber(jid string) string {
	matches := reDigits.FindAllString(jid, -1)
	// The first match should be the phone number
	if len(matches) > 0 {
		return matches[0]
	}
	// If no matches are found, return an empty string
	return ""
}

// IsGroupJID is a helper function to check if the JID is from a group
func IsGroupJID(jid string) bool {
	return strings.Contains(jid, "@g.us")
}

// GetPlatformName returns the platform name based on device ID
func GetPlatformName(deviceID int) string {
	switch deviceID {
	case 0:
		return "UNKNOWN"
	case 1:
		return "CHROME"
	case 2:
		return "FIREFOX"
	case 3:
		return "IE"
	case 4:
		return "OPERA"
	case 5:
		return "SAFARI"
	case 6:
		return "EDGE"
	case 7:
		return "DESKTOP"
	case 8:
		return "IPAD"
	case 9:
		return "ANDROID_TABLET"
	case 10:
		return "OHANA"
	case 11:
		return "ALOHA"
	case 12:
		return "CATALINA"
	case 13:
		return "TCL_TV"
	default:
		return "UNKNOWN"
	}
}

// ParseJID parses a string into a JID
func ParseJID(arg string) (types.JID, error) {
	if len(arg) > 0 && arg[0] == '+' {
		arg = arg[1:]
	}
	if !strings.ContainsRune(arg, '@') {
		return types.NewJID(arg, types.DefaultUserServer), nil
	}

	recipient, err := types.ParseJID(arg)
	if err != nil {
		return recipient, fmt.Errorf("invalid JID %s: %v", arg, err)
	}

	if recipient.User == "" {
		return recipient, fmt.Errorf("invalid JID %v: no server specified", arg)
	}
	return recipient, nil
}

// FormatJID formats a JID string by removing any :device suffix.
// The suffix is stripped for every server, not just @s.whatsapp.net: messages
// sent from WhatsApp Web/Desktop arrive with one, and whatsmeow rejects an AD
// JID as a send recipient (ErrRecipientADJID).
func FormatJID(jid string) types.JID {
	formattedJID, err := ParseJID(jid)
	if err != nil {
		return types.JID{}
	}
	return formattedJID.ToNonAD()
}

// ExtractedMedia represents extracted media information
type ExtractedMedia struct {
	MediaPath string `json:"media_path"`
	FileSize  int64  `json:"-"`
	MimeType  string `json:"mime_type"`
	Caption   string `json:"caption"`
}

// MediaErrorForLog keeps the file operation and cause but omits descriptive
// paths. Use the original error for control flow and retry decisions.
func MediaErrorForLog(err error) error {
	if pathErr, ok := errors.AsType[*os.PathError](err); ok {
		return fmt.Errorf("%s: %w", pathErr.Op, pathErr.Err)
	}
	if linkErr, ok := errors.AsType[*os.LinkError](err); ok {
		return fmt.Errorf("%s: %w", linkErr.Op, linkErr.Err)
	}
	return err
}

// reUnsafeFilenameChars matches anything outside a conservative filename
// allowlist: letters, combining marks and digits of any script, plus "._-".
// Applied to sender-controlled names (e.g. a document's original filename)
// before they touch the filesystem. Separators, control and format characters
// (bidi overrides included) are not in the allowlist.
var reUnsafeFilenameChars = regexp.MustCompile(`[^\p{L}\p{M}\p{N}._-]+`)

// truncateUTF8 cuts s to at most n bytes without splitting a UTF-8 sequence.
func truncateUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// reStorageExtension is the shape of an extension safe to put on disk as is:
// a short alphanumeric suffix.
var reStorageExtension = regexp.MustCompile(`^\.[a-zA-Z0-9]{1,10}$`)

// StorageExtension returns the first extension matching reStorageExtension
// among, in order: what determineMediaExtension resolves from the sender's
// filename, what it resolves from the MIME type alone, and every other
// extension the MIME database lists for that type. A sender's filename can
// carry anything after its last dot ("clip.mp4(1)", "a." followed by 150
// characters), and the MIME database can list a compound extension such as
// ".tar.gz" first while ".tgz" is registered too. Returns "" when none is safe.
func StorageExtension(originalFilename, mimeType string) string {
	if ext := determineMediaExtension(originalFilename, mimeType); reStorageExtension.MatchString(ext) {
		return ext
	}
	if ext := determineMediaExtension("", mimeType); reStorageExtension.MatchString(ext) {
		return ext
	}
	if idx := strings.Index(mimeType, ";"); idx >= 0 {
		mimeType = strings.TrimSpace(mimeType[:idx])
	}
	exts, err := mime.ExtensionsByType(mimeType)
	if err != nil {
		return ""
	}
	for _, ext := range exts {
		if reStorageExtension.MatchString(ext) {
			return ext
		}
	}
	return ""
}

// sanitizeFilenameComponent makes a WhatsApp-supplied name safe to embed in a
// locally-generated file path: filepath.Base strips any directory component
// (defending against path traversal from a malicious sender-controlled
// filename), the allowlist replace removes anything else that could confuse
// a filesystem, and the length cap keeps the final path within OS limits.
func sanitizeFilenameComponent(name string) string {
	name = filepath.Base(name)
	if name == "." || name == ".." || name == string(filepath.Separator) {
		name = "file"
	}
	name = reUnsafeFilenameChars.ReplaceAllString(name, "_")
	name = strings.TrimLeft(name, ".")
	if name == "" {
		name = "file"
	}
	const maxLen = 100
	if len(name) > maxLen {
		ext := filepath.Ext(name)
		if len(ext) >= maxLen {
			ext = ""
		}
		name = truncateUTF8(name, maxLen-len(ext)) + ext
	}
	return name
}

// mediaDisplayName picks the human-readable filename for a downloaded media
// file: the sender's own document filename when present, otherwise a generated
// type+caption name. It guarantees the result carries the resolved extension so
// downstream Content-Type detection (filepath.Ext) classifies the file
// correctly instead of defaulting to application/octet-stream — this is why a
// document whose sender-supplied name has no extension (e.g. "report") still
// gets the MIME-resolved suffix appended.
func mediaDisplayName(originalFilename, mediaKind, caption, extension string) string {
	displayName := originalFilename
	if displayName == "" {
		displayName = GenerateMediaFilename(mediaKind, strings.TrimPrefix(extension, "."), caption)
	}
	if extension != "" && !strings.EqualFold(filepath.Ext(displayName), extension) {
		displayName += extension
	}
	return displayName
}

// mediaStorageName is the sanitized on-disk form of displayName. Sanitizing can
// mangle a sender's suffix (".pdf" alone loses its leading dot, "clip.mp4(1)"
// becomes "clip.mp4_1_"), and downstream MIME detection reads the path's
// extension, so extension (from storageExtension, at most 11 bytes) is
// appended whenever the sanitized name no longer ends with it, keeping the
// name within sanitizeFilenameComponent's 100-byte limit.
func mediaStorageName(displayName, extension string) string {
	name := sanitizeFilenameComponent(displayName)
	if extension == "" || strings.EqualFold(filepath.Ext(name), extension) {
		return name
	}
	const maxLen = 100
	name = truncateUTF8(name, maxLen-len(extension))
	return name + extension
}

// A sender may reuse a photo upload when sending the same bytes as a document.
// Only retry an encrypted image or untyped document with complete integrity data.
func canRetryDocumentWithImageKey(doc *waE2E.DocumentMessage) bool {
	kind, _, _ := strings.Cut(doc.GetMimetype(), ";")
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind != "" && kind != "application/octet-stream" && !strings.HasPrefix(kind, "image/") {
		return false
	}
	path := doc.GetDirectPath()
	enc, plain := doc.GetFileEncSHA256(), doc.GetFileSHA256()
	return strings.HasPrefix(path, "/") && !strings.HasPrefix(path, "//") &&
		len(doc.GetMediaKey()) == 32 && len(enc) == sha256.Size &&
		len(plain) == sha256.Size && !bytes.Equal(enc, plain)
}

// whatsmeow verifies the encrypted hash before checking the MAC. A failed
// MAC leaves the ciphertext untouched in the temp file.
func downloadWithImageRetry(ctx context.Context, msg whatsmeow.DownloadableMessage, writer downloadFile,
	download func(context.Context, whatsmeow.DownloadableMessage, whatsmeow.File) error) error {
	doc, ok := msg.(*waE2E.DocumentMessage)
	if !ok || !canRetryDocumentWithImageKey(doc) {
		return download(ctx, msg, writer)
	}
	var trailer mediaTrailer
	writer.trailer = &trailer
	err := download(ctx, msg, writer)
	if !errors.Is(err, whatsmeow.ErrInvalidMediaHMAC) {
		return err
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if trailer.ciphertextSize == 0 {
		return err
	}

	file := writer.File
	// Use the original wire length minus the tag. whatsmeow may already have
	// removed the tag, so subtracting it from the current file size is unsafe.
	ciphertext := io.NewSectionReader(file, 0, trailer.ciphertextSize)
	iv, key, err := authenticatedMediaKeys(ciphertext, trailer.mac[:], doc.GetMediaKey(), whatsmeow.MediaImage)
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	// DecryptFile processes the entire file, including any bytes after the reader.
	if err = file.Truncate(trailer.ciphertextSize); err != nil {
		return err
	}
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err = cbcutil.DecryptFile(key, iv, file); err != nil {
		return fmt.Errorf("failed to decrypt image document: %w", err)
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	plain := sha256.New()
	if _, err = io.Copy(plain, file); err != nil {
		return err
	}
	if !hmac.Equal(plain.Sum(nil), doc.GetFileSHA256()) {
		return whatsmeow.ErrInvalidMediaSHA256
	}
	return ctx.Err()
}

// DownloadMediaToFile streams and verifies WhatsApp media using the same
// limits for history imports and user downloads. The caller owns the file,
// including closing and removing partial data on failure.
func DownloadMediaToFile(ctx context.Context, client *whatsmeow.Client, mediaFile whatsmeow.DownloadableMessage, file *os.File) error {
	if mediaFile == nil {
		return errors.New("media message is missing")
	}
	// Refuse by the size the message announces before downloading anything, so
	// an oversized document is not fetched in full only to be rejected.
	maxFileSize := config.WhatsappSettingMaxDownloadSize
	if sized, ok := mediaFile.(interface{ GetFileLength() uint64 }); ok && sized.GetFileLength() > uint64(maxFileSize) {
		return fmt.Errorf("file size exceeds the maximum limit of %d bytes", maxFileSize)
	}

	// Match DownloadToFile: missing or identical hashes mean plaintext.
	encHash := mediaFile.GetFileEncSHA256()
	encrypted := encHash != nil && !bytes.Equal(encHash, mediaFile.GetFileSHA256())
	writer := downloadFile{File: file, maxWireBytes: downloadWireLimit(ctx, encrypted)}
	inlineType := inlineMediaType(ctx)
	err := downloadWithImageRetry(ctx, mediaFile, writer, client.DownloadToFile)
	if errors.Is(err, errFileTooLarge) {
		// Cancellation stops whatsmeow retries. Report the size error to callers.
		err = errFileTooLarge
		if inlineType != "" && maxFileSize >= InlineMediaMaxBytes {
			err = InlineMediaSizeError(inlineType, InlineMediaMaxBytes+1, true)
		}
	}
	if err != nil {
		return err
	}
	info, err := file.Stat()
	if err != nil {
		return err
	}
	// Verify the actual plaintext size after removing encryption overhead.
	if inlineType != "" && info.Size() > InlineMediaMaxBytes {
		return InlineMediaSizeError(inlineType, uint64(info.Size()), false)
	}
	if info.Size() > maxFileSize {
		return fmt.Errorf("file size exceeds the maximum limit of %d bytes", maxFileSize)
	}
	return nil
}

// ExtractMedia stores a verified download under a unique, sanitized name.
func ExtractMedia(ctx context.Context, client *whatsmeow.Client, storageLocation string, mediaFile whatsmeow.DownloadableMessage) (ExtractedMedia, error) {
	if mediaFile == nil {
		logrus.Info("Skip download because data is nil")
		return ExtractedMedia{}, nil
	}
	return storeDownloadedMedia(ctx, storageLocation, mediaFile, func(file *os.File) error {
		return DownloadMediaToFile(ctx, client, mediaFile, file)
	})
}

func storeDownloadedMedia(ctx context.Context, dir string, media whatsmeow.DownloadableMessage, download func(*os.File) error) (extracted ExtractedMedia, err error) {
	// whatsmeow decrypts and verifies in place. Keep S3 staging outside
	// /statics and delete it even when the upload fails.
	remote := mediastore.IsRemoteDir(dir)
	tempDir := dir
	if remote {
		tempDir = ""
	}
	file, err := os.CreateTemp(tempDir, ".download-*")
	if err != nil {
		return extracted, err
	}
	defer func() {
		if remote || err != nil {
			_ = file.Close()
			_ = os.Remove(file.Name())
		}
	}()
	if err = download(file); err != nil {
		return extracted, err
	}
	info, err := file.Stat()
	if err != nil {
		return extracted, err
	}
	head := make([]byte, min(info.Size(), mediaSniffLength))
	if _, err := file.ReadAt(head, 0); err != nil {
		return extracted, err
	}
	extracted = describeExtractedMedia(dir, media, head)
	extracted.FileSize = info.Size()
	if remote {
		body := io.NewSectionReader(file, 0, info.Size())
		return extracted, mediastore.Remote.Put(ctx, extracted.MediaPath, body, info.Size(), extracted.MimeType)
	}
	if err := file.Close(); err != nil {
		return extracted, err
	}
	return extracted, os.Rename(file.Name(), extracted.MediaPath)
}

// mediaSniffLength is enough of a file for describeExtractedMedia's audio
// sniffing: the longest ADTS or MP3 frame plus the header of the next one.
const mediaSniffLength = 16 << 10

// Bound the wire bytes before trusting or decrypting the file. Both the
// initial download and a phone re-upload need room for PKCS#7 padding, a
// trailing MAC and the extra byte that detects a stream exceeding the limit.
func downloadWireLimit(ctx context.Context, encrypted bool) int64 {
	limit := config.WhatsappSettingMaxDownloadSize
	if inlineMediaType(ctx) != "" {
		limit = min(limit, InlineMediaMaxBytes)
	}
	if encrypted {
		const overhead = aesBlockSize + mediaHMACLength
		return min(limit, math.MaxInt64-overhead-1) + overhead
	}
	return min(limit, math.MaxInt64-1)
}

type mediaTrailer struct {
	ciphertextSize int64
	mac            [mediaHMACLength]byte
}

// downloadFile is the file GOWA hands to DownloadToFile. Not being an
// *os.File, it skips whatsmeow's fallocate, which fails on filesystems that do
// not support it. whatsmeow copies each download attempt into the file with
// one io.Copy, which calls ReadFrom, but does not rewind the file when it falls
// back to the next host; ReadFrom starts every attempt on an empty file.
type downloadFile struct {
	*os.File
	maxWireBytes int64
	trailer      *mediaTrailer // Only for documents eligible for local retry.
}

func (f downloadFile) ReadFrom(r io.Reader) (int64, error) {
	if f.trailer != nil {
		*f.trailer = mediaTrailer{}
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	if err := f.Truncate(0); err != nil {
		return 0, err
	}
	n, err := f.File.ReadFrom(io.LimitReader(r, f.maxWireBytes+1))
	if n > f.maxWireBytes {
		// Whatsmeow stops trying other hosts when this download is canceled.
		return n, errors.Join(errFileTooLarge, context.Canceled)
	}
	if f.trailer != nil && err == nil && n > mediaHMACLength {
		size := n - mediaHMACLength
		if _, err = f.ReadAt(f.trailer.mac[:], size); err == nil {
			f.trailer.ciphertextSize = size
		}
	}
	return n, err
}

func storeExtractedMedia(ctx context.Context, storageLocation string, mediaFile whatsmeow.DownloadableMessage, data []byte) (extractedMedia ExtractedMedia, err error) {
	// Validate file size before persisting a re-upload.
	maxFileSize := config.WhatsappSettingMaxDownloadSize
	if int64(len(data)) > maxFileSize {
		return extractedMedia, fmt.Errorf("file size exceeds the maximum limit of %d bytes", maxFileSize)
	}

	return StoreMediaBytesWithContext(ctx, storageLocation, mediaFile, data)
}

// StoreMediaBytes stores validated plaintext for callers without a request context.
func StoreMediaBytes(storageLocation string, mediaFile whatsmeow.DownloadableMessage, data []byte) (ExtractedMedia, error) {
	return StoreMediaBytesWithContext(context.Background(), storageLocation, mediaFile, data)
}

// StoreMediaBytesWithContext lets the caller cancel an S3 upload.
func StoreMediaBytesWithContext(ctx context.Context, storageLocation string, mediaFile whatsmeow.DownloadableMessage, data []byte) (extractedMedia ExtractedMedia, err error) {
	extractedMedia = describeExtractedMedia(storageLocation, mediaFile, data)
	extractedMedia.FileSize = int64(len(data))
	if mediastore.IsRemoteDir(storageLocation) {
		err = mediastore.Remote.Put(ctx, extractedMedia.MediaPath, bytes.NewReader(data), extractedMedia.FileSize, extractedMedia.MimeType)
		return extractedMedia, err
	}
	err = os.WriteFile(extractedMedia.MediaPath, data, 0600)
	if err != nil {
		_ = os.Remove(extractedMedia.MediaPath)
		return extractedMedia, err
	}
	return extractedMedia, nil
}

// describeExtractedMedia returns the MIME type, caption and a new storage path
// for mediaFile. data is the decrypted file, or at least its first
// mediaSniffLength bytes; an audio message without a MIME type is sniffed
// from it.
func describeExtractedMedia(storageLocation string, mediaFile whatsmeow.DownloadableMessage, data []byte) (extractedMedia ExtractedMedia) {
	var originalFilename string
	mediaKind := "media"

	switch media := mediaFile.(type) {
	case *waE2E.ImageMessage:
		extractedMedia.MimeType = media.GetMimetype()
		extractedMedia.Caption = media.GetCaption()
		mediaKind = "image"
	case *waE2E.AudioMessage:
		extractedMedia.MimeType = media.GetMimetype()
		mediaKind = "audio"
		if extractedMedia.MimeType == "" {
			detected := http.DetectContentType(data)
			switch {
			case bytes.HasPrefix(data, []byte("#!AMR\n")):
				extractedMedia.MimeType = "audio/amr"
			case bytes.HasPrefix(data, []byte("#!AMR-WB\n")):
				extractedMedia.MimeType = "audio/amr-wb"
			case isADTSAudio(data):
				extractedMedia.MimeType = "audio/aac"
			case isMP3Audio(data):
				extractedMedia.MimeType = "audio/mpeg"
			case detected == "application/ogg":
				extractedMedia.MimeType = "audio/ogg"
			case detected == "video/mp4":
				extractedMedia.MimeType = "audio/mp4"
			case strings.HasPrefix(detected, "audio/"):
				extractedMedia.MimeType = detected
			default:
				extractedMedia.MimeType = "application/octet-stream"
			}
		}
	case *waE2E.VideoMessage:
		extractedMedia.MimeType = media.GetMimetype()
		extractedMedia.Caption = media.GetCaption()
		mediaKind = "video"
	case *waE2E.StickerMessage:
		extractedMedia.MimeType = media.GetMimetype()
		mediaKind = "sticker"
	case *waE2E.DocumentMessage:
		extractedMedia.MimeType = media.GetMimetype()
		extractedMedia.Caption = media.GetCaption()
		originalFilename = media.GetFileName()
		mediaKind = "document"
	}

	extension := StorageExtension(originalFilename, extractedMedia.MimeType)

	displayName := mediaDisplayName(originalFilename, mediaKind, extractedMedia.Caption, extension)

	// The timestamp+uuid prefix keeps the path unique even when two messages
	// resolve to the same display name (e.g. two uncaptioned images
	// downloaded in the same second); the display name rides along after it
	// purely for human readability.
	extractedMedia.MediaPath = fmt.Sprintf("%s/%d-%s-%s", storageLocation, time.Now().Unix(), uuid.NewString(), mediaStorageName(displayName, extension))
	return extractedMedia
}

// reStoredMediaPrefix matches the "<unix>-<uuid>-" prefix ExtractMedia puts
// before the display name in a stored media file's name.
var reStoredMediaPrefix = regexp.MustCompile(`^\d+-[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}-`)

// StoredMediaDisplayName returns the display name of a file ExtractMedia
// stored, without its unique prefix, or "" when path is not such a file.
func StoredMediaDisplayName(path string) string {
	name := filepath.Base(path)
	if loc := reStoredMediaPrefix.FindStringIndex(name); loc != nil {
		return name[loc[1]:]
	}
	return ""
}

// isADTSAudio checks the ADTS syncword, sampling index, and first-frame bounds.
func isADTSAudio(data []byte) bool {
	if len(data) < 7 || data[0] != 0xff || data[1]&0xf6 != 0xf0 || (data[2]>>2)&0x0f > 12 {
		return false
	}
	headerSize := 7
	if data[1]&1 == 0 {
		headerSize = 9
	}
	frameSize := int(data[3]&3)<<11 | int(data[4])<<3 | int(data[5])>>5
	return frameSize >= headerSize && frameSize <= len(data)
}

func isMP3Audio(data []byte) bool {
	frameSize := mp3FrameSize(data)
	if frameSize == 0 {
		return false
	}
	next := data[frameSize:]
	if len(next) == 0 || (len(next) == 128 && bytes.HasPrefix(next, []byte("TAG"))) {
		return true
	}
	// MPEG version and sample rate stay constant, but bitrate may change for VBR.
	return mp3FrameSize(next) != 0 && data[1]&0x1e == next[1]&0x1e && data[2]&0x0c == next[2]&0x0c
}

// mp3FrameSize returns zero for incomplete frames or unsupported MPEG Layer III headers.
func mp3FrameSize(data []byte) int {
	if len(data) < 4 || data[0] != 0xff || data[1]&0xe0 != 0xe0 || data[1]&0x06 != 0x02 {
		return 0
	}
	version := (data[1] >> 3) & 3
	bitrateIndex := data[2] >> 4
	sampleRateIndex := (data[2] >> 2) & 3
	if version == 1 || bitrateIndex == 0 || bitrateIndex == 15 || sampleRateIndex == 3 || data[3]&3 == 2 {
		return 0
	}
	bitrates := [...]int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320}
	sampleRate := [...]int{44100, 48000, 32000}[sampleRateIndex]
	scale := 144000
	if version != 3 {
		bitrates = [...]int{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160}
		sampleRate /= 2
		scale = 72000
		if version == 0 {
			sampleRate /= 2
		}
	}
	frameSize := scale*bitrates[bitrateIndex]/sampleRate + int((data[2]>>1)&1)
	if frameSize > len(data) {
		return 0
	}
	return frameSize
}

// SanitizePhone sanitizes phone number by adding appropriate WhatsApp suffix
const maxPhoneNumberLength = 15 // Maximum digits in a phone number

func SanitizePhone(phone *string) {
	if phone != nil && len(*phone) > 0 && !strings.Contains(*phone, "@") {
		// A leading + is not a digit; counting it would turn a 15-digit +number into a group.
		if len(strings.TrimPrefix(*phone, "+")) <= maxPhoneNumberLength {
			*phone = fmt.Sprintf("%s%s", *phone, config.WhatsappTypeUser)
		} else {
			*phone = fmt.Sprintf("%s%s", *phone, config.WhatsappTypeGroup)
		}
	}
}

// ParsePhoneJID accepts phone numbers and phone JIDs for registration lookups.
// Unlike SanitizePhone, a long number is never inferred to be a group.
func ParsePhoneJID(phone string) (types.JID, error) {
	phone = strings.TrimSpace(phone)
	jid, err := ParseJID(phone)
	if err != nil {
		return types.EmptyJID, err
	}
	if jid.Server != types.DefaultUserServer || strings.Count(phone, "@") > 1 {
		return types.EmptyJID, errors.New("expected a phone number or an @s.whatsapp.net user JID")
	}
	if len(jid.User) == 0 || len(jid.User) > maxPhoneNumberLength || strings.Trim(jid.User, "0123456789") != "" {
		return types.EmptyJID, fmt.Errorf("phone number must contain 1 to %d digits", maxPhoneNumberLength)
	}
	return jid.ToNonAD(), nil
}

// whatsappLookup is the part of *whatsmeow.Client that ResolveOnWhatsapp uses.
type whatsappLookup interface {
	IsOnWhatsApp(ctx context.Context, phones []string) ([]types.IsOnWhatsAppResponse, error)
	GetUserInfo(ctx context.Context, jids []types.JID) (map[types.JID]types.UserInfo, error)
}

// ResolveOnWhatsapp reports whether a phone JID is on WhatsApp and returns the JID
// to message. Other JIDs (groups, newsletters, LIDs) are returned unchecked.
func ResolveOnWhatsapp(ctx context.Context, lookup whatsappLookup, jid types.JID) (types.JID, bool, error) {
	if jid.Server != types.DefaultUserServer {
		return jid, true, nil
	}
	jid = jid.ToNonAD()                          // a device is not a recipient, and lookups key on the bare JID
	jid.User = strings.TrimPrefix(jid.User, "+") // group participants arrive as typed, E.164 included
	if jid.User == "" {
		return jid, false, nil
	}

	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	// WhatsApp matches a phone number the way a phone book does, so it can answer with
	// the spelling the account registered (Brazil's ninth digit, Mexico's 521 vs 52).
	results, err := lookup.IsOnWhatsApp(ctx, []string{"+" + jid.User})
	if err != nil {
		return jid, false, recipientLookupFailure(jid.User, err)
	}
	for _, result := range results {
		if !result.IsIn {
			continue
		}
		if result.PhoneNumber.Server == types.DefaultUserServer {
			return result.PhoneNumber.ToNonAD(), true, nil
		}
		if result.JID.Server == types.DefaultUserServer {
			return result.JID.ToNonAD(), true, nil
		}
	}

	// The phone-number lookup misses some valid numbers (short Indonesian ones).
	// Sending looks the JID up directly, so ask the same way before rejecting it.
	lid, err := LookupRecipientLID(ctx, lookup, jid)
	return jid, !lid.IsEmpty(), err
}

// LookupRecipientLID applies the same retry rules to the user info fallback
// for sends and /user/lid.
func LookupRecipientLID(ctx context.Context, lookup whatsappLookup, jid types.JID) (types.JID, error) {
	info, err := lookup.GetUserInfo(ctx, []types.JID{jid})
	if err != nil {
		return types.EmptyJID, recipientLookupFailure(jid.User, err)
	}
	return info[jid].LID, nil
}

// recipientLookupFailure marks a failed lookup as retryable only when asking
// again can succeed. A refusal from WhatsApp and a canceled caller stay as they are.
func recipientLookupFailure(phone string, err error) error {
	if transientLookupFailure(err) {
		return pkgError.RecipientLookupError{Phone: phone, Err: err}
	}
	return fmt.Errorf("failed to check %s on WhatsApp: %w", phone, err)
}

func transientLookupFailure(err error) bool {
	if iq, ok := errors.AsType[*whatsmeow.IQError](err); ok {
		return iq.Code == http.StatusTooManyRequests || iq.Code >= http.StatusInternalServerError
	}
	if disconnected, ok := errors.AsType[*whatsmeow.DisconnectedError](err); ok {
		return !sessionEnded(disconnected.Node)
	}
	return errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, whatsmeow.ErrIQTimedOut) ||
		errors.Is(err, whatsmeow.ErrNotConnected) ||
		errors.Is(err, socket.ErrSocketClosed) ||
		errors.Is(err, net.ErrClosed) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.EPIPE)
}

// sessionEnded reports a disconnect that whatsmeow does not reconnect after:
// WhatsApp rejected the session, or another client took it over.
func sessionEnded(node *waBinary.Node) bool {
	if node == nil || node.Tag != "stream:error" {
		return false
	}
	conflict := node.GetChildByTag("conflict")
	reason := conflict.AttrGetter().OptionalString("type")
	return node.AttrGetter().OptionalString("code") == "401" || reason == "replaced" || reason == "device_removed"
}

// ValidateJidWithLogin validates JID with login check
func ValidateJidWithLogin(client *whatsmeow.Client, jid string) (types.JID, error) {
	return ValidateJidWithLoginContext(context.Background(), client, jid)
}

// ValidateJidWithLoginContext keeps recipient and mention lookups within the send deadline.
func ValidateJidWithLoginContext(ctx context.Context, client *whatsmeow.Client, jid string) (types.JID, error) {
	if err := CheckLogin(client); err != nil {
		return types.EmptyJID, err
	}

	parsedJID, err := ParseJID(jid)
	if err != nil {
		return types.JID{}, err
	}

	// If it's an @lid JID, try to resolve to phone number
	if parsedJID.Server == "lid" {
		resolved := ResolveLIDToPhone(ctx, parsedJID, client)
		if resolved.Server != "lid" {
			parsedJID = resolved // Use resolved phone-based JID
		}
		// Skip IsOnWhatsapp check for LIDs
		return parsedJID, nil
	}

	return parsedJID, nil
}

// CheckLogin reports the selected device's state to REST and MCP callers.
func CheckLogin(client *whatsmeow.Client) error {
	switch {
	case client == nil:
		return pkgError.ErrWaCLI
	case !client.IsConnected():
		return pkgError.ErrNotConnected
	case !client.IsLoggedIn():
		return pkgError.ErrNotLoggedIn
	default:
		return nil
	}
}

// MustLogin keeps the panic contract for callers that rely on recovery.
func MustLogin(client *whatsmeow.Client) {
	PanicIfNeeded(CheckLogin(client))
}

// ResolveLIDToPhone converts @lid JIDs to their corresponding @s.whatsapp.net JIDs
// Returns the original JID if it's not an @lid or if LID lookup fails
func ResolveLIDToPhone(ctx context.Context, jid types.JID, client *whatsmeow.Client) types.JID {
	// Only process @lid JIDs
	if jid.Server != types.HiddenUserServer {
		return jid
	}

	// Safety check
	if client == nil || client.Store == nil || client.Store.LIDs == nil {
		logrus.Warnf("Cannot resolve LID %s: client not available", jid.String())
		return jid
	}

	// Attempt to get the phone number for this LID
	pn, err := client.Store.LIDs.GetPNForLID(ctx, jid)
	if err != nil {
		logrus.Debugf("Failed to resolve LID %s to phone number: %v", jid.String(), err)
		return jid
	}

	// If we got a valid phone number, use it
	if !pn.IsEmpty() {
		logrus.Debugf("Resolved LID %s to phone number %s", jid.String(), pn.String())
		return pn
	}

	// Fallback to original JID
	return jid
}

// ResolvePhoneToLID converts @s.whatsapp.net JIDs to their corresponding @lid JIDs
// Returns empty JID if it's not a user JID or if LID lookup fails
func ResolvePhoneToLID(ctx context.Context, jid types.JID, client *whatsmeow.Client) types.JID {
	// Only process user JIDs
	if jid.Server != types.DefaultUserServer {
		return types.JID{}
	}

	// Safety check
	if client == nil || client.Store == nil || client.Store.LIDs == nil {
		logrus.Debugf("Cannot resolve phone %s to LID: client not available", jid.String())
		return types.JID{}
	}

	// Attempt to get the LID for this phone number
	lid, err := client.Store.LIDs.GetLIDForPN(ctx, jid)
	if err != nil {
		logrus.Debugf("Failed to resolve phone %s to LID: %v", jid.String(), err)
		return types.JID{}
	}

	// If we got a valid LID, return it
	if !lid.IsEmpty() {
		logrus.Debugf("Resolved phone %s to LID %s", jid.String(), lid.String())
		return lid
	}

	return types.JID{}
}

// Internal message types for event handling
type EvtMessage struct {
	Text          string `json:"text"`
	ID            string `json:"id"`
	RepliedId     string `json:"replied_id"`
	QuotedMessage string `json:"quoted_message"`
	// RepliedSender is the author of the quoted message (ContextInfo.participant),
	// as WhatsApp sent it: a phone JID or a LID. Empty when it is not a reply.
	RepliedSender string `json:"replied_sender"`
}

// GetMessageDigestOrSignature generates HMAC signature for message
func GetMessageDigestOrSignature(msg, key []byte) (string, error) {
	mac := hmac.New(sha256.New, key)
	_, err := mac.Write(msg)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(mac.Sum(nil)), nil
}

// UnwrapMessage unwraps FutureProof wrappers (ephemeral, view-once, etc.)
// to access the inner message content. WhatsApp wraps messages in these
// containers when disappearing messages or view-once is enabled, for a status
// posted to a group, and for a message tied to another one (associatedChildMessage,
// such as a motion photo's clip).
// The original message is not modified; the unwrapped inner message is returned.
func UnwrapMessage(msg *waE2E.Message) *waE2E.Message {
	return unwrapMessage(msg, false)
}

// unwrapOuterMessage retains group-status and linked-message envelopes so
// their metadata is available after stripping ephemeral and view-once wrappers.
func unwrapOuterMessage(msg *waE2E.Message) *waE2E.Message {
	return unwrapMessage(msg, true)
}

func unwrapMessage(msg *waE2E.Message, outerOnly bool) *waE2E.Message {
	if msg == nil {
		return msg
	}
	inner := msg
	for i := 0; i < 3; i++ { // safeguard against excessively nested wrappers
		if vm := inner.GetViewOnceMessage(); vm != nil && vm.GetMessage() != nil {
			inner = vm.GetMessage()
			continue
		}
		if em := inner.GetEphemeralMessage(); em != nil && em.GetMessage() != nil {
			inner = em.GetMessage()
			continue
		}
		if vm2 := inner.GetViewOnceMessageV2(); vm2 != nil && vm2.GetMessage() != nil {
			inner = vm2.GetMessage()
			continue
		}
		if vm2e := inner.GetViewOnceMessageV2Extension(); vm2e != nil && vm2e.GetMessage() != nil {
			inner = vm2e.GetMessage()
			continue
		}
		if outerOnly {
			break
		}
		if status := inner.GetGroupStatusMessageV2().GetMessage(); status != nil {
			inner = status
			continue
		}
		if status := inner.GetGroupStatusMessage().GetMessage(); status != nil {
			inner = status
			continue
		}
		if child := inner.GetAssociatedChildMessage().GetMessage(); child != nil && !hasOuterContent(inner) {
			inner = child
			continue
		}
		break
	}
	return inner
}

// An associated child is the message body only if the envelope carries no
// content of its own. Group sender keys and message context are metadata.
func hasOuterContent(msg *waE2E.Message) bool {
	found := false
	msg.ProtoReflect().Range(func(field protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		switch field.Name() {
		case "associatedChildMessage", "messageContextInfo", "senderKeyDistributionMessage", "fastRatchetKeySenderKeyDistributionMessage":
			return true
		}
		found = true
		return false
	})
	return found
}

// BuildEventMessage builds event message structure
func BuildEventMessage(evt *events.Message) (message EvtMessage) {
	msg := UnwrapMessage(evt.Message)

	message.Text = msg.GetConversation()
	message.ID = evt.Info.ID

	if extendedMessage := msg.GetExtendedTextMessage(); extendedMessage != nil {
		message.Text = extendedMessage.GetText()
	} else if protocolMessage := msg.GetProtocolMessage(); protocolMessage != nil {
		if editedMessage := protocolMessage.GetEditedMessage(); editedMessage != nil {
			if extendedText := editedMessage.GetExtendedTextMessage(); extendedText != nil {
				message.Text = extendedText.GetText()
			}
			if ci := ExtractContextInfo(editedMessage); ci != nil {
				message.RepliedId = ci.GetStanzaID()
				message.QuotedMessage = ExtractMessageTextFromProto(ci.GetQuotedMessage())
				message.RepliedSender = ci.GetParticipant()
			}
			return message
		}
	}

	if message.Text == "" {
		message.Text = extractBusinessMessageText(msg)
	}

	if ci := ExtractContextInfo(msg); ci != nil {
		message.RepliedId = ci.GetStanzaID()
		message.QuotedMessage = ExtractMessageTextFromProto(ci.GetQuotedMessage())
		message.RepliedSender = ci.GetParticipant()
	}

	return message
}

// ExtractMentionedJIDs returns the JIDs a message @mentions
// (ContextInfo.mentionedJID), as WhatsApp sent them: phone JIDs or LIDs. It
// covers text and captioned media, including inside ephemeral/view-once
// wrappers. Empty entries are skipped.
func ExtractMentionedJIDs(msg *waE2E.Message) []string {
	ci := ExtractContextInfo(UnwrapMessage(msg))
	if ci == nil {
		return nil
	}
	var out []string
	for _, jid := range ci.GetMentionedJID() {
		if jid != "" {
			out = append(out, jid)
		}
	}
	return out
}

// MentionsEveryone reports whether a message @mentions the whole group. WhatsApp
// marks that apart from mentionedJID, and the text alone does not tell: anyone
// can type "@all" without mentioning anyone.
func MentionsEveryone(msg *waE2E.Message) bool {
	return ExtractContextInfo(UnwrapMessage(msg)).GetNonJIDMentions() > 0
}

func BuildForwarded(evt *events.Message) bool {
	msg := UnwrapMessage(evt.Message)
	if ci := ExtractContextInfo(msg); ci != nil {
		return ci.GetIsForwarded()
	}
	if pm := msg.GetProtocolMessage(); pm != nil {
		if edited := pm.GetEditedMessage(); edited != nil {
			if ci := ExtractContextInfo(edited); ci != nil {
				return ci.GetIsForwarded()
			}
		}
	}
	return false
}

// ExtractExternalAdReply extracts Meta Ads referral/attribution metadata from
// incoming Click-to-WhatsApp ad messages. Returns nil when no ad data is present.
func ExtractExternalAdReply(msg *waE2E.Message) map[string]any {
	if msg == nil {
		return nil
	}

	ci := ExtractContextInfo(UnwrapMessage(msg))
	if ci == nil {
		return nil
	}

	ad := ci.GetExternalAdReply()
	if ad == nil {
		return nil
	}

	referral := make(map[string]any)

	if v := ad.GetCtwaClid(); v != "" {
		referral["ctwa_clid"] = v
	}
	if v := ad.GetSourceURL(); v != "" {
		referral["source_url"] = v
	}
	if v := ad.GetSourceID(); v != "" {
		referral["source_id"] = v
	}
	if v := ad.GetRef(); v != "" {
		referral["ref"] = v
	}
	if v := ad.GetSourceApp(); v != "" {
		referral["source_app"] = v
	}
	if v := ad.GetTitle(); v != "" {
		referral["ad_title"] = v
	}
	if v := ad.GetBody(); v != "" {
		referral["ad_body"] = v
	}
	if v := ad.GetThumbnailURL(); v != "" {
		referral["thumbnail_url"] = v
	}
	if v := ad.GetOriginalImageURL(); v != "" {
		referral["original_image_url"] = v
	}
	if v := ad.GetMediaURL(); v != "" {
		referral["media_url"] = v
	}
	if ad.MediaType != nil {
		referral["media_type"] = ad.GetMediaType().String()
	}
	if ad.ShowAdAttribution != nil {
		referral["show_ad_attribution"] = ad.GetShowAdAttribution()
	}
	if ad.ContainsAutoReply != nil {
		referral["contains_auto_reply"] = ad.GetContainsAutoReply()
	}
	if ad.AutomatedGreetingMessageShown != nil {
		referral["automated_greeting_message_shown"] = ad.GetAutomatedGreetingMessageShown()
	}
	if v := ad.GetGreetingMessageBody(); v != "" {
		referral["greeting_message_body"] = v
	}
	if ad.ClickToWhatsappCall != nil {
		referral["click_to_whatsapp_call"] = ad.GetClickToWhatsappCall()
	}
	if v := ad.GetSourceType(); v != "" {
		referral["source_type"] = v
	}
	if ad.AdType != nil {
		referral["ad_type"] = ad.GetAdType().String()
	}

	if len(referral) == 0 {
		return nil
	}

	return referral
}
