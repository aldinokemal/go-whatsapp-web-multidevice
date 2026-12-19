package rest

import (
	"net/url"
	"strings"

	domainChat "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chat"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/gofiber/fiber/v3"
)

type Chat struct {
	Service domainChat.IChatUsecase
}

func InitRestChat(app fiber.Router, service domainChat.IChatUsecase) Chat {
	rest := Chat{Service: service}

	// Chat endpoints
	app.Get("/chats", rest.ListChats)
	app.Get("/chat/:chat_jid/messages", rest.GetChatMessages)
	app.Post("/chat/:chat_jid/delete", rest.DeleteChat)
	app.Post("/chat/:chat_jid/pin", rest.PinChat)
	app.Post("/chat/:chat_jid/disappearing", rest.SetDisappearingTimer)
	app.Post("/chat/:chat_jid/archive", rest.ArchiveChat)
	app.Post("/chat/:chat_jid/read", rest.MarkChatAsRead)
	app.Post("/chat/:chat_jid/mute", rest.MuteChat)
	app.Post("/chat/:chat_jid/history", rest.RequestChatHistory)
	app.Post("/chat/:chat_jid/label", rest.LabelChat)
	app.Get("/labels", rest.ListLabels)
	app.Post("/labels", rest.CreateLabel)
	app.Patch("/labels/:label_id", rest.UpdateLabel)
	app.Delete("/labels/:label_id", rest.DeleteLabel)

	return rest
}

func (controller *Chat) DeleteChat(c fiber.Ctx) error {
	jid, err := chatJIDParam(c)
	if err != nil {
		return utils.ResponseError(c, "Invalid chat_jid")
	}
	utils.SanitizePhone(&jid)
	utils.PanicIfNeeded(controller.Service.DeleteChat(c.Context(), domainChat.DeleteChatRequest{ChatJID: jid}))
	return c.JSON(utils.ResponseData{Status: 200, Code: "SUCCESS", Message: "Chat deleted"})
}

func (controller *Chat) ListChats(c fiber.Ctx) error {
	var request domainChat.ListChatsRequest

	// Parse query parameters
	request.Limit = pageQueryInt(c, "limit")
	request.Offset = pageQueryInt(c, "offset")
	request.Search = c.Query("search", "")
	if filter := optionalQueryBool(c, "has_media"); filter != nil {
		request.HasMedia = *filter
	}
	request.Archived = optionalQueryBool(c, "archived")
	request.LabelID = c.Query("label_id", "")
	if include := optionalQueryBool(c, "include_labels"); include != nil {
		request.IncludeLabels = *include
	}

	response, err := controller.Service.ListChats(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success get chat list",
		Results: response,
	})
}

func (controller *Chat) GetChatMessages(c fiber.Ctx) error {
	var request domainChat.GetChatMessagesRequest

	// Parse path parameter
	chatJID, err := chatJIDParam(c)
	if err != nil {
		return c.Status(400).JSON(utils.ResponseData{
			Status:  400,
			Code:    "BAD_REQUEST",
			Message: "invalid chat_jid path parameter: " + err.Error(),
			Results: nil,
		})
	}
	request.ChatJID = chatJID

	// Parse query parameters
	request.Limit = pageQueryInt(c, "limit")
	request.Offset = pageQueryInt(c, "offset")
	if filter := optionalQueryBool(c, "media_only"); filter != nil {
		request.MediaOnly = *filter
	}
	request.Search = c.Query("search", "")

	// Parse time filters
	if startTime := c.Query("start_time"); startTime != "" {
		request.StartTime = &startTime
	}
	if endTime := c.Query("end_time"); endTime != "" {
		request.EndTime = &endTime
	}

	// Parse is_from_me filter
	request.IsFromMe = optionalQueryBool(c, "is_from_me")
	if include := optionalQueryBool(c, "include_labels"); include != nil {
		request.IncludeLabels = *include
	}

	response, err := controller.Service.GetChatMessages(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success get chat messages",
		Results: response,
	})
}

func (controller *Chat) PinChat(c fiber.Ctx) error {
	var request domainChat.PinChatRequest

	// Parse path parameter
	chatJID, err := chatJIDParam(c)
	if err != nil {
		return c.Status(400).JSON(utils.ResponseData{
			Status:  400,
			Code:    "BAD_REQUEST",
			Message: "invalid chat_jid path parameter: " + err.Error(),
			Results: nil,
		})
	}

	// Parse JSON body
	if err := c.Bind().Body(&request); err != nil {
		return c.Status(400).JSON(utils.ResponseData{
			Status:  400,
			Code:    "BAD_REQUEST",
			Message: "Invalid request body",
			Results: nil,
		})
	}
	request.ChatJID = chatJID

	response, err := controller.Service.PinChat(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: response.Message,
		Results: response,
	})
}

