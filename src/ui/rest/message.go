package rest

import (
	"fmt"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainMessage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/message"
	domainSend "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/deviceapi"
	"github.com/gofiber/fiber/v3"
)

type Message struct {
	Service     domainMessage.IMessageUsecase
	SendService domainSend.ISendUsecase
}

func InitRestMessage(app fiber.Router, service domainMessage.IMessageUsecase, sendService domainSend.ISendUsecase) Message {
	rest := Message{Service: service, SendService: sendService}

	// Message action endpoints
	app.Post("/message/:message_id/poll-vote", rest.PollVote)
	app.Post("/message/:message_id/reaction", rest.ReactMessage)
	app.Post("/message/:message_id/revoke", rest.RevokeMessage)
	app.Post("/message/:message_id/delete", rest.DeleteMessage)
	app.Post("/message/:message_id/update", rest.UpdateMessage)
	app.Post("/message/:message_id/read", rest.MarkAsRead)
	app.Post("/message/:message_id/played", rest.MarkAsPlayed)
	app.Post("/message/:message_id/star", rest.StarMessage)
	app.Post("/message/:message_id/unstar", rest.UnstarMessage)
	app.Post("/message/:message_id/pin", rest.pin(true))
	app.Post("/message/:message_id/unpin", rest.pin(false))
	app.Post("/message/:message_id/forward", rest.ForwardMessage)
	app.Get("/message/:message_id/download", rest.DownloadMedia)
	return rest
}

func (controller *Message) RevokeMessage(c fiber.Ctx) error {
	var request domainMessage.RevokeRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)

	request.MessageID = messageIDParam(c)
	utils.SanitizePhone(&request.Phone)

	response, err := controller.Service.RevokeMessage(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: response.Status,
		Results: response,
	})
}

func (controller *Message) DeleteMessage(c fiber.Ctx) error {
	var request domainMessage.DeleteRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)

	request.MessageID = messageIDParam(c)
	utils.SanitizePhone(&request.Phone)

	err = controller.Service.DeleteMessage(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Message deleted successfully",
		Results: nil,
	})
}

func (controller *Message) UpdateMessage(c fiber.Ctx) error {
	var request domainMessage.UpdateMessageRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)

	request.MessageID = messageIDParam(c)
	utils.SanitizePhone(&request.Phone)

	response, err := controller.Service.UpdateMessage(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: response.Status,
		Results: response,
	})
}

func (controller *Message) PollVote(c fiber.Ctx) error {
	var request domainMessage.PollVoteRequest
	utils.PanicIfNeeded(c.Bind().Body(&request))
	id, err := url.PathUnescape(messageIDParam(c))
	if err != nil {
		return utils.ResponseError(c, "Invalid message ID")
	}
	request.MessageID = id
	utils.SanitizePhone(&request.Phone)
	response, err := controller.Service.PollVote(c.Context(), request)
	utils.PanicIfNeeded(err)
	return c.JSON(utils.ResponseData{Status: 200, Code: "SUCCESS", Message: response.Status, Results: response})
}

func (controller *Message) ReactMessage(c fiber.Ctx) error {
	var request domainMessage.ReactionRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)

	request.MessageID = messageIDParam(c)
	utils.SanitizePhone(&request.Phone)

	response, err := controller.Service.ReactMessage(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: response.Status,
		Results: response,
	})
}

func (controller *Message) MarkAsRead(c fiber.Ctx) error {
	var request domainMessage.MarkAsReadRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)

	request.MessageID = messageIDParam(c)
	utils.SanitizePhone(&request.Phone)

	response, err := controller.Service.MarkAsRead(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: response.Status,
		Results: response,
	})
}

func (controller *Message) MarkAsPlayed(c fiber.Ctx) error {
	var request domainMessage.MarkAsPlayedRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)

	request.MessageID = messageIDParam(c)
	utils.SanitizePhone(&request.Phone)

	response, err := controller.Service.MarkAsPlayed(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: response.Status,
		Results: response,
	})
}

func (controller *Message) StarMessage(c fiber.Ctx) error {
	var request domainMessage.StarRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)

	request.MessageID = messageIDParam(c)
	utils.SanitizePhone(&request.Phone)
	request.IsStarred = true

	err = controller.Service.StarMessage(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Starred message successfully",
		Results: nil,
	})
}

func (controller *Message) UnstarMessage(c fiber.Ctx) error {
	var request domainMessage.StarRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)

	request.MessageID = messageIDParam(c)
	utils.SanitizePhone(&request.Phone)
	request.IsStarred = false
	err = controller.Service.StarMessage(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Unstarred message successfully",
		Results: nil,
	})
}

func (controller *Message) pin(pinned bool) fiber.Handler {
	return func(c fiber.Ctx) error {
		var request domainMessage.PinRequest
		if err := c.Bind().Body(&request); err != nil {
			return utils.ResponseError(c, "Invalid pin request body")
		}

		request.MessageID = messageIDParam(c)
		utils.SanitizePhone(&request.Phone)
		request.IsPinned = pinned

		response, err := controller.Service.PinMessage(c.Context(), request)
		utils.PanicIfNeeded(err)

		return c.JSON(utils.ResponseData{
			Status:  200,
			Code:    "SUCCESS",
			Message: response.Status,
			Results: response,
		})
	}
}

func (controller *Message) ForwardMessage(c fiber.Ctx) error {
	var request domainSend.ForwardRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)

	request.MessageID = messageIDParam(c)
	utils.SanitizePhone(&request.Phone)

	response, err := controller.SendService.SendForward(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: response.Status,
		Results: response,
	})
}

func (controller *Message) DownloadMedia(c fiber.Ctx) error {
	var request domainMessage.DownloadMediaRequest

	request.MessageID = messageIDParam(c)
	request.Phone = c.Query("phone")
	utils.SanitizePhone(&request.Phone)

	response, err := controller.Service.DownloadMedia(c.Context(), request)
	utils.PanicIfNeeded(err)
	if response.FileURL == "" {
		response.FileURL = publicStaticFileURL(c, response.FilePath)
	}

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: response.Status,
		Results: response,
	})
}

func publicStaticFileURL(c fiber.Ctx, filePath string) string {
	staticPath := publicStaticPath(filePath)
	if staticPath == "" {
		return ""
	}
	// Host() keeps the port, Hostname() drops it.
	return fmt.Sprintf("%s://%s%s", c.Scheme(), c.Host(), deviceapi.StaticPath(c.Context(), staticPath))
}

func publicStaticPath(filePath string) string {
	if filePath == "" {
		return ""
	}

	normalizedPath := filepath.FromSlash(strings.ReplaceAll(filePath, "\\", "/"))
	rel, err := filepath.Rel("statics", normalizedPath)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}

	parts := strings.Split(filepath.ToSlash(rel), "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return config.StaticPrefix() + "/" + strings.Join(parts, "/")
}
