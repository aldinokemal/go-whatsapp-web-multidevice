package cmd

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/sqlite"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/usecase"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

func TestMcpDeviceAPI(t *testing.T) {
	oldMCP, oldOAuth, oldURI := config.McpEnabled, config.McpOAuthEnabled, config.McpOAuthDBURI
	oldIssuer, oldResource := config.McpOAuthIssuerURL, config.McpOAuthResourceURL
	oldAuth, oldUI, oldStatic := config.AppBasicAuthCredential, config.AppUIEnabled, config.AppStaticsRequireAuth
	t.Cleanup(func() {
		config.McpEnabled, config.McpOAuthEnabled, config.McpOAuthDBURI = oldMCP, oldOAuth, oldURI
		config.McpOAuthIssuerURL, config.McpOAuthResourceURL = oldIssuer, oldResource
		config.AppBasicAuthCredential, config.AppUIEnabled, config.AppStaticsRequireAuth = oldAuth, oldUI, oldStatic
	})
	config.AppBasicAuthCredential, config.AppUIEnabled, config.AppStaticsRequireAuth = []string{"user:secret"}, false, true
	config.McpOAuthIssuerURL, config.McpOAuthResourceURL = "https://issuer.example", "https://issuer.example/mcp"

	for _, oauth := range []bool{false, true} {
		t.Run(fmt.Sprintf("oauth=%t", oauth), func(t *testing.T) {
			config.McpEnabled, config.McpOAuthEnabled = true, oauth
			config.McpOAuthDBURI = "file:" + filepath.Join(t.TempDir(), "oauth.db")
			db, err := sql.Open(sqlite.DriverName, filepath.Join(t.TempDir(), "app.db"))
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, db.Close()) })
			repo := chatstorage.NewStorageRepository(db)
			require.NoError(t, repo.InitializeSchema())
			dm := whatsapp.NewDeviceManager(nil, nil, repo)
			jid := types.JID{User: "15550001111", Server: types.DefaultUserServer, Device: 2}
			client := &whatsmeow.Client{Store: &store.Device{ID: &jid}}
			require.NoError(t, dm.AddDevice(whatsapp.NewDeviceInstance("sales", client, repo)))
			probe := &documentSendProbe{}
			svc := services{dm: dm, repo: repo}
			svc.App, svc.Send = usecase.NewAppService(dm, nil), probe
			svc.Device = usecase.NewDeviceService(dm, svc.App, nil)
			app, err := buildApp(t.Context(), svc)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

			issue := func(id, scope string) string {
				t.Helper()
				req := httptest.NewRequest("POST", "/devices/"+id+"/api-key", strings.NewReader(`{"scopes":["whatsapp:`+scope+`"]}`))
				req.Header.Set("Content-Type", "application/json")
				req.SetBasicAuth("user", "secret")
				resp, err := app.Test(req)
				require.NoError(t, err)
				defer resp.Body.Close()
				require.Equal(t, http.StatusOK, resp.StatusCode)
				var data struct {
					Results struct {
						Key string `json:"api_key"`
					}
				}
				require.NoError(t, json.NewDecoder(resp.Body).Decode(&data))
				require.NotEmpty(t, data.Results.Key)
				return data.Results.Key
			}
			rpc := func(token, header, body string, want int) string {
				t.Helper()
				req := httptest.NewRequest("POST", "/mcp", strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Accept", "application/json, text/event-stream")
				req.Header.Set("Idempotency-Key", "test-key")
				if header != "" {
					req.Header.Set("X-Device-Id", header)
				}
				if token == "" {
					req.SetBasicAuth("user", "secret")
				} else {
					req.Header.Set("Authorization", "Bearer "+token)
				}
				resp, err := app.Test(req)
				require.NoError(t, err)
				defer resp.Body.Close()
				raw, err := io.ReadAll(resp.Body)
				require.NoError(t, err)
				require.Equal(t, want, resp.StatusCode, "%s", raw)
				if want == 403 {
					require.Contains(t, string(raw), "ACCESS_DENIED")
				}
				return string(raw)
			}
			status := func(id string) string {
				return fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"whatsapp_app","arguments":{"action":"status","device_id":%q}}}`, id)
			}

			// Basic and both kinds of pre-existing OAuth grants lose access as
			// soon as this slot gets a key, including the sole-device fallback.
			legacy := []string{""}
			if oauth {
				legacy = append(legacy,
					grantAccessToken(t, app, url.Values{"grant_scope": {"whatsapp:read"}, "all_devices": {"1"}}, "whatsapp:read"),
					grantAccessToken(t, app, url.Values{"grant_scope": {"whatsapp:read"}, "grant_device": {"sales"}}, "whatsapp:read device:sales"))
			}
			for _, token := range legacy {
				require.Contains(t, rpc(token, "", status(""), 200), "connected=false")
			}
			key := issue("sales", "read")
			for _, token := range legacy {
				rpc(token, "", status(""), 403)
				rpc(token, jid.String(), status(""), 403)
				rpc(token, "", status(jid.ToNonAD().String()), 403)
			}
			require.NoError(t, dm.AddDevice(whatsapp.NewDeviceInstance("desk", nil, repo)))
			require.Contains(t, rpc("", "", status("desk"), 200), "connected=false")
			require.Contains(t, rpc(key, "", status(""), 200), "connected=false")
			require.Contains(t, rpc(key, jid.String(), status("sales"), 200), "connected=false")
			list := rpc(key, "", toolsListRPC, 200)
			require.Contains(t, list, `"name":"whatsapp_app"`)
			require.NotContains(t, list, `"name":"whatsapp_send"`)
			rpc(key, "desk", status("sales"), 403)
			rpc(key, "", strings.Replace(status("sales"), "status", "logout", 1), 403)
			require.Equal(t, rpc(key, "sales", status("missing"), 403), rpc(key, "sales", status("desk"), 403))
			rpc("gowa_dev_invalid", "", status("sales"), 401)

			send := issue("desk", "send")
			const document = `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"whatsapp_send","arguments":{"type":"document","phone":"628","file_url":"https://example.org/file.pdf"}}}`
			rpc(send, "", strings.Replace(document, `"type"`, `"reply_message_id":"M","type"`, 1), 403)
			rpc(send, "", `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"whatsapp_send","arguments":{"type":"forward","message_id":"M","phone":"628","scheduled_at":"2031-01-01T00:00:00Z","timezone":"UTC"}}}`, 403)
			require.Nil(t, probe.device)
			require.Contains(t, rpc(send, "", document, 200), "fixture")
			require.Equal(t, "desk", probe.device.ID())
			require.Equal(t, "test-key", probe.key)
		})
	}
}
