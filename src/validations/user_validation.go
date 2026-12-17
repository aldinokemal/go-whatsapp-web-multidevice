package validations

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	domainUser "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/user"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	validation "github.com/go-ozzo/ozzo-validation/v4"
	"go.mau.fi/whatsmeow/types"
)

func ValidateUserInfo(ctx context.Context, request domainUser.InfoRequest) error {
	err := validation.ValidateStructWithContext(ctx, &request,
		validation.Field(&request.Phone, validation.Required),
	)

	if err != nil {
		return pkgError.ValidationError(err.Error())
	}

	return nil
}

func ValidateSubscribePresence(ctx context.Context, request domainUser.SubscribePresenceRequest) error {
	request.Phone = strings.TrimSpace(request.Phone)
	err := validation.ValidateStructWithContext(ctx, &request,
		validation.Field(&request.Phone, validation.Required),
	)
	if err != nil {
		return pkgError.ValidationError(err.Error())
	}
	return nil
}

func ValidateUserAvatar(ctx context.Context, request domainUser.AvatarRequest) error {
	err := validation.ValidateStructWithContext(ctx, &request,
		validation.Field(&request.Phone, validation.Required),
		validation.Field(&request.IsCommunity, validation.When(request.IsCommunity, validation.Required, validation.In(true, false))),
		validation.Field(&request.IsPreview, validation.When(request.IsPreview, validation.Required, validation.In(true, false))),
	)

	if err != nil {
		return pkgError.ValidationError(err.Error())
	}

	return nil
}

func ValidateChangeAvatar(ctx context.Context, request domainUser.ChangeAvatarRequest) error {
	if err := validation.ValidateStructWithContext(ctx, &request,
		validation.Field(&request.Avatar, validation.Required),
	); err != nil {
		return pkgError.ValidationError(err.Error())
	}
	if request.Avatar.Size <= 0 {
		return pkgError.ValidationError("avatar: file is empty.")
	}
	return nil
}

func ValidateChangePushName(ctx context.Context, request domainUser.ChangePushNameRequest) error {
	request.PushName = strings.TrimSpace(request.PushName)
	if err := validation.ValidateStructWithContext(ctx, &request,
		validation.Field(&request.PushName, validation.Required),
	); err != nil {
		return pkgError.ValidationError(err.Error())
	}
	return nil
}

var blockContact = regexp.MustCompile(`^(\+?[1-9][0-9]{0,14}(@s\.whatsapp\.net)?|[0-9]+@lid)$`)

func ValidateBlock(ctx context.Context, request domainUser.BlockRequest) error {
	err := validation.ValidateStructWithContext(ctx, &request,
		validation.Field(&request.Phone, validation.Required, validation.Match(blockContact).Error("must be an international phone number, phone JID or contact LID")),
	)

	if err != nil {
		return pkgError.ValidationError(err.Error())
	}

	return nil
}

func ValidateLIDLookup(ctx context.Context, request domainUser.LIDRequest) error {
	err := validation.ValidateStructWithContext(ctx, &request,
		validation.Field(&request.Phone, validation.Required, validation.Match(blockContact).Error("must be an international phone number, phone JID or contact LID")),
	)

	if err != nil {
		return pkgError.ValidationError(err.Error())
	}

	return nil
}

var privacyAudience = privacyValues(types.PrivacySettingAll, types.PrivacySettingContacts, types.PrivacySettingContactBlacklist, types.PrivacySettingNone)

// PrivacySettings maps each MyPrivacySettingResponse field to its whatsmeow
// category and the values whatsmeow documents for it in types/user.go.
var PrivacySettings = map[string]struct {
	Type   types.PrivacySettingType
	Values []any
}{
	"group_add":     {types.PrivacySettingTypeGroupAdd, privacyAudience},
	"last_seen":     {types.PrivacySettingTypeLastSeen, privacyAudience},
	"status":        {types.PrivacySettingTypeStatus, privacyAudience},
	"profile":       {types.PrivacySettingTypeProfile, privacyAudience},
	"read_receipts": {types.PrivacySettingTypeReadReceipts, privacyValues(types.PrivacySettingAll, types.PrivacySettingNone)},
	"online":        {types.PrivacySettingTypeOnline, privacyValues(types.PrivacySettingAll, types.PrivacySettingMatchLastSeen)},
	"call_add":      {types.PrivacySettingTypeCallAdd, privacyValues(types.PrivacySettingAll, types.PrivacySettingKnown)},
	"messages":      {types.PrivacySettingTypeMessages, privacyValues(types.PrivacySettingAll, types.PrivacySettingContacts)},
	"defense":       {types.PrivacySettingTypeDefense, privacyValues(types.PrivacySettingOnStandard, types.PrivacySettingOff)},
	"stickers":      {types.PrivacySettingTypeStickers, privacyValues(types.PrivacySettingContacts, types.PrivacySettingContactAllowlist, types.PrivacySettingNone)},
}

func privacyValues(values ...types.PrivacySetting) []any {
	strs := make([]any, len(values))
	for i, value := range values {
		strs[i] = string(value)
	}
	return strs
}

func ValidateChangePrivacySetting(ctx context.Context, request domainUser.ChangePrivacySettingRequest) error {
	setting, known := PrivacySettings[request.Setting]
	err := validation.ValidateStructWithContext(ctx, &request,
		validation.Field(&request.Setting, validation.Required, validation.By(func(any) error {
			if !known {
				return errors.New("must be one of group_add, last_seen, status, profile, read_receipts, online, call_add, messages, defense, stickers")
			}
			return nil
		})),
		validation.Field(&request.Value, validation.Required, validation.When(known, validation.In(setting.Values...).Error(fmt.Sprintf("must be one of %v", setting.Values)))),
	)
	if err != nil {
		return pkgError.ValidationError(err.Error())
	}
	return nil
}

func ValidateBusinessProfile(ctx context.Context, request domainUser.BusinessProfileRequest) error {
	err := validation.ValidateStructWithContext(ctx, &request,
		validation.Field(&request.Phone, validation.Required),
	)

	if err != nil {
		return pkgError.ValidationError(err.Error())
	}

	return nil
}

func ValidateChangeAbout(ctx context.Context, request domainUser.ChangeAboutRequest) error {
	if err := validation.ValidateStructWithContext(ctx, &request,
		validation.Field(&request.About, validation.Required, validation.RuneLength(1, 139)),
	); err != nil {
		return pkgError.ValidationError(err.Error())
	}
	return nil
}
