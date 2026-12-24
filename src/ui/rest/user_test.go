package rest

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"
	domainUser "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/user"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/rest/middleware"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/usecase"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type detailedContactsServiceStub struct {
	domainUser.IUserUsecase
	calls  int
	page   pagination.Request
	device *whatsapp.DeviceInstance
}

func (s *detailedContactsServiceStub) MyListContactsDetailed(ctx context.Context, page pagination.Request) (domainUser.MyListContactsDetailedResponse, error) {
	s.calls++
	s.page = page
	s.device, _ = whatsapp.DeviceFromContext(ctx)
	return domainUser.MyListContactsDetailedResponse{Data: []domainUser.MyListContactsDetailedData{
		{JID: "628123456789@s.whatsapp.net", FullName: "Alice Example", PushName: "Ali"},
	}}, nil
}

func TestUserMyListContactsDetailedUsesTheRequestDevice(t *testing.T) {
	device := whatsapp.NewDeviceInstance("device-a", nil, nil)
	service := &detailedContactsServiceStub{IUserUsecase: usecase.NewUserService(nil)}
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.SetContext(whatsapp.ContextWithDevice(c.Context(), device))
		return c.Next()
	})
	InitRestUser(app, service)

	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/user/my/contacts/detailed?limit=3&offset=5", nil))
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	assert.Equal(t, 1, service.calls)
	assert.Equal(t, pagination.Request{Limit: 3, Offset: 5}, service.page)
	assert.Same(t, device, service.device)

	var envelope struct {
		Code    string                                    `json:"code"`
		Message string                                    `json:"message"`
		Results domainUser.MyListContactsDetailedResponse `json:"results"`
	}
	require.NoError(t, json.Unmarshal(body, &envelope))
	assert.Equal(t, "SUCCESS", envelope.Code)
	assert.Equal(t, "Success get detailed contacts", envelope.Message)
	require.Len(t, envelope.Results.Data, 1)
	assert.Equal(t, "Alice Example", envelope.Results.Data[0].FullName)
	assert.Equal(t, "Ali", envelope.Results.Data[0].PushName)
}

type blocklistServiceStub struct {
	domainUser.IUserUsecase
	device *whatsapp.DeviceInstance
	action string
	phone  string
}

func (s *blocklistServiceStub) MyBlocklist(ctx context.Context, page pagination.Request) (domainUser.MyBlocklistResponse, error) {
	s.action = "list"
	s.device, _ = whatsapp.DeviceFromContext(ctx)
	return domainUser.MyBlocklistResponse{Data: []domainUser.BlocklistItem{}, Pagination: pagination.Metadata{Limit: page.Limit, Offset: page.Offset}}, nil
}

func (s *blocklistServiceStub) Block(ctx context.Context, request domainUser.BlockRequest) (domainUser.BlocklistResponse, error) {
	s.action, s.phone = "block", request.Phone
	s.device, _ = whatsapp.DeviceFromContext(ctx)
	return domainUser.BlocklistResponse{Data: []domainUser.BlocklistItem{{LID: "101@lid", Active: new(true)}}}, nil
}

func (s *blocklistServiceStub) Unblock(ctx context.Context, request domainUser.BlockRequest) (domainUser.BlocklistResponse, error) {
	s.action, s.phone = "unblock", request.Phone
	s.device, _ = whatsapp.DeviceFromContext(ctx)
	return domainUser.BlocklistResponse{Data: []domainUser.BlocklistItem{{LID: "101@lid"}}}, nil
}

func TestBlocklistRoutesUseSelectedDeviceAndReturnOperationResult(t *testing.T) {
	device := whatsapp.NewDeviceInstance("device-b", nil, nil)
	service := &blocklistServiceStub{IUserUsecase: usecase.NewUserService(nil)}
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.SetContext(whatsapp.ContextWithDevice(c.Context(), device))
		return c.Next()
	})
	InitRestUser(app, service)
	for _, tc := range []struct{ method, path, action, body, phone, data string }{
		{http.MethodGet, "/user/my/blocklist?limit=2&offset=4", "list", "", "", "[]"},
		{http.MethodPost, "/user/block", "block", `{"phone":"+628123456789"}`, "+628123456789", `[{"lid":"101@lid","active":true}]`},
		{http.MethodPost, "/user/unblock", "unblock", `{"phone":"101@lid"}`, "101@lid", `[{"lid":"101@lid","active":null}]`},
	} {
		t.Run(tc.action, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			resp, err := app.Test(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusOK, resp.StatusCode)
			require.Same(t, device, service.device)
			require.Equal(t, tc.action, service.action)
			require.Equal(t, tc.phone, service.phone)
			var envelope struct {
				Results struct {
					Data       json.RawMessage
					Pagination *pagination.Metadata
				}
			}
			require.NoError(t, json.NewDecoder(resp.Body).Decode(&envelope))
			assert.JSONEq(t, tc.data, string(envelope.Results.Data))
			if tc.action == "list" {
				assert.Equal(t, &pagination.Metadata{Limit: 2, Offset: 4}, envelope.Results.Pagination)
			} else {
				assert.Nil(t, envelope.Results.Pagination)
			}
		})
	}
}

