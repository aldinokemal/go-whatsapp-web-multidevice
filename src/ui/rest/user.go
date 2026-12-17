package rest

import (
	"context"

	domainUser "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/user"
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
	app.Delete("/user/avatar", rest.UserRemoveAvatar)
	app.Post("/user/about", rest.ChangeAbout)
	app.Post("/user/pushname", rest.UserChangePushName)
	app.Get("/user/my/privacy", rest.UserMyPrivacySetting)
	app.Post("/user/my/privacy", rest.UserChangePrivacySetting)
	app.Get("/user/my/groups", rest.UserMyListGroups)
	app.Get("/user/my/newsletters", rest.UserMyListNewsletter)
	app.Get("/user/my/contacts", rest.UserMyListContacts)
	app.Get("/user/my/contacts/detailed", rest.UserMyListContactsDetailed)
	app.Get("/user/my/blocklist", rest.UserMyBlocklist)
	app.Get("/user/check", rest.UserCheck)
	app.Get("/user/lid", rest.UserLID)
	app.Post("/user/presence/subscribe", rest.UserSubscribePresence)
	app.Get("/user/business-profile", rest.UserBusinessProfile)
	app.Post("/user/block", func(c fiber.Ctx) error {
		return changeBlocklist(c, service.Block, "Success block user")
	})
	app.Post("/user/unblock", func(c fiber.Ctx) error {
		return changeBlocklist(c, service.Unblock, "Success unblock user")
	})

	return rest
}

func (controller *User) UserMyBlocklist(c fiber.Ctx) error {
	response, err := controller.Service.MyBlocklist(c.Context(), pageRequest(c))
	utils.PanicIfNeeded(err)
	return c.JSON(utils.ResponseData{Status: 200, Code: "SUCCESS", Message: "Success get blocklist", Results: response})
}

func changeBlocklist(c fiber.Ctx, update func(context.Context, domainUser.BlockRequest) (domainUser.BlocklistResponse, error), message string) error {
	var request domainUser.BlockRequest
	if err := c.Bind().Body(&request); err != nil {
		panic(pkgError.ValidationError("Invalid blocklist request body"))
	}
	response, err := update(c.Context(), request)
	utils.PanicIfNeeded(err)
	return c.JSON(utils.ResponseData{Status: 200, Code: "SUCCESS", Message: message, Results: response})
}

func (controller *User) UserInfo(c fiber.Ctx) error {
	var request domainUser.InfoRequest
	err := c.Bind().Query(&request)
	utils.PanicIfNeeded(err)

	utils.SanitizePhone(&request.Phone)

	response, err := controller.Service.Info(c.Context(), request)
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

	response, err := controller.Service.Avatar(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success get avatar",
		Results: response,
	})
}

func (controller *User) UserChangeAvatar(c fiber.Ctx) error {
	avatar, err := c.FormFile("avatar")
	if err != nil {
		panic(pkgError.ValidationError("avatar: expected a multipart file."))
	}

	err = controller.Service.ChangeAvatar(c.Context(), domainUser.ChangeAvatarRequest{Avatar: avatar})
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success change avatar",
	})
}

func (controller *User) UserRemoveAvatar(c fiber.Ctx) error {
	utils.PanicIfNeeded(controller.Service.RemoveAvatar(c.Context()))

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success remove avatar",
	})
}

func (controller *User) UserMyPrivacySetting(c fiber.Ctx) error {
	response, err := controller.Service.MyPrivacySetting(c.Context())
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success get privacy",
		Results: response,
	})
}

func (controller *User) UserChangePrivacySetting(c fiber.Ctx) error {
	var request domainUser.ChangePrivacySettingRequest
	utils.PanicIfNeeded(c.Bind().Body(&request))

	response, err := controller.Service.ChangePrivacySetting(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success change privacy",
		Results: response,
	})
}

func (controller *User) UserSubscribePresence(c fiber.Ctx) error {
	var request domainUser.SubscribePresenceRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)

	utils.SanitizePhone(&request.Phone)

	response, err := controller.Service.SubscribePresence(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success subscribe to user presence",
		Results: response,
	})
}

func (controller *User) UserMyListGroups(c fiber.Ctx) error {
	participants := optionalQueryBool(c, "participants")
	response, err := controller.Service.MyListGroups(c.Context(), domainUser.MyListGroupsRequest{
		Search:       c.Query("search"),
		Limit:        queryInt(c, "limit"),
		Offset:       queryInt(c, "offset"),
		Participants: participants != nil && *participants,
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
	response, err := controller.Service.MyListNewsletter(c.Context(), pageRequest(c))
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success get list newsletter",
		Results: response,
	})
}

func (controller *User) UserMyListContacts(c fiber.Ctx) error {
	response, err := controller.Service.MyListContacts(c.Context(), pageRequest(c))
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success get list contacts",
		Results: response,
	})
}

func (controller *User) UserMyListContactsDetailed(c fiber.Ctx) error {
	response, err := controller.Service.MyListContactsDetailed(c.Context(), pageRequest(c))
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success get detailed contacts",
		Results: response,
	})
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

func (controller *User) UserLID(c fiber.Ctx) error {
	var request domainUser.LIDRequest
	utils.PanicIfNeeded(c.Bind().Query(&request))

	response, err := controller.Service.LID(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success get LID",
		Results: response,
	})
}

func (controller *User) UserBusinessProfile(c fiber.Ctx) error {
	var request domainUser.BusinessProfileRequest
	err := c.Bind().Query(&request)
	utils.PanicIfNeeded(err)

	utils.SanitizePhone(&request.Phone)

	response, err := controller.Service.BusinessProfile(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success get business profile",
		Results: response,
	})
}

func (controller *User) ChangeAbout(c fiber.Ctx) error {
	var request domainUser.ChangeAboutRequest
	utils.PanicIfNeeded(c.Bind().Body(&request))
	utils.PanicIfNeeded(controller.Service.ChangeAbout(c.Context(), request))
	return c.JSON(utils.ResponseData{Status: 200, Code: "SUCCESS", Message: "Profile About updated"})
}
