package mcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainSend "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	mcpg "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

type SendHandler struct {
	sendService domainSend.ISendUsecase
	resolver    deviceResolver
}

func InitMcpSend(sendService domainSend.ISendUsecase, resolver deviceResolver) *SendHandler {
	return &SendHandler{sendService: sendService, resolver: resolver}
}

func (s *SendHandler) AddSendTools(mcpServer *server.MCPServer) {
	tool := mcpg.NewTool("whatsapp_send",
		mcpg.WithDescription("Send a WhatsApp message. The `type` field selects what to send: text, image, video, audio, document, sticker, location, contact, poll, link, interactive (experimental native-flow buttons or image carousel, immediate only), forward an existing message, chat_presence (show or clear typing or recording audio for a phone number, LID, or group JID), or presence (set this account online/offline; no phone)."),
		mcpg.WithTitleAnnotation("Send WhatsApp Message"),
		mcpg.WithReadOnlyHintAnnotation(false),
		mcpg.WithDestructiveHintAnnotation(false),
		mcpg.WithIdempotentHintAnnotation(false),
		mcpg.WithRawInputSchema(json.RawMessage(sendSchema)),
	)
	mcpServer.AddTool(tool, s.handleSend)
}

func (s *SendHandler) handleSend(ctx context.Context, request mcpg.CallToolRequest) (*mcpg.CallToolResult, error) {
	ctx, _, err := resolveDeviceContext(ctx, request, s.resolver)
	if err != nil {
		return mcpg.NewToolResultError(err.Error()), nil
	}

	msgType, err := request.RequireString("type")
	if err != nil {
		return mcpg.NewToolResultError(err.Error()), nil
	}
	// Account-wide presence has no recipient, so it is handled before phone is required.
	if msgType == "presence" {
		if scheduleOptions(request).IsScheduled() {
			return mcpg.NewToolResultError("presence is sent immediately and cannot be scheduled"), nil
		}
		res, err := s.sendService.SendPresence(ctx, domainSend.PresenceRequest{Type: request.GetString("presence", "")})
		if err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultText(res.Status), nil
	}
	phone, err := request.RequireString("phone")
	if err != nil {
		return mcpg.NewToolResultError(err.Error()), nil
	}
	// Same as REST: a bare number gets @s.whatsapp.net, a bare ID over 15 digits gets @g.us.
	utils.SanitizePhone(&phone)

	// duration is optional; an explicit 0 turns expiry off, so absent must stay nil.
	var duration *int
	if _, ok := request.GetArguments()["duration"]; ok {
		d := request.GetInt("duration", 0)
		duration = &d
	}
	base := domainSend.BaseRequest{
		ScheduleOptions: scheduleOptions(request),
		Phone:           phone,
		Duration:        duration,
		IsForwarded:     request.GetBool("is_forwarded", false),
	}
	replyID := request.GetString("reply_message_id", "")

	mediaURL, upload, cleanup, err := mediaSource(request, msgType)
	if err != nil {
		return mcpg.NewToolResultError(err.Error()), nil
	}
	if cleanup != nil {
		defer cleanup()
	}
	var uploadMIME string
	if upload != nil && (msgType == "audio" || strings.TrimSpace(request.GetString("mime_type", "")) != "") {
		uploadMIME = upload.Header.Get("Content-Type")
	}

	var res domainSend.GenericResponse
	switch msgType {
	case "text":
		res, err = s.sendService.SendText(ctx, domainSend.MessageRequest{
			BackgroundColor: request.GetString("background_color", ""),
			TextColor:       request.GetString("text_color", ""),
			Font:            request.GetString("font", ""),
			BaseRequest:     base,
			Message:         request.GetString("message", ""),
			ReplyMessageID:  &replyID,
			Mentions:        request.GetStringSlice("mentions", nil),
			AllowReshare:    request.GetBool("allow_reshare", false),
			AsGroupStatus:   request.GetBool("as_group_status", false),
		})
	case "image":
		res, err = s.sendService.SendImage(ctx, domainSend.ImageRequest{
			BaseRequest:    base,
			ReplyMessageID: &replyID,
			ImageURL:       mediaURL,
			Image:          upload,
			Caption:        request.GetString("caption", ""),
			Mentions:       request.GetStringSlice("mentions", nil),
			ViewOnce:       request.GetBool("view_once", false),
			Compress:       request.GetBool("compress", true),
			HD:             request.GetBool("hd", false),
			AllowReshare:   request.GetBool("allow_reshare", false),
			AsGroupStatus:  request.GetBool("as_group_status", false),
		})
	case "video":
		res, err = s.sendService.SendVideo(ctx, domainSend.VideoRequest{
			BaseRequest:    base,
			ReplyMessageID: &replyID,
			VideoURL:       mediaURL,
			Video:          upload,
			Caption:        request.GetString("caption", ""),
			Mentions:       request.GetStringSlice("mentions", nil),
			ViewOnce:       request.GetBool("view_once", false),
			GifPlayback:    request.GetBool("gif_playback", false),
			AsNote:         request.GetBool("as_note", false),
			Compress:       request.GetBool("compress", false),
			HD:             request.GetBool("hd", false),
			AllowReshare:   request.GetBool("allow_reshare", false),
			AsGroupStatus:  request.GetBool("as_group_status", false),
		})
	case "audio":
		res, err = s.sendService.SendAudio(ctx, domainSend.AudioRequest{
			BaseRequest:    base,
			ReplyMessageID: &replyID,
			AudioURL:       mediaURL,
			Audio:          upload,
			MIMEType:       uploadMIME,
			PTT:            request.GetBool("ptt", false),
		})
	case "document":
		res, err = s.sendService.SendFile(ctx, domainSend.FileRequest{
			BaseRequest:    base,
			ReplyMessageID: &replyID,
			FileURL:        mediaURL,
			File:           upload,
			MIMEType:       uploadMIME,
			Caption:        request.GetString("caption", ""),
			Mentions:       request.GetStringSlice("mentions", nil),
		})
	case "sticker":
		res, err = s.sendService.SendSticker(ctx, domainSend.StickerRequest{
			BaseRequest:    base,
			ReplyMessageID: &replyID,
			StickerURL:     mediaURL,
			Sticker:        upload,
		})
	case "location":
		res, err = s.sendService.SendLocation(ctx, domainSend.LocationRequest{
			BaseRequest: base,
			Latitude:    request.GetString("latitude", ""),
			Longitude:   request.GetString("longitude", ""),
			Name:        request.GetString("name", ""),
			Address:     request.GetString("address", ""),
		})
	case "contact":
		res, err = s.sendService.SendContact(ctx, domainSend.ContactRequest{
			BaseRequest:  base,
			ContactName:  request.GetString("contact_name", ""),
			ContactPhone: request.GetString("contact_phone", ""),
		})
	case "poll":
		res, err = s.sendService.SendPoll(ctx, domainSend.PollRequest{
			BaseRequest: base,
			Question:    request.GetString("question", ""),
			Options:     request.GetStringSlice("options", nil),
			MaxAnswer:   request.GetInt("max_answer", 1),
		})
	case "link":
		res, err = s.sendService.SendLink(ctx, domainSend.LinkRequest{
			PreviewTitle:        request.GetString("preview_title", ""),
			PreviewDescription:  request.GetString("preview_description", ""),
			PreviewThumbnailURL: request.GetString("preview_thumbnail_url", ""),
			BaseRequest:         base,
			Link:                request.GetString("link", ""),
			Caption:             request.GetString("caption", ""),
		})
	case "forward":
		forwardReq := domainSend.ForwardRequest{
			ScheduleOptions: scheduleOptions(request),
			MessageID:       request.GetString("message_id", ""),
			Phone:           phone,
			Duration:        duration,
			ForceReupload:   request.GetBool("force_reupload", false),
		}
		res, err = s.sendService.SendForward(ctx, forwardReq)
	case "interactive":
		if base.IsScheduled() {
			return mcpg.NewToolResultError("interactive messages are sent immediately and cannot be scheduled"), nil
		}
		var interactiveReq domainSend.InteractiveRequest
		if err := request.BindArguments(&interactiveReq); err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		interactiveReq.Phone = phone
		res, err = s.sendService.SendInteractive(ctx, interactiveReq)
		if err == nil {
			// Keep the usecase's "recipient rendering is unverified" status instead of a plain success line.
			return mcpg.NewToolResultText(fmt.Sprintf("%s (message ID %s)", res.Status, res.MessageID)), nil
		}
	case "chat_presence":
		// BaseRequest carries the schedule options so the scheduling decorator can reject them.
		res, err = s.sendService.SendChatPresence(ctx, domainSend.ChatPresenceRequest{
			BaseRequest: base,
			Phone:       phone,
			Action:      request.GetString("action", ""),
		})
		if err == nil {
			return mcpg.NewToolResultText(res.Status), nil
		}
	default:
		return mcpg.NewToolResultError(fmt.Sprintf("unknown send type: %s", msgType)), nil
	}

	if err != nil {
		return sendError(err), nil
	}
	if res.ScheduleID != "" {
		return mcpg.NewToolResultStructured(res, fmt.Sprintf("%s scheduled with schedule_id %s, next run %s", msgType, res.ScheduleID, res.NextRunAt)), nil
	}
	return mcpg.NewToolResultText(fmt.Sprintf("%s sent successfully with ID %s", msgType, res.MessageID)), nil
}