func (controller *Chat) SetDisappearingTimer(c fiber.Ctx) error {
	var request domainChat.SetDisappearingTimerRequest

	// Parse path parameter
	chatJID, err := chatJIDParam(c)
	if err != nil {
		return c.Status(400).JSON(utils.ResponseData{
			Status:  400,
			Code:    "BAD_REQUEST",
			Message: "invalid chat_jid path parameter: " + err.Error(),
			Results: nil,
		})
	}

	// Parse JSON body
	if err := c.Bind().Body(&request); err != nil {
		return c.Status(400).JSON(utils.ResponseData{
			Status:  400,
			Code:    "BAD_REQUEST",
			Message: "Invalid request body",
			Results: nil,
		})
	}
	request.ChatJID = chatJID

	response, err := controller.Service.SetDisappearingTimer(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: response.Message,
		Results: response,
	})
}

func (controller *Chat) ArchiveChat(c fiber.Ctx) error {
	var request domainChat.ArchiveChatRequest

	// Parse path parameter
	chatJID, err := chatJIDParam(c)
	if err != nil {
		return c.Status(400).JSON(utils.ResponseData{
			Status:  400,
			Code:    "BAD_REQUEST",
			Message: "invalid chat_jid path parameter: " + err.Error(),
			Results: nil,
		})
	}

	// Parse JSON body
	if err := c.Bind().Body(&request); err != nil {
		return c.Status(400).JSON(utils.ResponseData{
			Status:  400,
			Code:    "BAD_REQUEST",
			Message: "Invalid request body",
			Results: nil,
		})
	}
	request.ChatJID = chatJID

	response, err := controller.Service.ArchiveChat(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: response.Message,
		Results: response,
	})
}

func (controller *Chat) MarkChatAsRead(c fiber.Ctx) error {
	var request domainChat.MarkChatAsReadRequest

	// Parse path parameter
	chatJID, err := chatJIDParam(c)
	if err != nil {
		return c.Status(400).JSON(utils.ResponseData{
			Status:  400,
			Code:    "BAD_REQUEST",
			Message: "invalid chat_jid path parameter: " + err.Error(),
			Results: nil,
		})
	}

	// Parse JSON body
	if err := c.Bind().Body(&request); err != nil {
		return c.Status(400).JSON(utils.ResponseData{
			Status:  400,
			Code:    "BAD_REQUEST",
			Message: "Invalid request body",
			Results: nil,
		})
	}
	// Route JID is authoritative; a body chat_jid must never override it.
	request.ChatJID = chatJID

	response, err := controller.Service.MarkChatAsRead(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: response.Message,
		Results: response,
	})
}

func chatBadRequest(c fiber.Ctx, message string) error {
	return c.Status(fiber.StatusBadRequest).JSON(utils.ResponseData{Code: "BAD_REQUEST", Message: message})
}

func (controller *Chat) MuteChat(c fiber.Ctx) error {
	chatJID, err := chatJIDParam(c)
	if err != nil {
		return chatBadRequest(c, "invalid chat_jid path parameter: "+err.Error())
	}
	if !c.Is("json") {
		return chatBadRequest(c, "Content-Type must be application/json")
	}
	// Omission keeps the default zero. Explicit JSON null clears the pointer.
	body := struct {
		Muted           *bool  `json:"muted"`
		DurationSeconds *int64 `json:"duration_seconds"`
	}{DurationSeconds: new(int64)}
	if err := c.Bind().JSON(&body); err != nil {
		return chatBadRequest(c, "Invalid request body")
	}
	if body.DurationSeconds == nil {
		return chatBadRequest(c, "duration_seconds cannot be null; omit it or send 0 to mute always")
	}

	response, err := controller.Service.MuteChat(c.Context(), domainChat.MuteChatRequest{
		ChatJID:         chatJID,
		Muted:           body.Muted,
		DurationSeconds: *body.DurationSeconds,
	})
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: response.Message,
		Results: response,
	})
}

func (controller *Chat) RequestChatHistory(c fiber.Ctx) error {
	var request domainChat.RequestChatHistoryRequest

	// Parse path parameter
	chatJID, err := chatJIDParam(c)
	if err != nil {
		return c.Status(400).JSON(utils.ResponseData{
			Status:  400,
			Code:    "BAD_REQUEST",
			Message: "invalid chat_jid path parameter: " + err.Error(),
			Results: nil,
		})
	}
	// Parse JSON body (optional — count defaults when the body is empty).
	// Fiber v3.4.0's Bind().Body() picks a binder from Content-Type and
	// returns ErrUnprocessableEntity when the body is empty and no
	// Content-Type is set, so binding is skipped for an empty body.
	if len(c.Body()) > 0 {
		if err := c.Bind().Body(&request); err != nil {
			return c.Status(400).JSON(utils.ResponseData{
				Status:  400,
				Code:    "BAD_REQUEST",
				Message: "Invalid request body",
				Results: nil,
			})
		}
	}
	// Route JID is authoritative; a body chat_jid must never override it.
	request.ChatJID = chatJID

	response, err := controller.Service.RequestChatHistory(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "History sync requested successfully",
		Results: response,
	})
}

// chatJIDParam returns the chat_jid path parameter with percent-encoding
// decoded. Fiber does not unescape path params, so URL-encoding clients send
// "...%40g.us" which would miss every chat-storage lookup. strings.Clone
// detaches the no-escapes passthrough from fiber's reusable param buffer.
func chatJIDParam(c fiber.Ctx) (string, error) {
	decoded, err := url.PathUnescape(c.Params("chat_jid"))
	if err != nil {
		return "", err
	}
	return strings.Clone(decoded), nil
}
