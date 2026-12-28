package usecase

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net/http"
	"testing"

	domainChat "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chat"
	domainGroup "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/group"
	domainNewsletter "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/newsletter"
	domainUser "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/user"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/validations"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

// Each setting name must reach the whatsmeow category that fills the response field of the same name.
func TestPrivacySettingNamesMatchResponseFields(t *testing.T) {
	want := map[string]string{}
	var categories []waBinary.Node
	for name, setting := range validations.PrivacySettings {
		want[name] = name
		categories = append(categories, waBinary.Node{Tag: "category", Attrs: waBinary.Attrs{"name": string(setting.Type), "value": name}})
	}
	var settings types.PrivacySettings
	(&whatsmeow.Client{}).DangerousInternals().ParsePrivacySettings(&waBinary.Node{Content: categories}, &settings)

	body, err := json.Marshal(privacySettingsResponse(&settings))
	require.NoError(t, err)
	got := map[string]string{}
	require.NoError(t, json.Unmarshal(body, &got))
	require.Equal(t, want, got)
}

// mappedLIDs is a LID store holding the given phone-to-LID pairs.
type mappedLIDs struct {
	store.LIDStore
	pairs map[types.JID]types.JID
	err   error
}

func (m mappedLIDs) GetLIDForPN(_ context.Context, pn types.JID) (types.JID, error) {
	return m.pairs[pn], m.err
}

func (m mappedLIDs) GetPNForLID(_ context.Context, lid types.JID) (types.JID, error) {
	for pn, mapped := range m.pairs {
		if mapped == lid {
			return pn, m.err
		}
	}
	return types.EmptyJID, m.err
}

func TestLookupLID(t *testing.T) {
	typed := types.NewJID("5573912345678", types.DefaultUserServer)
	registered := types.NewJID("557312345678", types.DefaultUserServer)
	lid := types.NewJID("123456789012345", types.HiddenUserServer)
	found := domainUser.LIDResponse{LID: "123456789012345@lid", PN: "557312345678@s.whatsapp.net"}
	lookupErr := errors.New("lookup failed")
	// IsOnWhatsApp stores the pair it returns, so the store knows the registered spelling afterwards.
	stored := mappedLIDs{pairs: map[types.JID]types.JID{registered: lid}}

	for _, tc := range []struct {
		name      string
		jid       types.JID
		lids      mappedLIDs
		lookup    *fakeRecipientLookup
		want      domainUser.LIDResponse
		wantErr   error
		wantCalls int
	}{
		{name: "a stored phone mapping costs no lookup", jid: registered, lids: stored, lookup: &fakeRecipientLookup{}, want: found},
		{
			// Brazil's ninth digit: the typed spelling is not registered, the other one is.
			name:      "an unmapped phone uses the spelling WhatsApp registered",
			jid:       typed,
			lids:      stored,
			lookup:    &fakeRecipientLookup{numbers: []types.IsOnWhatsAppResponse{{IsIn: true, JID: lid, PhoneNumber: registered}}},
			want:      found,
			wantCalls: 1,
		},
		{
			name:      "a number lookup without a LID falls back to the user info",
			jid:       typed,
			lookup:    &fakeRecipientLookup{numbers: []types.IsOnWhatsAppResponse{{IsIn: true, JID: registered}}, userInfo: map[types.JID]types.UserInfo{registered: {LID: lid}}},
			want:      found,
			wantCalls: 2,
		},
		{name: "a phone not on WhatsApp", jid: typed, lookup: &fakeRecipientLookup{userInfo: map[types.JID]types.UserInfo{}}, wantErr: pkgError.ErrLIDNotFound, wantCalls: 2},
		{name: "a failed lookup is reported", jid: typed, lookup: &fakeRecipientLookup{err: lookupErr}, wantErr: lookupErr, wantCalls: 1},
		{name: "a stored LID mapping", jid: lid, lids: stored, lookup: &fakeRecipientLookup{}, want: found},
		{name: "a LID resolves only from the store", jid: lid, lookup: &fakeRecipientLookup{}, wantErr: pkgError.ErrLIDNotFound},
		{name: "a store error stops a phone lookup", jid: typed, lids: mappedLIDs{err: lookupErr}, lookup: &fakeRecipientLookup{userInfo: map[types.JID]types.UserInfo{}}, wantErr: lookupErr},
		{name: "a store error is reported", jid: lid, lids: mappedLIDs{err: lookupErr}, lookup: &fakeRecipientLookup{}, wantErr: lookupErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := lookupLID(t.Context(), tc.lids, tc.lookup, tc.jid)
			require.ErrorIs(t, err, tc.wantErr)
			require.Equal(t, tc.want, got)
			require.Equal(t, tc.wantCalls, tc.lookup.calls)
		})
	}
}

