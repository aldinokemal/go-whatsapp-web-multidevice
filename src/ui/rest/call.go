package rest

import (
	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainCall "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/call"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/gofiber/fiber/v3"
)

type Call struct {
	Service domainCall.ICallUsecase
}

func InitRestCall(app fiber.Router, service domainCall.ICallUsecase) Call {
	rest := Call{Service: service}
	app.Post("/call/reject", rest.RejectCall)
	app.Get("/call/logs", rest.ListCallLogs)
	if config.WhatsappVoIPEnabled {
		app.Post("/call/start", rest.StartCall)
		app.Post("/call/answer", rest.AnswerCall)
		app.Post("/call/hangup", rest.HangupCall)
		app.Get("/call/status", rest.CallStatus)
		app.Post("/call/media", rest.ControlMedia)
		app.Get("/call/recording", rest.Recording)
	}
	return rest
}

func (controller *Call) ControlMedia(c fiber.Ctx) error {
	var request domainCall.MediaRequest
	utils.PanicIfNeeded(c.Bind().Body(&request))
	if request.Action == "play" {
		request.Audio, _ = c.FormFile("audio")
	}
	status, err := controller.Service.ControlMedia(c.Context(), c.Get("X-Call-Token"), request)
	return callResponse(c, status, err)
}

func (controller *Call) Recording(c fiber.Ctx) error {
	wav, err := controller.Service.Recording(c.Context(), c.Query("call_id"), c.Get("X-Call-Token"))
	utils.PanicIfNeeded(err)
	c.Set("Cache-Control", "no-store")
	c.Set("Content-Type", "audio/wav")
	c.Set("Content-Disposition", `attachment; filename="call.wav"`)
	return c.Send(wav)
}

func (controller *Call) StartCall(c fiber.Ctx) error {
	var request domainCall.StartCallRequest
	utils.PanicIfNeeded(c.Bind().Body(&request))
	status, err := controller.Service.StartCall(c.Context(), request)
	return callResponse(c, status, err)
}

func (controller *Call) AnswerCall(c fiber.Ctx) error {
	var request domainCall.AnswerCallRequest
	utils.PanicIfNeeded(c.Bind().Body(&request))
	status, err := controller.Service.AnswerCall(c.Context(), request)
	return callResponse(c, status, err)
}

func (controller *Call) HangupCall(c fiber.Ctx) error {
	var request struct {
		CallID string `json:"call_id" form:"call_id"`
	}
	utils.PanicIfNeeded(c.Bind().Body(&request))
	status, err := controller.Service.HangupCall(c.Context(), request.CallID)
	return callResponse(c, status, err)
}

func (controller *Call) CallStatus(c fiber.Ctx) error {
	details := optionalQueryBool(c, "details")
	status, err := controller.Service.CallStatus(c.Context(), details != nil && *details)
	return callResponse(c, status, err)
}

func callResponse(c fiber.Ctx, status domainCall.CallStatus, err error) error {
	utils.PanicIfNeeded(err)
	c.Set("Cache-Control", "no-store")
	return c.JSON(utils.ResponseData{Status: 200, Code: "SUCCESS", Message: "Voice call status", Results: status})
}

func (controller *Call) RejectCall(c fiber.Ctx) error {
	var request domainCall.RejectCallRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)

	err = controller.Service.RejectCall(
		c.Context(),
		request.CallerJID,
		request.CallID,
	)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Call rejected successfully",
		Results: nil,
	})
}

func (controller *Call) ListCallLogs(c fiber.Ctx) error {
	request := domainCall.ListCallLogsRequest{
		Limit:   pageQueryInt(c, "limit"),
		Offset:  pageQueryInt(c, "offset"),
		ChatJID: c.Query("chat_jid"),
	}

	response, err := controller.Service.ListCallLogs(
		c.Context(),
		request,
	)
	utils.PanicIfNeeded(err)

	c.Set("Cache-Control", "no-store")
	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success get call logs",
		Results: response,
	})
}
