package rest

import (
	"strings"

	domainChat "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chat"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/gofiber/fiber/v3"
)

func (controller *Chat) ListLabels(c fiber.Ctx) error {
	response, err := controller.Service.ListLabels(c.Context(), pageRequest(c))
	utils.PanicIfNeeded(err)
	return c.JSON(utils.ResponseData{Status: 200, Code: "SUCCESS", Message: "Success get labels", Results: response})
}

func (controller *Chat) CreateLabel(c fiber.Ctx) error {
	var request domainChat.CreateLabelRequest
	if err := c.Bind().Body(&request); err != nil {
		return c.Status(400).JSON(utils.ResponseData{Status: 400, Code: "BAD_REQUEST", Message: "Invalid request body"})
	}
	response, err := controller.Service.CreateLabel(c.Context(), request)
	utils.PanicIfNeeded(err)
	return c.JSON(utils.ResponseData{Status: 200, Code: "SUCCESS", Message: "Label created", Results: response})
}

func (controller *Chat) UpdateLabel(c fiber.Ctx) error {
	var request domainChat.UpdateLabelRequest
	if err := c.Bind().Body(&request); err != nil {
		return c.Status(400).JSON(utils.ResponseData{Status: 400, Code: "BAD_REQUEST", Message: "Invalid request body"})
	}
	request.LabelID = strings.Clone(c.Params("label_id"))
	response, err := controller.Service.UpdateLabel(c.Context(), request)
	utils.PanicIfNeeded(err)
	return c.JSON(utils.ResponseData{Status: 200, Code: "SUCCESS", Message: "Label updated", Results: response})
}

func (controller *Chat) DeleteLabel(c fiber.Ctx) error {
	utils.PanicIfNeeded(controller.Service.DeleteLabel(c.Context(), domainChat.DeleteLabelRequest{LabelID: strings.Clone(c.Params("label_id"))}))
	return c.JSON(utils.ResponseData{Status: 200, Code: "SUCCESS", Message: "Label deleted"})
}

func (controller *Chat) LabelChat(c fiber.Ctx) error {
	chatJID, err := chatJIDParam(c)
	if err != nil {
		return c.Status(400).JSON(utils.ResponseData{Status: 400, Code: "BAD_REQUEST", Message: "invalid chat_jid path parameter: " + err.Error()})
	}
	var request domainChat.LabelChatRequest
	if err := c.Bind().Body(&request); err != nil {
		return c.Status(400).JSON(utils.ResponseData{Status: 400, Code: "BAD_REQUEST", Message: "Invalid request body"})
	}
	// Route JID is authoritative; a body chat_jid must never override it.
	request.ChatJID = chatJID
	response, err := controller.Service.LabelChat(c.Context(), request)
	utils.PanicIfNeeded(err)
	message := "Label removed from chat"
	if response.Labeled {
		message = "Label added to chat"
	}
	return c.JSON(utils.ResponseData{Status: 200, Code: "SUCCESS", Message: message, Results: response})
}
