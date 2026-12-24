package validations

import (
	"context"
	"mime/multipart"
	"slices"
	"testing"

	domainUser "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/user"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateProfileChanges(t *testing.T) {
	ctx := context.Background()
	assert.Error(t, ValidateChangeAvatar(ctx, domainUser.ChangeAvatarRequest{Avatar: &multipart.FileHeader{}}))
	assert.NoError(t, ValidateChangeAvatar(ctx, domainUser.ChangeAvatarRequest{Avatar: &multipart.FileHeader{Size: 1}}))
	assert.Error(t, ValidateChangePushName(ctx, domainUser.ChangePushNameRequest{}))
	assert.NoError(t, ValidateChangePushName(ctx, domainUser.ChangePushNameRequest{PushName: "Jane Doe"}))
	assert.Error(t, ValidateChangeAbout(ctx, domainUser.ChangeAboutRequest{}))
	assert.NoError(t, ValidateChangeAbout(ctx, domainUser.ChangeAboutRequest{About: "Available 👋"}))
}

func TestValidateUserAvatar(t *testing.T) {
	type args struct {
		request domainUser.AvatarRequest
	}
	tests := []struct {
		name string
		args args
		err  any
	}{
		{
			name: "should success",
			args: args{request: domainUser.AvatarRequest{
				Phone:       "1728937129312@s.whatsapp.net",
				IsPreview:   false,
				IsCommunity: false,
			}},
			err: nil,
		},
		{
			name: "should error with empty phone",
			args: args{request: domainUser.AvatarRequest{
				Phone:       "",
				IsPreview:   false,
				IsCommunity: false,
			}},
			err: pkgError.ValidationError("phone: cannot be blank."),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateUserAvatar(context.Background(), tt.args.request)
			assert.Equal(t, tt.err, err)
		})
	}
}

func TestValidateUserInfo(t *testing.T) {
	type args struct {
		request domainUser.InfoRequest
	}
	tests := []struct {
		name string
		args args
		err  any
	}{
		{
			name: "should success",
			args: args{request: domainUser.InfoRequest{
				Phone: "1728937129312@s.whatsapp.net",
			}},
			err: nil,
		},
		{
			name: "should error with empty phone",
			args: args{request: domainUser.InfoRequest{
				Phone: "",
			}},
			err: pkgError.ValidationError("phone: cannot be blank."),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateUserInfo(context.Background(), tt.args.request)
			assert.Equal(t, tt.err, err)
		})
	}
}

func TestValidateBusinessProfile(t *testing.T) {
	type args struct {
		request domainUser.BusinessProfileRequest
	}
	tests := []struct {
		name string
		args args
		err  any
	}{
		{
			name: "should success with valid phone",
			args: args{request: domainUser.BusinessProfileRequest{
				Phone: "1728937129312@s.whatsapp.net",
			}},
			err: nil,
		},
		{
			name: "should error with empty phone",
			args: args{request: domainUser.BusinessProfileRequest{
				Phone: "",
			}},
			err: pkgError.ValidationError("phone: cannot be blank."),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateBusinessProfile(context.Background(), tt.args.request)
			assert.Equal(t, tt.err, err)
		})
	}
}

func TestValidateChangePrivacySetting(t *testing.T) {
	accepted := map[string][]string{
		"group_add":     {"all", "contacts", "contact_blacklist", "none"},
		"last_seen":     {"all", "contacts", "contact_blacklist", "none"},
		"status":        {"all", "contacts", "contact_blacklist", "none"},
		"profile":       {"all", "contacts", "contact_blacklist", "none"},
		"read_receipts": {"all", "none"},
		"online":        {"all", "match_last_seen"},
		"call_add":      {"all", "known"},
		"messages":      {"all", "contacts"},
		"defense":       {"on_standard", "off"},
		"stickers":      {"contacts", "contact_allowlist", "none"},
	}
	values := []string{"all", "contacts", "contact_allowlist", "contact_blacklist", "match_last_seen", "known", "none", "on_standard", "off", "ALL", ""}
	require.Len(t, PrivacySettings, len(accepted))
	for setting, valid := range accepted {
		for _, value := range values {
			err := ValidateChangePrivacySetting(context.Background(), domainUser.ChangePrivacySettingRequest{Setting: setting, Value: value})
			if slices.Contains(valid, value) {
				assert.NoError(t, err, "%s=%s", setting, value)
			} else {
				assert.Error(t, err, "%s=%s", setting, value)
			}
		}
	}
	assert.Equal(t, pkgError.ValidationError("value: must be one of [all none]."),
		ValidateChangePrivacySetting(context.Background(), domainUser.ChangePrivacySettingRequest{Setting: "read_receipts", Value: "contacts"}))
	for _, setting := range []string{"", "groupadd", "last", "readreceipts", "Last_Seen"} {
		assert.Error(t, ValidateChangePrivacySetting(context.Background(), domainUser.ChangePrivacySettingRequest{Setting: setting, Value: "all"}), setting)
	}
}

func TestValidateLIDLookup(t *testing.T) {
	for _, phone := range []string{"628123456789", "+628123456789", "628123456789@s.whatsapp.net", "123456789012345@lid"} {
		assert.NoError(t, ValidateLIDLookup(context.Background(), domainUser.LIDRequest{Phone: phone}), phone)
	}
	for _, phone := range []string{"", "0812345", "1234567890123456", "123@g.us", "123@newsletter", "abc@lid", "123:4@lid", "status@broadcast"} {
		assert.Error(t, ValidateLIDLookup(context.Background(), domainUser.LIDRequest{Phone: phone}), phone)
	}
}
