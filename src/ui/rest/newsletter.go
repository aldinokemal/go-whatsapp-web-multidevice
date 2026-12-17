package rest

import (
	"strconv"

	domainNewsletter "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/newsletter"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/gofiber/fiber/v3"
)

type Newsletter struct {
	Service domainNewsletter.INewsletterUsecase
}

func InitRestNewsletter(app fiber.Router, service domainNewsletter.INewsletterUsecase) Newsletter {
	rest := Newsletter{Service: service}
	app.Post("/newsletter/follow", rest.Follow)
	app.Post("/newsletter/unfollow", rest.Unfollow)
	app.Post("/newsletter/create", rest.Create)
	app.Post("/newsletter/mute", rest.setMute(true, "Success mute newsletter"))
	app.Post("/newsletter/unmute", rest.setMute(false, "Success unmute newsletter"))
	app.Get("/newsletter/info", rest.GetInfo)
	app.Get("/newsletter/directory", rest.Directory)
	app.Get("/newsletter/messages", rest.GetMessages)
	app.Get("/newsletter/message-updates", rest.GetMessageUpdates)
	app.Get("/newsletter/live-updates", rest.ListLiveUpdates)
	app.Post("/newsletter/live-updates", rest.SubscribeLiveUpdates)
	app.Delete("/newsletter/live-updates", rest.UnsubscribeLiveUpdates)
	app.Get("/newsletter/messages/:server_id/download", rest.DownloadMedia)
	return rest
}

func (controller *Newsletter) Follow(c fiber.Ctx) error {
	var request domainNewsletter.FollowRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)

	err = controller.Service.Follow(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success follow newsletter",
	})
}

func (controller *Newsletter) Create(c fiber.Ctx) error {
	var request domainNewsletter.CreateRequest
	if err := c.Bind().Body(&request); err != nil {
		panic(pkgError.ValidationError("Invalid newsletter request body"))
	}

	response, err := controller.Service.Create(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success create newsletter",
		Results: response,
	})
}

func (controller *Newsletter) setMute(mute bool, message string) fiber.Handler {
	return func(c fiber.Ctx) error {
		var request domainNewsletter.MuteRequest
		if err := c.Bind().Body(&request); err != nil {
			panic(pkgError.ValidationError("Invalid newsletter request body"))
		}
		utils.PanicIfNeeded(controller.Service.SetMute(c.Context(), request, mute))
		return c.JSON(utils.ResponseData{Status: 200, Code: "SUCCESS", Message: message})
	}
}

func (controller *Newsletter) GetInfo(c fiber.Ctx) error {
	var request domainNewsletter.GetInfoRequest
	err := c.Bind().Query(&request)
	utils.PanicIfNeeded(err)

	response, err := controller.Service.GetInfo(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success get newsletter info",
		Results: response,
	})
}

func (controller *Newsletter) Directory(c fiber.Ctx) error {
	var request domainNewsletter.DirectoryRequest
	utils.PanicIfNeeded(c.Bind().Query(&request))
	request.Limit = pageQueryInt(c, "limit")

	response, err := controller.Service.Directory(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success search newsletter directory",
		Results: response,
	})
}

func (controller *Newsletter) GetMessageUpdates(c fiber.Ctx) error {
	request := domainNewsletter.GetMessageUpdatesRequest{
		NewsletterID: c.Query("newsletter_id"),
		Count:        pageQueryInt(c, "count"),
		After:        pageQueryInt(c, "after"),
	}
	if c.Request().URI().QueryArgs().Has("since") {
		since, err := strconv.ParseInt(c.Query("since"), 10, 64)
		if err != nil {
			utils.PanicIfNeeded(pkgError.ValidationError("since: must be an integer."))
		}
		request.Since = since
	}

	response, err := controller.Service.GetMessageUpdates(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success get newsletter message updates",
		Results: response,
	})
}

func (controller *Newsletter) ListLiveUpdates(c fiber.Ctx) error {
	response, err := controller.Service.ListLiveUpdates(c.Context(), pageRequest(c))
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success list newsletter live updates",
		Results: response,
	})
}

func (controller *Newsletter) SubscribeLiveUpdates(c fiber.Ctx) error {
	var request domainNewsletter.LiveUpdatesRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)

	response, err := controller.Service.SubscribeLiveUpdates(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success subscribe newsletter live updates",
		Results: response,
	})
}

func (controller *Newsletter) UnsubscribeLiveUpdates(c fiber.Ctx) error {
	var request domainNewsletter.LiveUpdatesRequest
	err := c.Bind().Query(&request)
	utils.PanicIfNeeded(err)

	err = controller.Service.UnsubscribeLiveUpdates(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success unsubscribe newsletter live updates",
	})
}

func (controller *Newsletter) Unfollow(c fiber.Ctx) error {
	var request domainNewsletter.UnfollowRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)

	err = controller.Service.Unfollow(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success unfollow newsletter",
	})
}

func (controller *Newsletter) GetMessages(c fiber.Ctx) error {
	request := domainNewsletter.GetMessagesRequest{
		NewsletterID: c.Query("newsletter_id"),
		Count:        pageQueryInt(c, "count"),
		Before:       pageQueryInt(c, "before"),
	}

	response, err := controller.Service.GetMessages(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success get newsletter messages",
		Results: response,
	})
}

func (controller *Newsletter) DownloadMedia(c fiber.Ctx) error {
	var request domainNewsletter.DownloadMediaRequest
	err := c.Bind().Query(&request)
	utils.PanicIfNeeded(err)

	request.ServerID, err = strconv.Atoi(c.Params("server_id"))
	if err != nil {
		utils.PanicIfNeeded(pkgError.ValidationError("server_id: must be a valid integer."))
	}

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
