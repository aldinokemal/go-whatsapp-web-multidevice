package cmd

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	storage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/sqlite"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/rest"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/rest/middleware"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/usecase"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

func TestAdminListsPagination(t *testing.T) {
	db, err := sql.Open(sqlite.DriverName, filepath.Join(t.TempDir(), "admin.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	repo := chatstorage.NewStorageRepository(db)
	require.NoError(t, repo.InitializeSchema())
	dm := whatsapp.NewDeviceManager(nil, nil, repo)

	var slots, configs []string
	for i := 0; i < 26; i++ {
		alias := fmt.Sprintf("slot-%02d", 25-i)
		if i == 0 {
			alias = "page"
		}
		slots = append(slots, alias)
		var client *whatsmeow.Client
		if i%2 == 1 {
			account := types.NewJID(fmt.Sprintf("441000%02d", i), types.DefaultUserServer)
			client = &whatsmeow.Client{Store: &store.Device{ID: &account, PushName: alias}}
		}
		dm.AddDevice(whatsapp.NewDeviceInstance(alias, client, repo))

		// Configs are persisted records and can refer to slots absent from this manager.
		configID := fmt.Sprintf("config-%02d", i)
		configs = append(configs, configID)
		token, secret := "fixture-api-token-TAIL", "fixture-webhook-secret"
		if i == 25 {
			token, secret = "z~Q", ""
		}
		require.NoError(t, repo.SaveChatwootDeviceConfig(&storage.ChatwootDeviceConfig{
			DeviceID: configID, ChatwootURL: "https://example.org",
			AccountID: 1, InboxID: i + 1, APIToken: token, WebhookSecret: secret, Enabled: i%2 == 0,
		}))
	}

	app := fiber.New()
	app.Use(middleware.Recovery())
	accounts, err := parseBasicAuthAccounts([]string{"operator:fixture"})
	require.NoError(t, err)
	app.Use(newBasicAuthMiddleware(accounts))
	session := usecase.NewAppService(repo, dm)
	rest.InitRestDevice(app, usecase.NewDeviceService(dm, session))
	chatwoot := rest.NewChatwootHandler(session, nil, nil, dm, repo)
	app.Get("/chatwoot/configs", chatwoot.ListChatwootConfigs)
	rest.InitRestApp(app.Group("", middleware.DeviceMiddleware(dm)), session)

	read := func(t *testing.T, path, selected string, authenticated bool, status int) map[string]any {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if authenticated {
			req.SetBasicAuth("operator", "fixture")
		}
		if selected != "" {
			req.Header.Set(middleware.DeviceIDHeader, selected)
		}
		resp, err := app.Test(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, status, resp.StatusCode)
		if status != http.StatusOK {
			return nil
		}
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		for _, secret := range []string{"fixture-api-token-TAIL", "fixture-webhook-secret", "z~Q"} {
			require.NotContains(t, string(body), secret)
		}
		var envelope struct{ Results map[string]any }
		require.NoError(t, json.Unmarshal(body, &envelope))
		return envelope.Results
	}

	for _, tc := range []struct {
		path, selector, key string
		ids                 []string
	}{
		{"/app/devices", "page", "device", slots},
		{"/devices", "", "id", slots},
		{"/chatwoot/configs", "", "device_id", configs},
	} {
		t.Run(tc.path, func(t *testing.T) {
			read(t, tc.path, tc.selector, false, http.StatusUnauthorized)
			read(t, tc.path+"?limit=101", tc.selector, true, http.StatusBadRequest)
			all := read(t, tc.path, tc.selector, true, http.StatusOK)
			explicitAll := read(t, tc.path+"?limit=0", tc.selector, true, http.StatusOK)
			first := read(t, tc.path+"?limit=25", tc.selector, true, http.StatusOK)
			last := read(t, tc.path+"?limit=25&offset=25", tc.selector, true, http.StatusOK)
			empty := read(t, tc.path+"?offset=26", tc.selector, true, http.StatusOK)
			checkListPage(t, all, tc.key, tc.ids, 0, 0, 26)
			checkListPage(t, explicitAll, tc.key, tc.ids, 0, 0, 26)
			checkListPage(t, first, tc.key, tc.ids[:25], 25, 0, 26)
			checkListPage(t, last, tc.key, tc.ids[25:], 25, 25, 26)
			checkListPage(t, empty, tc.key, nil, 0, 26, 26)
			require.Equal(t, first, read(t, tc.path+"?limit=25", tc.selector, true, http.StatusOK))
			firstRow := first["data"].([]any)[0].(map[string]any)
			lastRow := last["data"].([]any)[0].(map[string]any)
			switch tc.path {
			case "/app/devices":
				require.Equal(t, map[string]any{"device": "page", "jid": "", "name": ""}, firstRow)
				require.Equal(t, map[string]any{"device": "slot-00", "jid": "44100025@s.whatsapp.net", "name": "slot-00"}, lastRow)
				require.Equal(t, all, read(t, tc.path+"?device_id=slot-00", "", true, http.StatusOK))
				read(t, tc.path, "", true, http.StatusBadRequest)
				read(t, tc.path, "missing", true, http.StatusNotFound)
			case "/devices":
				require.Equal(t, "disconnected", firstRow["state"])
				require.Contains(t, firstRow, "created_at")
				require.NotContains(t, firstRow, "jid")
				require.Equal(t, "44100025@s.whatsapp.net", lastRow["jid"])
				require.Equal(t, "slot-00", lastRow["display_name"])
				require.Equal(t, all, read(t, tc.path, "missing", true, http.StatusOK))
			case "/chatwoot/configs":
				for _, entry := range first["data"].([]any) {
					row := entry.(map[string]any)
					require.Equal(t, "****TAIL", row["api_token"])
					require.Equal(t, true, row["webhook_secret_set"])
					require.NotContains(t, row, "webhook_secret")
				}
				require.Equal(t, "****", lastRow["api_token"])
				require.Equal(t, false, lastRow["webhook_secret_set"])
				require.NotContains(t, lastRow, "webhook_secret")
				require.Equal(t, all, read(t, tc.path, "missing", true, http.StatusOK))
			}
		})
	}

	pageDevice := read(t, "/devices/page", "", true, http.StatusOK)
	require.Equal(t, "page", pageDevice["id"])
	all, err := session.FetchDevices(t.Context())
	require.NoError(t, err)
	require.Len(t, all, 26, "internal session consumers still require every slot")
	require.Equal(t, slots[25], all[25].Device)
}
