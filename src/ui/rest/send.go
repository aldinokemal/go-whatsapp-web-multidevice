package rest

import (
	"context"

	domainSend "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/deviceapi"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/mcp/oauth"
	"github.com/gofiber/fiber/v3"
)

type Send struct {
	Service domainSend.ISendUsecase
}

func InitRestSend(app fiber.Router, service domainSend.ISendUsecase) Send {
	rest := Send{Service: service}
	app.Post("/send/message", rest.SendText)
	app.Post("/send/interactive", rest.SendInteractive)
	app.Post("/send/interactive-reply", rest.SendInteractiveReply)
	app.Post("/send/image", rest.SendImage)
	app.Post("/send/file", rest.SendFile)
	app.Post("/send/video", rest.SendVideo)
	app.Post("/send/sticker", rest.SendSticker)
	app.Post("/send/contact", rest.SendContact)
	app.Post("/send/link", rest.SendLink)
	app.Post("/send/location", rest.SendLocation)
	app.Post("/send/audio", rest.SendAudio)
	app.Post("/send/poll", rest.SendPoll)
	app.Post("/send/presence", rest.SendPresence)
	app.Post("/send/chat-presence", rest.SendChatPresence)
	return rest
}

// SendInteractive binds an immediate interactive request and returns the send result.
func (controller *Send) SendInteractive(c fiber.Ctx) error {
	var request domainSend.InteractiveRequest
	utils.PanicIfNeeded(c.Bind().Body(&request))
	utils.SanitizePhone(&request.Phone)
	response, err := controller.Service.SendInteractive(c.Context(), request)
	utils.PanicIfNeeded(err)
	return c.JSON(utils.ResponseData{Status: 200, Code: "SUCCESS", Message: response.Status, Results: response})
}

// SendInteractiveReply answers a received list/buttons/template/native-flow message by option.
func (controller *Send) SendInteractiveReply(c fiber.Ctx) error {
	var request domainSend.InteractiveReplyRequest
	utils.PanicIfNeeded(c.Bind().Body(&request))
	utils.SanitizePhone(&request.Phone)
	response, err := controller.Service.SendInteractiveReply(c.Context(), request)
	utils.PanicIfNeeded(err)
	return c.JSON(utils.ResponseData{Status: 200, Code: "SUCCESS", Message: response.Status, Results: response})
}

// A reply can quote stored content into another chat. Check the bound ID
// before the sender can dispatch the message or enqueue it for later.
func canSendReply(c fiber.Ctx, id *string) bool {
	return id == nil || *id == "" || deviceapi.Allows(c.Context(), oauth.ScopeRead)
}

// Only immediate sends use a Chatwoot sender snapshot. Enqueue must lock
// the original registry slot so it cannot race device deletion.
func restSendContext(c fiber.Ctx, scheduled bool) context.Context {
	if scheduled {
		return c.Context()
	}
	return whatsapp.ContextForChatwootRESTSend(c.Context())
}

func (controller *Send) SendText(c fiber.Ctx) error {
	var request domainSend.MessageRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)
	if !canSendReply(c, request.ReplyMessageID) {
		return deviceapi.Forbidden(c)
	}

	utils.SanitizePhone(&request.Phone)

	response, err := controller.Service.SendText(restSendContext(c, request.IsScheduled()), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: response.Status,
		Results: response,
	})
}

func (controller *Send) SendImage(c fiber.Ctx) error {
	var request domainSend.ImageRequest
	request.Compress = true

	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)
	if !canSendReply(c, request.ReplyMessageID) {
		return deviceapi.Forbidden(c)
	}

	file, err := c.FormFile("image")
	if err == nil {
		request.Image = file
	}

	utils.SanitizePhone(&request.Phone)

	response, err := controller.Service.SendImage(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: response.Status,
		Results: response,
	})
}

func (controller *Send) SendFile(c fiber.Ctx) error {
	var request domainSend.FileRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)
	if !canSendReply(c, request.ReplyMessageID) {
		return deviceapi.Forbidden(c)
	}
	request.MIMEType = "" // Explicit MIME overrides belong to MCP inline uploads.

	// Try to get file but ignore error if not provided (e.g. file_url is used instead)
	if file, errFile := c.FormFile("file"); errFile == nil {
		request.File = file
	}

	utils.SanitizePhone(&request.Phone)

	response, err := controller.Service.SendFile(restSendContext(c, request.IsScheduled()), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: response.Status,
		Results: response,
	})
}

func (controller *Send) SendVideo(c fiber.Ctx) error {
	var request domainSend.VideoRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)
	if !canSendReply(c, request.ReplyMessageID) {
		return deviceapi.Forbidden(c)
	}

	// Try to get file but ignore error if not provided
	if videoFile, errFile := c.FormFile("video"); errFile == nil {
		request.Video = videoFile
	}

	utils.SanitizePhone(&request.Phone)

	response, err := controller.Service.SendVideo(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: response.Status,
		Results: response,
	})
}

func (controller *Send) SendSticker(c fiber.Ctx) error {
	var request domainSend.StickerRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)
	if !canSendReply(c, request.ReplyMessageID) {
		return deviceapi.Forbidden(c)
	}

	// Try to get file but ignore error if not provided
	if stickerFile, errFile := c.FormFile("sticker"); errFile == nil {
		request.Sticker = stickerFile
	}

	utils.SanitizePhone(&request.Phone)

	response, err := controller.Service.SendSticker(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: response.Status,
		Results: response,
	})
}

func (controller *Send) SendContact(c fiber.Ctx) error {
	var request domainSend.ContactRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)

	utils.SanitizePhone(&request.Phone)

	response, err := controller.Service.SendContact(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: response.Status,
		Results: response,
	})
}

func (controller *Send) SendLink(c fiber.Ctx) error {
	var request domainSend.LinkRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)

	utils.SanitizePhone(&request.Phone)

	response, err := controller.Service.SendLink(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: response.Status,
		Results: response,
	})
}

func (controller *Send) SendLocation(c fiber.Ctx) error {
	var request domainSend.LocationRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)

	utils.SanitizePhone(&request.Phone)

	response, err := controller.Service.SendLocation(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: response.Status,
		Results: response,
	})
}

func (controller *Send) SendAudio(c fiber.Ctx) error {
	var request domainSend.AudioRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)
	if !canSendReply(c, request.ReplyMessageID) {
		return deviceapi.Forbidden(c)
	}
	request.MIMEType = "" // Only MCP inline uploads supply this override.

	// Try to get file but ignore error if not provided
	if audioFile, errFile := c.FormFile("audio"); errFile == nil {
		request.Audio = audioFile
	}

	utils.SanitizePhone(&request.Phone)

	response, err := controller.Service.SendAudio(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: response.Status,
		Results: response,
	})
}

func (controller *Send) SendPoll(c fiber.Ctx) error {
	var request domainSend.PollRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)

	utils.SanitizePhone(&request.Phone)

	response, err := controller.Service.SendPoll(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: response.Status,
		Results: response,
	})
}

func (controller *Send) SendPresence(c fiber.Ctx) error {
	var request domainSend.PresenceRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)

	response, err := controller.Service.SendPresence(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: response.Status,
		Results: response,
	})
}

func (controller *Send) SendChatPresence(c fiber.Ctx) error {
	var request domainSend.ChatPresenceRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)

	utils.SanitizePhone(&request.Phone)

	response, err := controller.Service.SendChatPresence(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: response.Status,
		Results: response,
	})
}