func TestIsOnWhatsAppRejectsInvalidPhoneBeforeLookup(t *testing.T) {
	ctx := whatsapp.ContextWithDevice(context.Background(), &whatsapp.DeviceInstance{})
	for _, phone := range []string{
		"", "abc", "1234567890123456", "+1234567890123456",
		"1234567890123456@s.whatsapp.net", "1234567890123456@g.us",
		"123@newsletter", "123@lid", "status@broadcast", "123@s.whatsapp.net@extra",
	} {
		t.Run(phone, func(t *testing.T) {
			result, err := NewUserService(nil).IsOnWhatsApp(ctx, domainUser.CheckRequest{Phone: phone})
			var invalidJID pkgError.InvalidJID
			require.ErrorAs(t, err, &invalidJID)
			require.False(t, result.IsOnWhatsApp)
		})
	}
}

func TestDecodeAvatarImageRejectsOversizedHeaderBeforeDecode(t *testing.T) {
	img, err := decodeAvatarImage(bytes.NewReader(pngWithIHDR(20000, 20000)))
	require.ErrorIs(t, err, utils.ErrImageTooLarge)
	require.Nil(t, img)
}

func TestDecodeAvatarImageAcceptsSmallPNG(t *testing.T) {
	var encoded bytes.Buffer
	require.NoError(t, png.Encode(&encoded, image.NewNRGBA(image.Rect(0, 0, 8, 8))))
	img, err := decodeAvatarImage(bytes.NewReader(encoded.Bytes()))
	require.NoError(t, err)
	require.Equal(t, 8, img.Bounds().Dx())
	require.Equal(t, 8, img.Bounds().Dy())
}

func TestAvatarScalesTheFullCenteredSquare(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 1280, 960))
	// A stripe just inside the left edge of the centered square would be
	// lost by a fixed-size 640 px crop.
	draw.Draw(src, image.Rect(160, 0, 240, 960), image.White, image.Point{}, draw.Src)
	var encoded bytes.Buffer
	require.NoError(t, png.Encode(&encoded, src))
	avatar, err := decodeAvatarImage(&encoded)
	require.NoError(t, err)
	require.Equal(t, image.Rect(0, 0, 640, 640), avatar.Bounds())
	require.Equal(t, color.NRGBA{255, 255, 255, 255}, avatar.At(20, 320))
}