// sendError reports a failed send. MCP has no status code, so a pacing refusal
// carries its code and retry time in the text and as structured content.
func sendError(err error) *mcpg.CallToolResult {
	var paced pkgError.SendPacingError
	if !errors.As(err, &paced) {
		return mcpg.NewToolResultError(err.Error())
	}
	result := mcpg.NewToolResultError(paced.ErrCode() + ": " + paced.Error())
	result.StructuredContent = map[string]any{"code": paced.ErrCode(), "retry_after": paced.RetryAfterSeconds()}
	return result
}

// mediaSource prepares an upload or URL before dispatch. The caller owns the
// multipart storage until the send usecase returns, including scheduled sends.
func mediaSource(request mcpg.CallToolRequest, field string) (*string, *multipart.FileHeader, func(), error) {
	if field == "document" {
		field = "file"
	}
	maxSize := config.MediaUploadLimit(field)
	if maxSize == 0 {
		return nil, nil, nil, nil
	}
	urlKey := field + "_url"
	content := request.GetString("content_base64", "")
	if content == "" {
		value := request.GetString(urlKey, "")
		return &value, nil, nil, nil
	}
	if request.GetString(urlKey, "") != "" {
		return nil, nil, nil, fmt.Errorf("use either %s or content_base64, not both", urlKey)
	}

	data, err := decodeInlineContent(content, maxSize)
	if err != nil {
		return nil, nil, nil, err
	}
	// The usecase joins the name to its media folder, so keep only the base name.
	filename := filepath.Base(strings.ReplaceAll(strings.TrimSpace(request.GetString("filename", "")), "\\", "/"))
	if filename == "." || filename == ".." || filename == "/" {
		filename = field
	}
	contentType, err := inlineContentType(request.GetString("mime_type", ""), filename, field, data)
	if err != nil {
		return nil, nil, nil, err
	}
	// SendImage uses the filename extension to encode the thumbnail and compressed image.
	ext := strings.ToLower(filepath.Ext(filename))
	if field == "image" && ext != ".jpg" && ext != ".jpeg" && ext != ".png" {
		switch contentType {
		case "image/jpeg", "image/jpg":
			filename += ".jpg"
		case "image/png":
			filename += ".png"
		}
	}
	upload, cleanup, err := utils.NewMultipartFile(field, filename, contentType, bytes.NewReader(data))
	if err != nil {
		return nil, nil, nil, fmt.Errorf("failed to read content_base64: %w", err)
	}
	return nil, upload, cleanup, nil
}