func TestBlocklistRoutesRejectInvalidRequests(t *testing.T) {
	app := fiber.New()
	app.Use(middleware.Recovery())
	InitRestUser(app, usecase.NewUserService(nil))
	for _, path := range []string{"/user/block", "/user/unblock"} {
		for _, body := range []string{`{"phone":"100@g.us"}`, `{"phone":"123@newsletter"}`, "{"} {
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			resp, err := app.Test(req)
			require.NoError(t, err)
			assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
			resp.Body.Close()
		}
	}
}

func TestUserChangeAvatarRejectsMissingUpload(t *testing.T) {
	app := fiber.New()
	app.Use(middleware.Recovery())
	InitRestUser(app, usecase.NewUserService(nil))
	req := httptest.NewRequest(http.MethodPost, "/user/avatar", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
}

type removeAvatarServiceStub struct {
	domainUser.IUserUsecase
	device *whatsapp.DeviceInstance
}

func (s *removeAvatarServiceStub) RemoveAvatar(ctx context.Context) error {
	s.device, _ = whatsapp.DeviceFromContext(ctx)
	return nil
}

func TestUserRemoveAvatarUsesSelectedDevice(t *testing.T) {
	device := whatsapp.NewDeviceInstance("device-a", nil, nil)
	service := &removeAvatarServiceStub{}
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.SetContext(whatsapp.ContextWithDevice(c.Context(), device))
		return c.Next()
	})
	InitRestUser(app, service)

	resp, err := app.Test(httptest.NewRequest(http.MethodDelete, "/user/avatar", nil))
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Same(t, device, service.device)
}

type privacyServiceStub struct {
	domainUser.IUserUsecase
	request domainUser.ChangePrivacySettingRequest
}

func (s *privacyServiceStub) ChangePrivacySetting(_ context.Context, request domainUser.ChangePrivacySettingRequest) (domainUser.MyPrivacySettingResponse, error) {
	s.request = request
	return domainUser.MyPrivacySettingResponse{Online: "match_last_seen"}, nil
}

func TestUserChangePrivacySettingReadsJSONAndForm(t *testing.T) {
	for contentType, body := range map[string]string{
		"application/json":                  `{"setting":"online","value":"match_last_seen"}`,
		"application/x-www-form-urlencoded": "setting=online&value=match_last_seen",
	} {
		t.Run(contentType, func(t *testing.T) {
			service := &privacyServiceStub{}
			app := fiber.New(fiber.Config{Immutable: true}) // the stub keeps the request past the handler
			InitRestUser(app, service)
			req := httptest.NewRequest(http.MethodPost, "/user/my/privacy", strings.NewReader(body))
			req.Header.Set("Content-Type", contentType)
			resp, err := app.Test(req)
			require.NoError(t, err)
			response, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, resp.StatusCode, string(response))
			assert.Equal(t, domainUser.ChangePrivacySettingRequest{Setting: "online", Value: "match_last_seen"}, service.request)
			assert.Contains(t, string(response), `"online":"match_last_seen"`)
		})
	}
}

type lidServiceStub struct {
	domainUser.IUserUsecase
	phone string
}

func (s *lidServiceStub) LID(_ context.Context, request domainUser.LIDRequest) (domainUser.LIDResponse, error) {
	s.phone = request.Phone
	return domainUser.LIDResponse{LID: "123456789012345@lid", PN: "628123456789@s.whatsapp.net"}, nil
}

func TestUserLIDPassesTheContactThrough(t *testing.T) {
	service := &lidServiceStub{}
	app := fiber.New()
	InitRestUser(app, service)
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/user/lid?phone=123456789012345@lid", nil))
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	assert.Equal(t, "123456789012345@lid", service.phone)
	assert.Contains(t, string(body), `"results":{"lid":"123456789012345@lid","pn":"628123456789@s.whatsapp.net"}`)
}