func TestAccountActionsReturnDeviceErrors(t *testing.T) {
	const group = "123456789@g.us"
	const channel = "120363123456789@newsletter"
	actions := map[string]func(context.Context) error{
		"about": func(ctx context.Context) error {
			return NewUserService(nil).ChangeAbout(ctx, domainUser.ChangeAboutRequest{About: "Available"})
		},
		"member add": func(ctx context.Context) error {
			return NewGroupService(nil).SetGroupMemberAddMode(ctx, domainGroup.SetGroupMemberAddModeRequest{GroupID: group, MemberAddMode: "admin_add"})
		},
		"join approval": func(ctx context.Context) error {
			return NewGroupService(nil).SetGroupJoinApproval(ctx, domainGroup.SetGroupJoinApprovalRequest{GroupID: group, JoinApproval: new(false)})
		},
		"delete chat": func(ctx context.Context) error {
			return NewChatService(nil).DeleteChat(ctx, domainChat.DeleteChatRequest{ChatJID: group})
		},
		"remove avatar": func(ctx context.Context) error {
			return NewUserService(nil).RemoveAvatar(ctx)
		},
		"lid": func(ctx context.Context) error {
			_, err := NewUserService(nil).LID(ctx, domainUser.LIDRequest{Phone: " 628123456789"}) // a raw + in a query string arrives as a space
			return err
		},
		"privacy": func(ctx context.Context) error {
			_, err := NewUserService(nil).ChangePrivacySetting(ctx, domainUser.ChangePrivacySettingRequest{Setting: "last_seen", Value: "contacts"})
			return err
		},
		"create channel": func(ctx context.Context) error {
			_, err := NewNewsletterService().Create(ctx, domainNewsletter.CreateRequest{Name: "News"})
			return err
		},
		"mute channel": func(ctx context.Context) error {
			return NewNewsletterService().SetMute(ctx, domainNewsletter.MuteRequest{NewsletterID: channel}, true)
		},
		"unmute channel": func(ctx context.Context) error {
			return NewNewsletterService().SetMute(ctx, domainNewsletter.MuteRequest{NewsletterID: channel}, false)
		},
	}
	for name, action := range actions {
		t.Run(name, func(t *testing.T) {
			require.ErrorIs(t, action(t.Context()), pkgError.ErrWaCLI)
			ctx := whatsapp.ContextWithDevice(t.Context(), whatsapp.NewDeviceInstance("test", &whatsmeow.Client{}, nil))
			require.ErrorIs(t, action(ctx), pkgError.ErrNotConnected)
		})
	}
}

func TestProfileChangesRejectMissingInputsBeforeLogin(t *testing.T) {
	service := NewUserService(nil)
	ctx := context.Background()
	var invalid pkgError.ValidationError
	require.ErrorAs(t, service.ChangeAvatar(ctx, domainUser.ChangeAvatarRequest{}), &invalid)
	require.ErrorAs(t, service.ChangePushName(ctx, domainUser.ChangePushNameRequest{PushName: " \t "}), &invalid)
	_, err := service.ChangePrivacySetting(ctx, domainUser.ChangePrivacySettingRequest{Setting: "read_receipts", Value: "contacts"})
	require.ErrorAs(t, err, &invalid)
	_, err = service.LID(ctx, domainUser.LIDRequest{Phone: "123@g.us"})
	require.ErrorAs(t, err, &invalid)
	_, err = NewNewsletterService().Create(ctx, domainNewsletter.CreateRequest{Name: " \t ", Description: "Daily"})
	require.ErrorAs(t, err, &invalid)
	require.ErrorAs(t, NewNewsletterService().SetMute(ctx, domainNewsletter.MuteRequest{NewsletterID: "123456789@g.us"}, true), &invalid)
	require.ErrorAs(t, NewNewsletterService().SetMute(ctx, domainNewsletter.MuteRequest{}, false), &invalid)
}

func TestContactDisplayName(t *testing.T) {
	tests := []struct {
		name    string
		contact types.ContactInfo
		want    string
	}{
		{
			name:    "prefers full name over push name and business name",
			contact: types.ContactInfo{FullName: "Saved Name", PushName: "Push Name", BusinessName: "Biz Name"},
			want:    "Saved Name",
		},
		{
			name:    "falls back to push name when full name is empty",
			contact: types.ContactInfo{PushName: "Push Name", BusinessName: "Biz Name"},
			want:    "Push Name",
		},
		{
			name:    "falls back to business name when full and push names are empty",
			contact: types.ContactInfo{BusinessName: "Biz Name"},
			want:    "Biz Name",
		},
		{
			name:    "empty when no names are set",
			contact: types.ContactInfo{},
			want:    "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := contactInfoDisplayName(tt.contact); got != tt.want {
				t.Fatalf("contactInfoDisplayName() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestAvatarErrorTypesTheTwoOutcomesClientsMustTellApart(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantCode   string
		wantStatus int
	}{
		{name: "no picture", err: fmt.Errorf("wrapped: %w", whatsmeow.ErrProfilePictureNotSet), wantCode: "AVATAR_NOT_SET", wantStatus: http.StatusNotFound},
		{name: "hidden by privacy", err: fmt.Errorf("wrapped: %w", whatsmeow.ErrProfilePictureUnauthorized), wantCode: "AVATAR_HIDDEN", wantStatus: http.StatusForbidden},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := avatarError(tt.err).(pkgError.GenericError)
			if !ok {
				t.Fatalf("avatarError(%v) is not a GenericError", tt.err)
			}
			if got.ErrCode() != tt.wantCode || got.StatusCode() != tt.wantStatus {
				t.Fatalf("got %s/%d, want %s/%d", got.ErrCode(), got.StatusCode(), tt.wantCode, tt.wantStatus)
			}
			// Clients matching on the message text keep working.
			if got.Error() != tt.err.Error() {
				t.Fatalf("message changed: %q, want %q", got.Error(), tt.err.Error())
			}
		})
	}

	other := errors.New("websocket not connected")
	if avatarError(other) != other {
		t.Fatalf("unrelated errors must pass through unchanged")
	}
}