// decodeInlineContent decodes base64 content, with or without padding or a
// data-URL prefix, and rejects content over maxSize bytes.
func decodeInlineContent(content string, maxSize int64) ([]byte, error) {
	if strings.HasPrefix(content, "data:") {
		metadata, payload, ok := strings.Cut(content, ",")
		if !ok || !strings.HasSuffix(strings.ToLower(metadata), ";base64") {
			return nil, fmt.Errorf("content_base64 data URL must specify base64")
		}
		content = payload
	}
	content = strings.Join(strings.Fields(content), "")
	if int64(base64.RawStdEncoding.DecodedLen(len(strings.TrimRight(content, "=")))) > maxSize {
		return nil, fmt.Errorf("content_base64 is larger than the %d byte limit", maxSize)
	}
	encoding := base64.RawStdEncoding
	if strings.HasSuffix(content, "=") {
		encoding = base64.StdEncoding
	}
	data, err := encoding.DecodeString(content)
	if err != nil {
		return nil, fmt.Errorf("content_base64 is not valid base64: %w", err)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("content_base64 is empty")
	}
	return data, nil
}

// inlineContentType picks the MIME type send validation checks: the explicit
// mime_type, else the filename extension, else a sniff of the content.
func inlineContentType(explicit, filename, field string, data []byte) (string, error) {
	contentType := strings.TrimSpace(explicit)
	if contentType == "" {
		ext := strings.ToLower(filepath.Ext(filename))
		// System MIME databases return different aliases for these audio formats.
		if field == "audio" {
			switch ext {
			case ".m4a":
				return "audio/mp4", nil
			case ".aac":
				return "audio/aac", nil
			case ".flac":
				return "audio/flac", nil
			}
		}
		contentType = mime.TypeByExtension(ext)
	}
	if contentType == "" {
		contentType = http.DetectContentType(data)
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil || !strings.Contains(mediaType, "/") || strings.Contains(mediaType, "*") {
		return "", fmt.Errorf("mime_type must be a concrete media type such as application/pdf")
	}
	// Ogg audio sniffs as application/ogg, which audio validation does not list.
	if field == "audio" && mediaType == "application/ogg" {
		mediaType = "audio/ogg"
	}
	return mediaType, nil
}

func scheduleOptions(request mcpg.CallToolRequest) domainSend.ScheduleOptions {
	return domainSend.ScheduleOptions{
		ScheduledAt:     request.GetString("scheduled_at", ""),
		Timezone:        request.GetString("timezone", ""),
		Recurrence:      request.GetString("recurrence", ""),
		Weekdays:        request.GetIntSlice("weekdays", nil),
		DayOfMonth:      request.GetInt("day_of_month", 0),
		EndAt:           request.GetString("end_at", ""),
		OccurrenceLimit: request.GetInt("occurrence_limit", 0),
	}
}
