package user

import (
	"context"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"
)

// IUserInfo handles user information operations
type IUserInfo interface {
	Info(ctx context.Context, request InfoRequest) (response InfoResponse, err error)
	IsOnWhatsApp(ctx context.Context, request CheckRequest) (response CheckResponse, err error)
	LID(ctx context.Context, request LIDRequest) (response LIDResponse, err error)
	BusinessProfile(ctx context.Context, request BusinessProfileRequest) (response BusinessProfileResponse, err error)
	SubscribePresence(ctx context.Context, request SubscribePresenceRequest) (response SubscribePresenceResponse, err error)
}

// IUserProfile handles user profile operations
type IUserProfile interface {
	Avatar(ctx context.Context, request AvatarRequest) (response AvatarResponse, err error)
	ChangeAvatar(ctx context.Context, request ChangeAvatarRequest) (err error)
	RemoveAvatar(ctx context.Context) error
	ChangeAbout(ctx context.Context, request ChangeAboutRequest) error
	ChangePushName(ctx context.Context, request ChangePushNameRequest) (err error)
}

// IUserListing handles user listing operations
type IUserListing interface {
	MyListGroups(ctx context.Context, request MyListGroupsRequest) (response MyListGroupsResponse, err error)
	MyListNewsletter(ctx context.Context, request pagination.Request) (response MyListNewsletterResponse, err error)
	MyListContacts(ctx context.Context, request pagination.Request) (response MyListContactsResponse, err error)
	MyListContactsDetailed(ctx context.Context, request pagination.Request) (response MyListContactsDetailedResponse, err error)
}

// IUserPrivacy handles user privacy operations
type IUserPrivacy interface {
	MyPrivacySetting(ctx context.Context) (response MyPrivacySettingResponse, err error)
	ChangePrivacySetting(ctx context.Context, request ChangePrivacySettingRequest) (response MyPrivacySettingResponse, err error)
}

// IUserBlocklist handles the account's WhatsApp block list
type IUserBlocklist interface {
	MyBlocklist(ctx context.Context, request pagination.Request) (response MyBlocklistResponse, err error)
	Block(ctx context.Context, request BlockRequest) (response BlocklistResponse, err error)
	Unblock(ctx context.Context, request BlockRequest) (response BlocklistResponse, err error)
}

// IUserUsecase is the full account service required by the v10 routes.
type IUserUsecase interface {
	IUserInfo
	IUserProfile
	IUserListing
	IUserPrivacy
	IUserBlocklist
}
