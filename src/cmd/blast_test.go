package cmd

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http/httptest"
	"path/filepath"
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

func TestBlastRoutes(t *testing.T) {
	ui, auth := config.AppUIEnabled, config.AppBasicAuthCredential
	mcp, oauth, uri := config.McpEnabled, config.McpOAuthEnabled, config.McpOAuthDBURI
	t.Cleanup(func() {
		config.AppUIEnabled, config.AppBasicAuthCredential = ui, auth
		config.McpEnabled, config.McpOAuthEnabled, config.McpOAuthDBURI = mcp, oauth, uri
	})
	config.AppUIEnabled, config.AppBasicAuthCredential = false, []string{"operator:fixture"}
	config.McpEnabled, config.McpOAuthEnabled, config.McpOAuthDBURI = false, false, "file:"+filepath.Join(t.TempDir(), "oauth.db")
	conn, err := sql.Open(sqlite.DriverName, filepath.Join(t.TempDir(), "db.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })
	repo := chatstorage.NewStorageRepository(conn)
	require.NoError(t, repo.InitializeSchema())
	dm := whatsapp.NewDeviceManager(nil, nil, repo)
	jid := types.NewJID("12025550101", types.DefaultUserServer)
	dm.AddDevice(whatsapp.NewDeviceInstance("sales", &whatsmeow.Client{Store: &store.Device{ID: &jid}}, repo))
	dm.AddDevice(whatsapp.NewDeviceInstance("other", nil, repo))
	app, err := buildApp(t.Context(), services{dm: dm, Blast: usecase.NewBlastService(repo, nil, dm, t.TempDir())})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	const base = "/send/blasts"
	request := func(method, path, slot string, fields map[string]string, want int) map[string]any {
		t.Helper()
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		if fields != nil {
			for k, v := range fields {
				require.NoError(t, form.WriteField(k, v))
			}
			file, err := form.CreateFormFile("recipients_csv", "recipients.csv")
			require.NoError(t, err)
			fmt.Fprint(file, "phone,name\n")
			for i := 0; i < 1000; i++ {
				fmt.Fprintf(file, "1202555%04d,Person %d\n", i, i)
			}
			require.NoError(t, form.Close())
		}
		req := httptest.NewRequest(method, path, &body)
		if fields != nil {
			req.Header.Set("Content-Type", form.FormDataContentType())
		}
		if slot != "unauth" {
			req.SetBasicAuth("operator", "fixture")
		}
		req.Header.Set("X-Device-Id", slot)
		req.Header.Set("Idempotency-Key", "demo")
		res, err := app.Test(req)
		require.NoError(t, err)
		defer res.Body.Close()
		require.Equal(t, want, res.StatusCode, path)
		if want != 200 {
			return nil
		}
		var result struct{ Results map[string]any }
		require.NoError(t, json.NewDecoder(res.Body).Decode(&result))
		return result.Results
	}
	require.Equal(t, true, request("GET", "/app/info", "sales", nil, 200)["blast_sends"])
	request("GET", base, "unauth", nil, 401)
	request("GET", base, "", nil, 400)
	request("POST", base, "sales", nil, 400)
	fields := map[string]string{}
	headers := request("POST", base+"/preview", "sales", fields, 200)
	require.Empty(t, headers["previews"])
	require.Equal(t, []any{"phone", "name"}, headers["variables"])
	fields["name"] = "Test"
	fields["message_type"] = "text"
	fields["template"] = "Hi {{name}}"
	p := request("POST", base+"/preview", "sales", fields, 200)
	require.EqualValues(t, 1000, p["total"])
	require.Len(t, p["previews"], 3)
	require.Equal(t, "Hi Person 2", p["previews"].([]any)[2].(map[string]any)["message"])
	require.Empty(t, request("GET", base, "sales", nil, 200)["data"])
	for _, interval := range []string{"", "0", "2.5", "1", "61"} {
		fields["interval_seconds"] = interval
		request("POST", base, "sales", fields, 400)
	}
	fields["interval_seconds"] = "60"
	request("POST", base, "other", fields, 409)
	b := request("POST", base, "sales", fields, 200)
	require.EqualValues(t, 1000, b["pending"])
	require.EqualValues(t, 60, b["interval_seconds"])
	require.Equal(t, b["id"], request("POST", base, "sales", fields, 200)["id"])
	fields["template"] = "other"
	request("POST", base, "sales", fields, 409)
	item := base + "/" + b["id"].(string)
	request("GET", item, "other", nil, 404)
	request("POST", item+"/cancel", "other", nil, 404)
	request("GET", item+"/recipients?status=invalid", "sales", nil, 400)
	request("GET", base+"?limit=0", "sales", nil, 400)
	page := request("GET", item+"/recipients?status=pending&offset=1", "sales", nil, 200)
	require.Len(t, page["data"], 25)
	require.Equal(t, "Hi Person 1", page["data"].([]any)[0].(map[string]any)["message"])
	for _, action := range []string{"pause", "resume", "cancel"} {
		request("POST", item+"/"+action, "sales", nil, 200)
	}
	request("POST", item+"/resume", "sales", nil, 400)
	require.EqualValues(t, 1000, request("GET", item, "sales", nil, 200)["cancelled"])
}
