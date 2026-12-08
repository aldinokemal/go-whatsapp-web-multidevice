package rest

import (
	"context"

	domainUser "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/user"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/gofiber/fiber/v3"
)

type User struct {
	Service domainUser.IUserUsecase
}

func InitRestUser(app fiber.Router, service domainUser.IUserUsecase) User {
	rest := User{Service: service}
	app.Get("/user/info", rest.UserInfo)
	app.Get("/user/avatar", rest.UserAvatar)
	app.Post("/user/avatar", rest.UserChangeAvatar)
	app.Post("/user/pushname", rest.UserChangePushName)
	app.Get("/user/my/privacy", rest.UserMyPrivacySetting)
	app.Get("/user/my/groups", rest.UserMyListGroups)
	app.Get("/user/my/newsletters", rest.UserMyListNewsletter)
	app.Get("/user/my/contacts", rest.UserMyListContacts)
	if detailed, ok := service.(domainUser.IUserContactsDetailed); ok {
		app.Get("/user/my/contacts/detailed", userMyListContactsDetailed(detailed))
	}
	app.Get("/user/check", rest.UserCheck)
	app.Post("/user/presence/subscribe", rest.UserSubscribePresence)
	app.Get("/user/business-profile", rest.UserBusinessProfile)
	if blocklist, ok := service.(domainUser.IUserBlocklist); ok {
		app.Get("/user/my/blocklist", func(c fiber.Ctx) error {
			ctx := whatsapp.ContextWithDevice(c.Context(), getDeviceFromCtx(c))
			response, err := blocklist.MyBlocklist(ctx, pageRequest(c))
			utils.PanicIfNeeded(err)
			return c.JSON(utils.ResponseData{Status: 200, Code: "SUCCESS", Message: "Success get blocklist", Results: response})
		})
		app.Post("/user/block", changeBlocklist(blocklist.Block, "Success block user"))
		app.Post("/user/unblock", changeBlocklist(blocklist.Unblock, "Success unblock user"))
	}

	return rest
}

func changeBlocklist(update func(context.Context, domainUser.BlockRequest) (domainUser.BlocklistResponse, error), message string) fiber.Handler {
	return func(c fiber.Ctx) error {
		var request domainUser.BlockRequest
		if err := c.Bind().Body(&request); err != nil {
			panic(pkgError.ValidationError("Invalid blocklist request body"))
		}
		ctx := whatsapp.ContextWithDevice(c.Context(), getDeviceFromCtx(c))
		response, err := update(ctx, request)
		utils.PanicIfNeeded(err)
		return c.JSON(utils.ResponseData{Status: 200, Code: "SUCCESS", Message: message, Results: response})
	}
}

func (controller *User) UserInfo(c fiber.Ctx) error {
	var request domainUser.InfoRequest
	err := c.Bind().Query(&request)
	utils.PanicIfNeeded(err)

	utils.SanitizePhone(&request.Phone)

	ctx := whatsapp.ContextWithDevice(c.Context(), getDeviceFromCtx(c))

	response, err := controller.Service.Info(ctx, request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success get user info",
		Results: response,
	})
}

func (controller *User) UserAvatar(c fiber.Ctx) error {
	var request domainUser.AvatarRequest
	err := c.Bind().Query(&request)
	utils.PanicIfNeeded(err)

	utils.SanitizePhone(&request.Phone)

	ctx := whatsapp.ContextWithDevice(c.Context(), getDeviceFromCtx(c))

	response, err := controller.Service.Avatar(ctx, request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success get avatar",
		Results: response,
	})
}

func (controller *User) UserChangeAvatar(c fiber.Ctx) error {
	var request domainUser.ChangeAvatarRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)

	request.Avatar, err = c.FormFile("avatar")
	utils.PanicIfNeeded(err)

	ctx := whatsapp.ContextWithDevice(c.Context(), getDeviceFromCtx(c))

	err = controller.Service.ChangeAvatar(ctx, request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success change avatar",
	})
}

func (controller *User) UserMyPrivacySetting(c fiber.Ctx) error {
	ctx := whatsapp.ContextWithDevice(c.Context(), getDeviceFromCtx(c))
	response, err := controller.Service.MyPrivacySetting(ctx)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success get privacy",
		Results: response,
	})
}

func (controller *User) UserSubscribePresence(c fiber.Ctx) error {
	var request domainUser.SubscribePresenceRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)

	utils.SanitizePhone(&request.Phone)

	ctx := whatsapp.ContextWithDevice(c.Context(), getDeviceFromCtx(c))

	response, err := controller.Service.SubscribePresence(ctx, request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success subscribe to user presence",
		Results: response,
	})
}

func (controller *User) UserMyListGroups(c fiber.Ctx) error {
	deviceVal := c.Locals("device")
	ctx := c.Context()
	if device, ok := deviceVal.(*whatsapp.DeviceInstance); ok {
		ctx = whatsapp.ContextWithDevice(ctx, device)
	}

	response, err := controller.Service.MyListGroups(ctx, domainUser.MyListGroupsRequest{
		Search: c.Query("search"),
		Limit:  pageQueryInt(c, "limit"),
		Offset: pageQueryInt(c, "offset"),
	})
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success get list groups",
		Results: response,
	})
}

func (controller *User) UserMyListNewsletter(c fiber.Ctx) error {
	ctx := whatsapp.ContextWithDevice(c.Context(), getDeviceFromCtx(c))
	response, err := controller.Service.MyListNewsletter(ctx, pageRequest(c))
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success get list newsletter",
		Results: response,
	})
}

func (controller *User) UserMyListContacts(c fiber.Ctx) error {
	ctx := whatsapp.ContextWithDevice(c.Context(), getDeviceFromCtx(c))
	response, err := controller.Service.MyListContacts(ctx, pageRequest(c))
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success get list contacts",
		Results: response,
	})
}

func userMyListContactsDetailed(service domainUser.IUserContactsDetailed) fiber.Handler {
	return func(c fiber.Ctx) error {
		ctx := whatsapp.ContextWithDevice(c.Context(), getDeviceFromCtx(c))
		response, err := service.MyListContactsDetailed(ctx, pageRequest(c))
		utils.PanicIfNeeded(err)

		return c.JSON(utils.ResponseData{
			Status:  200,
			Code:    "SUCCESS",
			Message: "Success get detailed contacts",
			Results: response,
		})
	}
}

func (controller *User) UserChangePushName(c fiber.Ctx) error {
	var request domainUser.ChangePushNameRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)

	err = controller.Service.ChangePushName(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success change push name",
	})
}

func (controller *User) UserCheck(c fiber.Ctx) error {
	var request domainUser.CheckRequest
	err := c.Bind().Query(&request)
	utils.PanicIfNeeded(err)

	response, err := controller.Service.IsOnWhatsApp(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success check user",
		Results: response,
	})
}

func (controller *User) UserBusinessProfile(c fiber.Ctx) error {
	var request domainUser.BusinessProfileRequest
	err := c.Bind().Query(&request)
	utils.PanicIfNeeded(err)

	utils.SanitizePhone(&request.Phone)

	ctx := whatsapp.ContextWithDevice(c.Context(), getDeviceFromCtx(c))

	response, err := controller.Service.BusinessProfile(ctx, request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success get business profile",
		Results: response,
	})
}

func getDeviceFromCtx(c fiber.Ctx) *whatsapp.DeviceInstance {
	if c == nil {
		return nil
	}
	if device, ok := c.Locals("device").(*whatsapp.DeviceInstance); ok {
		return device
	}
	return nil
}