func fakeAvatarContext() context.Context {
	client := &whatsmeow.Client{}
	instance := whatsapp.NewDeviceInstance("device-test", client, nil)
	return whatsapp.ContextWithDevice(context.Background(), instance)
}

func TestAvatarDirectLookup(t *testing.T) {
	ctx := fakeAvatarContext()

	tests := []struct {
		name       string
		lookupErr  error
		wantCode   string
		wantStatus int
		rawErr     bool
	}{
		{
			name:       "wrapped ErrProfilePictureNotSet returns 404 AVATAR_NOT_SET",
			lookupErr:  fmt.Errorf("lookup failed: %w", whatsmeow.ErrProfilePictureNotSet),
			wantCode:   "AVATAR_NOT_SET",
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "wrapped ErrProfilePictureUnauthorized returns 403 AVATAR_HIDDEN",
			lookupErr:  fmt.Errorf("lookup failed: %w", whatsmeow.ErrProfilePictureUnauthorized),
			wantCode:   "AVATAR_HIDDEN",
			wantStatus: http.StatusForbidden,
		},
		{
			name:      "unrelated lookup error passes through unclassified",
			lookupErr: errors.New("connection reset by peer"),
			rawErr:    true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := serviceUser{
				validateJIDFn: func(_ *whatsmeow.Client, phone string) (types.JID, error) {
					return types.NewJID(phone, types.DefaultUserServer), nil
				},
				getProfilePictureInfoFn: func(_ context.Context, _ *whatsmeow.Client, _ types.JID, params *whatsmeow.GetProfilePictureParams) (*types.ProfilePictureInfo, error) {
					if params.IsCommunity {
						t.Fatal("expected IsCommunity=false for non-community lookup")
					}
					return nil, tt.lookupErr
				},
			}

			_, err := svc.Avatar(ctx, domainUser.AvatarRequest{Phone: "628123456789"})
			if err == nil {
				t.Fatal("expected error, got nil")
			}

			if tt.rawErr {
				if _, ok := err.(pkgError.GenericError); ok {
					t.Fatalf("expected unclassified error, got GenericError: %v", err)
				}
				if !errors.Is(err, tt.lookupErr) {
					t.Fatalf("got %v, want %v", err, tt.lookupErr)
				}
				return
			}

			genericErr, ok := err.(pkgError.GenericError)
			if !ok {
				t.Fatalf("expected GenericError, got %T: %v", err, err)
			}
			if genericErr.ErrCode() != tt.wantCode || genericErr.StatusCode() != tt.wantStatus {
				t.Fatalf("got %s/%d, want %s/%d", genericErr.ErrCode(), genericErr.StatusCode(), tt.wantCode, tt.wantStatus)
			}
		})
	}
}

