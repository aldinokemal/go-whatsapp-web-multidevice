package mcp

import (
	"context"
	"errors"
	"testing"

	domainNewsletter "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/newsletter"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"
	domainUser "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/user"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stubUserToolService records the last call.
type stubUserToolService struct {
	called          string
	phone           string
	avatar          domainUser.AvatarRequest
	groups          domainUser.MyListGroupsRequest
	contactsPage    pagination.Request
	newslettersPage pagination.Request
	pushName        string
	privacy         domainUser.ChangePrivacySettingRequest
	ret             any // response the last call returned
	err             error
}

func (s *stubUserToolService) record(name, phone string) { s.called, s.phone = name, phone }

func (s *stubUserToolService) Info(_ context.Context, r domainUser.InfoRequest) (domainUser.InfoResponse, error) {
	s.record("info", r.Phone)
	r2 := domainUser.InfoResponse{ResolvedPhone: "628123"}
	s.ret = r2
	return r2, s.err
}
func (s *stubUserToolService) IsOnWhatsApp(_ context.Context, r domainUser.CheckRequest) (domainUser.CheckResponse, error) {
	s.record("check", r.Phone)
	r2 := domainUser.CheckResponse{IsOnWhatsApp: true}
	s.ret = r2
	return r2, s.err
}
func (s *stubUserToolService) LID(_ context.Context, r domainUser.LIDRequest) (domainUser.LIDResponse, error) {
	s.record("lid", r.Phone)
	r2 := domainUser.LIDResponse{LID: "123@lid", PN: r.Phone}
	s.ret = r2
	return r2, s.err
}
func (s *stubUserToolService) ChangePrivacySetting(_ context.Context, r domainUser.ChangePrivacySettingRequest) (domainUser.MyPrivacySettingResponse, error) {
	s.record("set_privacy", "")
	s.privacy = r
	r2 := domainUser.MyPrivacySettingResponse{LastSeen: r.Value}
	s.ret = r2
	return r2, s.err
}
func (s *stubUserToolService) BusinessProfile(_ context.Context, r domainUser.BusinessProfileRequest) (domainUser.BusinessProfileResponse, error) {
	s.record("business_profile", r.Phone)
	r2 := domainUser.BusinessProfileResponse{JID: r.Phone, Email: "biz@example.com"}
	s.ret = r2
	return r2, s.err
}
func (s *stubUserToolService) Avatar(_ context.Context, r domainUser.AvatarRequest) (domainUser.AvatarResponse, error) {
	s.record("avatar", r.Phone)
	s.avatar = r
	r2 := domainUser.AvatarResponse{URL: "https://pps.whatsapp.net/x"}
	s.ret = r2
	return r2, s.err
}
func (s *stubUserToolService) SubscribePresence(_ context.Context, r domainUser.SubscribePresenceRequest) (domainUser.SubscribePresenceResponse, error) {
	s.record("subscribe_presence", r.Phone)
	r2 := domainUser.SubscribePresenceResponse{Subscribed: true, JID: r.Phone}
	s.ret = r2
	return r2, s.err
}
func (s *stubUserToolService) ChangeAbout(_ context.Context, r domainUser.ChangeAboutRequest) error {
	s.record("set_about", "")
	s.ret = r.About
	return s.err
}

func (s *stubUserToolService) RemoveAvatar(context.Context) error {
	s.record("remove_avatar", "")
	return s.err
}

func (s *stubUserToolService) ChangePushName(_ context.Context, r domainUser.ChangePushNameRequest) error {
	s.record("set_push_name", "")
	s.pushName = r.PushName
	return s.err
}
func (s *stubUserToolService) MyPrivacySetting(context.Context) (domainUser.MyPrivacySettingResponse, error) {
	s.record("my_privacy", "")
	r := domainUser.MyPrivacySettingResponse{LastSeen: "contacts"}
	s.ret = r
	return r, s.err
}
func (s *stubUserToolService) MyListGroups(_ context.Context, req domainUser.MyListGroupsRequest) (domainUser.MyListGroupsResponse, error) {
	s.record("my_groups", "")
	s.groups = req
	r := domainUser.MyListGroupsResponse{Data: []domainUser.GroupSummary{{JID: "123@g.us"}}}
	s.ret = r
	return r, s.err
}
func (s *stubUserToolService) MyListNewsletter(_ context.Context, page pagination.Request) (domainUser.MyListNewsletterResponse, error) {
	s.record("my_newsletters", "")
	s.newslettersPage = page
	r := domainUser.MyListNewsletterResponse{Data: []domainNewsletter.Metadata{{ID: "1@newsletter"}}}
	s.ret = r
	return r, s.err
}
func (s *stubUserToolService) MyListContactsDetailed(_ context.Context, page pagination.Request) (domainUser.MyListContactsDetailedResponse, error) {
	s.record("my_contacts_detailed", "")
	s.contactsPage = page
	r := domainUser.MyListContactsDetailedResponse{Data: []domainUser.MyListContactsDetailedData{{JID: "628999@s.whatsapp.net", FullName: "Bob"}}}
	s.ret = r
	return r, s.err
}

func TestHandleUserDispatch(t *testing.T) {
	t.Run("phone actions get a sanitized phone and a structured result", func(t *testing.T) {
		for _, action := range []string{"info", "lid", "business_profile", "avatar", "subscribe_presence"} {
			svc := &stubUserToolService{}
			res, err := InitMcpUser(svc, &stubResolver{}).handleUser(deviceCtx(), callReq(map[string]any{"action": action, "phone": " 628123 "}))
			require.NoError(t, err)
			assert.False(t, res.IsError, action)
			assert.Equal(t, action, svc.called)
			assert.Equal(t, "628123@s.whatsapp.net", svc.phone, action)
			require.NotNil(t, svc.ret, action)
			assert.Equal(t, svc.ret, res.StructuredContent, action)
		}
	})

	t.Run("check passes the number to the registration lookup without inferring a group", func(t *testing.T) {
		for _, phone := range []string{"628123", "1234567890123456"} {
			svc := &stubUserToolService{}
			res, err := InitMcpUser(svc, &stubResolver{}).handleUser(deviceCtx(), callReq(map[string]any{"action": "check", "phone": " " + phone + " "}))
			require.NoError(t, err)
			require.False(t, res.IsError)
			require.Equal(t, "check", svc.called)
			require.Equal(t, phone, svc.phone)
			require.Equal(t, svc.ret, res.StructuredContent)
		}
	})

	t.Run("avatar passes flags", func(t *testing.T) {
		svc := &stubUserToolService{}
		_, err := InitMcpUser(svc, &stubResolver{}).handleUser(deviceCtx(), callReq(map[string]any{
			"action": "avatar", "phone": "120363025246125486@g.us", "is_preview": true, "is_community": true,
		}))
		require.NoError(t, err)
		assert.Equal(t, domainUser.AvatarRequest{Phone: "120363025246125486@g.us", IsPreview: true, IsCommunity: true}, svc.avatar)
	})

	t.Run("my_groups forwards search and pagination", func(t *testing.T) {
		svc := &stubUserToolService{}
		_, err := InitMcpUser(svc, &stubResolver{}).handleUser(deviceCtx(), callReq(map[string]any{
			"action": "my_groups", "search": "Rapat", "limit": 5, "offset": 10,
		}))
		require.NoError(t, err)
		assert.Equal(t, domainUser.MyListGroupsRequest{Search: "Rapat", Limit: 5, Offset: 10}, svc.groups)
	})

	t.Run("own-account listings", func(t *testing.T) {
		for _, action := range []string{"my_privacy", "my_groups", "my_newsletters", "my_contacts_detailed"} {
			svc := &stubUserToolService{}
			res, err := InitMcpUser(svc, &stubResolver{}).handleUser(deviceCtx(), callReq(map[string]any{"action": action}))
			require.NoError(t, err)
			assert.False(t, res.IsError, action)
			assert.Equal(t, action, svc.called)
			require.NotNil(t, svc.ret, action)
			assert.Equal(t, svc.ret, res.StructuredContent, action)
		}
	})

	t.Run("my_newsletters forwards pagination", func(t *testing.T) {
		svc := &stubUserToolService{}
		res, err := InitMcpUser(svc, &stubResolver{}).handleUser(deviceCtx(), callReq(map[string]any{"action": "my_newsletters", "limit": 2, "offset": 4}))
		require.NoError(t, err)
		require.False(t, res.IsError)
		assert.Equal(t, pagination.Request{Limit: 2, Offset: 4}, svc.newslettersPage)
	})

	t.Run("my_contacts_detailed returns split names", func(t *testing.T) {
		svc := &stubUserToolService{}
		res, err := InitMcpUser(svc, &stubResolver{}).handleUser(deviceCtx(), callReq(map[string]any{"action": "my_contacts_detailed", "limit": 2, "offset": 4}))
		require.NoError(t, err)
		assert.Contains(t, resultText(t, res), `"full_name":"Bob"`)
		assert.Equal(t, pagination.Request{Limit: 2, Offset: 4}, svc.contactsPage)
	})

	t.Run("set_about", func(t *testing.T) {
		svc := &stubUserToolService{}
		res, err := InitMcpUser(svc, &stubResolver{}).handleUser(deviceCtx(), callReq(map[string]any{"action": "set_about", "about": "Available"}))
		require.NoError(t, err)
		require.False(t, res.IsError)
		require.Equal(t, "Available", svc.ret)
	})

	t.Run("remove_avatar", func(t *testing.T) {
		svc := &stubUserToolService{}
		res, err := InitMcpUser(svc, &stubResolver{}).handleUser(deviceCtx(), callReq(map[string]any{"action": "remove_avatar"}))
		require.NoError(t, err)
		require.False(t, res.IsError)
		require.Equal(t, "remove_avatar", svc.called)
	})

	t.Run("set_push_name", func(t *testing.T) {
		svc := &stubUserToolService{}
		res, err := InitMcpUser(svc, &stubResolver{}).handleUser(deviceCtx(), callReq(map[string]any{"action": "set_push_name", "push_name": "Aldo"}))
		require.NoError(t, err)
		assert.False(t, res.IsError)
		assert.Equal(t, "Aldo", svc.pushName)
		assert.Contains(t, resultText(t, res), "Aldo")
	})

	t.Run("set_privacy", func(t *testing.T) {
		svc := &stubUserToolService{}
		res, err := InitMcpUser(svc, &stubResolver{}).handleUser(deviceCtx(), callReq(map[string]any{"action": "set_privacy", "setting": "last_seen", "value": "contacts"}))
		require.NoError(t, err)
		require.False(t, res.IsError)
		assert.Equal(t, domainUser.ChangePrivacySettingRequest{Setting: "last_seen", Value: "contacts"}, svc.privacy)
		assert.Equal(t, svc.ret, res.StructuredContent)
	})

	t.Run("usecase errors surface", func(t *testing.T) {
		for _, args := range []map[string]any{
			{"action": "info", "phone": "628"},
			{"action": "set_push_name", "push_name": "x"},
			{"action": "set_privacy", "setting": "online", "value": "all"},
			{"action": "remove_avatar"},
			{"action": "my_groups"},
			{"action": "my_contacts_detailed"},
		} {
			res, err := InitMcpUser(&stubUserToolService{err: errors.New("boom")}, &stubResolver{}).handleUser(deviceCtx(), callReq(args))
			require.NoError(t, err)
			assert.True(t, res.IsError, args["action"])
			assert.Equal(t, "boom", resultText(t, res))
		}
	})

	t.Run("no device errors before any call", func(t *testing.T) {
		svc := &stubUserToolService{}
		res, err := InitMcpUser(svc, &stubResolver{}).handleUser(context.Background(), callReq(map[string]any{"action": "my_privacy"}))
		require.NoError(t, err)
		assert.True(t, res.IsError)
		assert.Empty(t, svc.called)
	})

	t.Run("unknown action", func(t *testing.T) {
		res, err := InitMcpUser(&stubUserToolService{}, &stubResolver{}).handleUser(deviceCtx(), callReq(map[string]any{"action": "change_avatar"}))
		require.NoError(t, err)
		assert.True(t, res.IsError)
	})
}