func TestAvatarCommunityFallback(t *testing.T) {
	ctx := fakeAvatarContext()
	groupJID := types.NewJID("120363025@g.us", types.GroupServer)

	t.Run("both attempts agree on ErrProfilePictureNotSet returns 404 AVATAR_NOT_SET", func(t *testing.T) {
		var calls []bool
		svc := serviceUser{
			validateJIDFn: func(_ *whatsmeow.Client, _ string) (types.JID, error) {
				return groupJID, nil
			},
			getProfilePictureInfoFn: func(_ context.Context, _ *whatsmeow.Client, _ types.JID, params *whatsmeow.GetProfilePictureParams) (*types.ProfilePictureInfo, error) {
				calls = append(calls, params.IsCommunity)
				return nil, whatsmeow.ErrProfilePictureNotSet
			},
		}

		_, err := svc.Avatar(ctx, domainUser.AvatarRequest{Phone: "120363025@g.us", IsCommunity: true})
		if len(calls) != 2 || calls[0] != true || calls[1] != false {
			t.Fatalf("expected [true, false] calls, got %v", calls)
		}
		genericErr, ok := err.(pkgError.GenericError)
		if !ok {
			t.Fatalf("expected GenericError, got %T: %v", err, err)
		}
		if genericErr.ErrCode() != "AVATAR_NOT_SET" || genericErr.StatusCode() != http.StatusNotFound {
			t.Fatalf("got %s/%d, want AVATAR_NOT_SET/404", genericErr.ErrCode(), genericErr.StatusCode())
		}
	})

	t.Run("both attempts agree on ErrProfilePictureUnauthorized returns 403 AVATAR_HIDDEN", func(t *testing.T) {
		var calls []bool
		svc := serviceUser{
			validateJIDFn: func(_ *whatsmeow.Client, _ string) (types.JID, error) {
				return groupJID, nil
			},
			getProfilePictureInfoFn: func(_ context.Context, _ *whatsmeow.Client, _ types.JID, params *whatsmeow.GetProfilePictureParams) (*types.ProfilePictureInfo, error) {
				calls = append(calls, params.IsCommunity)
				return nil, whatsmeow.ErrProfilePictureUnauthorized
			},
		}

		_, err := svc.Avatar(ctx, domainUser.AvatarRequest{Phone: "120363025@g.us", IsCommunity: true})
		if len(calls) != 2 || calls[0] != true || calls[1] != false {
			t.Fatalf("expected [true, false] calls, got %v", calls)
		}
		genericErr, ok := err.(pkgError.GenericError)
		if !ok {
			t.Fatalf("expected GenericError, got %T: %v", err, err)
		}
		if genericErr.ErrCode() != "AVATAR_HIDDEN" || genericErr.StatusCode() != http.StatusForbidden {
			t.Fatalf("got %s/%d, want AVATAR_HIDDEN/403", genericErr.ErrCode(), genericErr.StatusCode())
		}
	})

	t.Run("fallback ErrProfilePictureUnauthorized mismatch does not misclassify as AVATAR_HIDDEN", func(t *testing.T) {
		// When initial community query returns ErrProfilePictureNotSet, the fallback with
		// IsCommunity=false may trigger a 401 (ErrProfilePictureUnauthorized) from WhatsApp
		// simply because the JID is a community. This must NOT be exposed as 403 AVATAR_HIDDEN.
		var calls []bool
		svc := serviceUser{
			validateJIDFn: func(_ *whatsmeow.Client, _ string) (types.JID, error) {
				return groupJID, nil
			},
			getProfilePictureInfoFn: func(_ context.Context, _ *whatsmeow.Client, _ types.JID, params *whatsmeow.GetProfilePictureParams) (*types.ProfilePictureInfo, error) {
				calls = append(calls, params.IsCommunity)
				if params.IsCommunity {
					return nil, whatsmeow.ErrProfilePictureNotSet
				}
				return nil, whatsmeow.ErrProfilePictureUnauthorized
			},
		}

		_, err := svc.Avatar(ctx, domainUser.AvatarRequest{Phone: "120363025@g.us", IsCommunity: true})
		if len(calls) != 2 || calls[0] != true || calls[1] != false {
			t.Fatalf("expected [true, false] calls, got %v", calls)
		}
		if _, ok := err.(pkgError.GenericError); ok {
			t.Fatalf("expected unclassified error to prevent false cache signals, got GenericError: %v", err)
		}
		if !errors.Is(err, whatsmeow.ErrProfilePictureUnauthorized) {
			t.Fatalf("expected raw fallback error, got %v", err)
		}
	})

	t.Run("fallback query mode error does not misclassify when initial query had generic error", func(t *testing.T) {
		var calls []bool
		initialErr := errors.New("upstream timeout")
		svc := serviceUser{
			validateJIDFn: func(_ *whatsmeow.Client, _ string) (types.JID, error) {
				return groupJID, nil
			},
			getProfilePictureInfoFn: func(_ context.Context, _ *whatsmeow.Client, _ types.JID, params *whatsmeow.GetProfilePictureParams) (*types.ProfilePictureInfo, error) {
				calls = append(calls, params.IsCommunity)
				if params.IsCommunity {
					return nil, initialErr
				}
				return nil, whatsmeow.ErrProfilePictureUnauthorized
			},
		}

		_, err := svc.Avatar(ctx, domainUser.AvatarRequest{Phone: "120363025@g.us", IsCommunity: true})
		if len(calls) != 2 || calls[0] != true || calls[1] != false {
			t.Fatalf("expected [true, false] calls, got %v", calls)
		}
		if _, ok := err.(pkgError.GenericError); ok {
			t.Fatalf("expected unclassified error, got GenericError: %v", err)
		}
		if !errors.Is(err, whatsmeow.ErrProfilePictureUnauthorized) {
			t.Fatalf("expected raw fallback error, got %v", err)
		}
	})

	t.Run("fallback succeeds and returns picture URL", func(t *testing.T) {
		var calls []bool
		svc := serviceUser{
			validateJIDFn: func(_ *whatsmeow.Client, _ string) (types.JID, error) {
				return groupJID, nil
			},
			getProfilePictureInfoFn: func(_ context.Context, _ *whatsmeow.Client, _ types.JID, params *whatsmeow.GetProfilePictureParams) (*types.ProfilePictureInfo, error) {
				calls = append(calls, params.IsCommunity)
				if params.IsCommunity {
					return nil, whatsmeow.ErrProfilePictureNotSet
				}
				return &types.ProfilePictureInfo{URL: "https://example.com/pic.jpg", ID: "pic-123", Type: "image"}, nil
			},
		}

		resp, err := svc.Avatar(ctx, domainUser.AvatarRequest{Phone: "120363025@g.us", IsCommunity: true})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(calls) != 2 || calls[0] != true || calls[1] != false {
			t.Fatalf("expected [true, false] calls, got %v", calls)
		}
		if resp.URL != "https://example.com/pic.jpg" || resp.ID != "pic-123" {
			t.Fatalf("unexpected response: %+v", resp)
		}
	})

	t.Run("regular user JID forces IsCommunity to false and skips fallback", func(t *testing.T) {
		var calls []bool
		userJID := types.NewJID("628123456789", types.DefaultUserServer)
		svc := serviceUser{
			validateJIDFn: func(_ *whatsmeow.Client, _ string) (types.JID, error) {
				return userJID, nil
			},
			getProfilePictureInfoFn: func(_ context.Context, _ *whatsmeow.Client, _ types.JID, params *whatsmeow.GetProfilePictureParams) (*types.ProfilePictureInfo, error) {
				calls = append(calls, params.IsCommunity)
				return nil, whatsmeow.ErrProfilePictureNotSet
			},
		}

		_, err := svc.Avatar(ctx, domainUser.AvatarRequest{Phone: "628123456789", IsCommunity: true})
		if len(calls) != 1 || calls[0] != false {
			t.Fatalf("expected single call with IsCommunity=false, got %v", calls)
		}
		genericErr, ok := err.(pkgError.GenericError)
		if !ok {
			t.Fatalf("expected GenericError, got %T: %v", err, err)
		}
		if genericErr.ErrCode() != "AVATAR_NOT_SET" || genericErr.StatusCode() != http.StatusNotFound {
			t.Fatalf("got %s/%d, want AVATAR_NOT_SET/404", genericErr.ErrCode(), genericErr.StatusCode())
		}
	})
}
