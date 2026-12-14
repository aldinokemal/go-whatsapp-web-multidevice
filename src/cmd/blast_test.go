package cmd

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	db "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/sqlite"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/usecase"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

func TestDrainPersistsLateBlastPauseBeforeRestart(t *testing.T) {
	for _, mode := range []string{"normal", "http-timeout", "writer-timeout", "retry"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { checkShutdownPause(t, mode) })
		})
	}
}

func checkShutdownPause(t *testing.T, mode string) {
	path := filepath.Join(t.TempDir(), "chat.db")
	open := func() *sql.DB {
		conn, err := sql.Open(sqlite.DriverName, sqlite.FormatChatStorageURI(path, true, true))
		require.NoError(t, err)
		t.Cleanup(func() { conn.Close() })
		return conn
	}
	conn := open()
	repo := chatstorage.NewStorageRepository(conn)
	require.NoError(t, repo.InitializeSchema())
	for _, account := range []string{"early", "late"} {
		b := db.Blast{ID: account, DeviceID: account, Account: account, MessageType: "text", IntervalSeconds: 2}
		require.NoError(t, repo.CreateBlast(&b, []db.BlastRecipient{{Row: 2, Phone: "12025550123"}}))
	}
	done := make(chan struct{})
	close(done)
	repo.QueueBlastPause("early", "active")
	stopHTTP := func(ctx context.Context) error {
		synctest.Wait() // The initial flush must complete while HTTP is still draining.
		first, err := repo.GetBlast("early", "early")
		if assert.NoError(t, err) && assert.NotNil(t, first) {
			assert.Equal(t, "paused", first.Status)
		}
		if mode == "http-timeout" {
			repo.QueueBlastPause("late", "active")
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	}
	release := make(chan struct{})
	defer close(release)
	svc := services{repo: repo, sendWorkersDone: done, waitSends: func() {
		// A 463 arrived after the last tick and its first persistence failed.
		_, err := conn.Exec("CREATE TRIGGER busy BEFORE UPDATE ON blasts BEGIN SELECT RAISE(ABORT,'busy'); END")
		assert.NoError(t, err)
		assert.Error(t, repo.PauseBlastsByAccount("late", "restricted"))
		recoverDB := func() {
			_, err := conn.Exec("DROP TRIGGER busy")
			assert.NoError(t, err)
		}
		if mode == "retry" {
			time.AfterFunc(250*time.Millisecond, recoverDB)
			return
		}
		recoverDB()
		if mode == "writer-timeout" {
			<-release
		}
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	err := svc.shutdown(ctx, stopHTTP, &sync.WaitGroup{})
	if mode == "normal" || mode == "retry" {
		require.NoError(t, err)
	} else {
		require.ErrorIs(t, err, context.DeadlineExceeded)
	}
	require.NoError(t, conn.Close())
	restarted := chatstorage.NewStorageRepository(open())
	require.NoError(t, restarted.RecoverBlasts(time.Now()))
	for _, account := range []string{"early", "late"} {
		got, err := restarted.GetBlast(account, account)
		require.NoError(t, err)
		require.Equal(t, "paused", got.Status)
	}
}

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
	app, err := buildApp(t.Context(), services{dm: dm, Device: usecase.NewDeviceService(dm, nil, nil), Blast: usecase.NewBlastService(repo, nil, dm, t.TempDir())})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	const base = "/send/blasts"
	requestWithKeys := func(method, path, slot string, fields map[string]string, want int, keys ...string) map[string]any {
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
		for _, key := range keys {
			req.Header.Add("Idempotency-Key", key)
		}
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
	request := func(method, path, slot string, fields map[string]string, want int) map[string]any {
		t.Helper()
		return requestWithKeys(method, path, slot, fields, want, "demo")
	}
	require.Equal(t, true, request("GET", "/app/info", "sales", nil, 200)["blast_sends"])
	request("GET", base, "unauth", nil, 401)
	request("GET", base, "", nil, 400)
	request("POST", base, "sales", nil, 400)
	fields := map[string]string{}
	headers := request("POST", base+"/preview", "sales", fields, 200)
	require.Empty(t, headers["previews"])
	require.NotContains(t, headers, "sender_ref")
	require.Equal(t, []any{"phone", "name"}, headers["variables"])
	fields["name"] = "Test"
	fields["message_type"] = "text"
	fields["template"] = "Hi {{name}}"
	fields["timezone"] = "America/New_York"
	for _, start := range []string{
		"", "   ", "9999-12-31T23:59:59-05:00",
		"2099-01-01T1:00:00Z", "2099-01-01T09:00:00,123Z",
		"2099-01-01T09:00:00+24:00", "2099-01-01T09:00:00-05:60",
	} {
		fields["scheduled_at"] = start
		request("POST", base+"/preview", "sales", fields, 400)
		request("POST", base, "sales", fields, 400)
	}
	require.Empty(t, request("GET", base, "sales", nil, 200)["data"])
	delete(fields, "scheduled_at")
	delete(fields, "timezone")
	p := request("POST", base+"/preview", "sales", fields, 200)
	require.EqualValues(t, 1000, p["total"])
	require.Len(t, p["previews"], 3)
	require.Equal(t, "Hi Person 2", p["previews"].([]any)[2].(map[string]any)["message"])
	ref := p["sender_ref"].(string)
	require.NotEmpty(t, ref)
	require.NotContains(t, ref, jid.String())
	// The published v10.2 Go SDK rejects unknown properties on list entries.
	for _, path := range []string{"/devices", "/devices?limit=25", "/devices?include_sender_ref=false"} {
		legacy := request("GET", path, "", nil, 200)["data"].([]any)
		require.Len(t, legacy, 2)
		for _, entry := range legacy {
			require.NotContains(t, entry, "sender_ref", path)
		}
	}
	devices := request("GET", "/devices?include_sender_ref=true&limit=25", "", nil, 200)["data"].([]any)
	require.Len(t, devices, 2)
	for _, entry := range devices {
		device := entry.(map[string]any)
		if device["id"] == "sales" {
			require.Equal(t, ref, device["sender_ref"])
		} else {
			require.NotContains(t, device, "sender_ref")
		}
	}
	require.Equal(t, ref, request("GET", "/devices/sales", "", nil, 200)["sender_ref"])
	slot, _ := dm.GetDevice("sales")
	replacement := types.NewJID("12025550109", types.DefaultUserServer)
	slot.SetClient(&whatsmeow.Client{Store: &store.Device{ID: &replacement}})
	changed := request("POST", base+"/preview", "sales", fields, 200)["sender_ref"]
	require.NotEqual(t, ref, changed)
	current := request("GET", "/devices/sales", "", nil, 200)
	require.Equal(t, replacement.User, current["phone_number"])
	require.Equal(t, changed, current["sender_ref"])
	fields["sender_ref"] = ref
	request("POST", base, "sales", fields, 409)
	slot.SetClient(&whatsmeow.Client{Store: &store.Device{ID: &jid}})
	request("POST", base+"/preview", "sales", fields, 400)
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
	fields["sender_ref"] = "different"
	request("POST", base, "sales", fields, 409)
	delete(fields, "sender_ref")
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

	// Reusing the alias, account and key must not revive old URLs or previews.
	slot.SetClient(nil)
	require.NotContains(t, request("GET", "/devices/sales", "", nil, 200), "sender_ref")
	request("DELETE", "/devices/sales", "", nil, 200)
	dm.AddDevice(whatsapp.NewDeviceInstance("sales", &whatsmeow.Client{Store: &store.Device{ID: &jid}}, repo))
	fields["sender_ref"] = ref
	request("POST", base, "sales", fields, 409)
	delete(fields, "sender_ref")
	fresh := request("POST", base, "sales", fields, 200)
	require.NotEqual(t, b["id"], fresh["id"])
	request("GET", item, "sales", nil, 404)
	request("GET", item+"/recipients", "sales", nil, 404)
	request("POST", item+"/cancel", "sales", nil, 404)
	item = base + "/" + fresh["id"].(string)
	require.Equal(t, "queued", request("GET", item, "sales", nil, 200)["status"])

	// The selected slot must match its management path, even beside a trimmed alias.
	dm.RemoveDevice("other")
	request("GET", item, "", nil, 200)
	request("GET", item, jid.String(), nil, 200)
	second := types.NewJID("12025550102", types.DefaultUserServer)
	for _, tc := range []struct{ id, encoded string }{
		{" sales", "%20sales"}, {"sales ", "sales%20"}, {"销售+1", "%E9%94%80%E5%94%AE%2B1"},
	} {
		dm.AddDevice(whatsapp.NewDeviceInstance(tc.id, &whatsmeow.Client{Store: &store.Device{ID: &second}}, repo))
		require.Equal(t, tc.id, request("GET", "/devices/"+tc.encoded, "", nil, 200)["id"])
		created := request("POST", base+"?device_id=sales", tc.encoded, fields, 200)
		id := created["id"].(string)
		job, err := repo.GetBlast(tc.id, id)
		require.NoError(t, err)
		require.NotNil(t, job)
		require.Equal(t, second.String(), job.Account)
		request("GET", base+"/"+id+"?device_id="+tc.encoded, "", nil, 200)
		dm.RemoveDevice(tc.id)
		request("GET", base, tc.encoded, nil, 404)
		request("GET", base+"?device_id="+tc.encoded, "", nil, 404)
	}

	// Blast treats a literal plus as a space only in the query.
	dm.AddDevice(whatsapp.NewDeviceInstance("+desk", &whatsmeow.Client{Store: &store.Device{ID: &jid}}, repo))
	dm.AddDevice(whatsapp.NewDeviceInstance(" desk", &whatsmeow.Client{Store: &store.Device{ID: &second}}, repo))
	require.Equal(t, "+desk", request("GET", "/devices/+desk", "", nil, 200)["id"])
	plus := request("POST", base+"/preview", "+desk", fields, 200)["sender_ref"].(string)
	require.NotEmpty(t, plus)
	require.Equal(t, plus, request("POST", base+"/preview", "%2Bdesk", fields, 200)["sender_ref"])
	require.NotEqual(t, plus, request("POST", base+"/preview", "%20desk", fields, 200)["sender_ref"])
	fields["sender_ref"] = plus
	created := request("POST", base+"?device_id=%20desk", "+desk", fields, 200)
	id := created["id"].(string)
	job, err := repo.GetBlast("+desk", id)
	require.NoError(t, err)
	require.NotNil(t, job)
	require.Equal(t, jid.String(), job.Account)
	request("GET", base+"/"+id+"?device_id=%2Bdesk", "", nil, 200)
	request("POST", base+"/"+id+"/cancel?device_id=+desk", "", nil, 404)
	request("POST", base+"/"+id+"/cancel?device_id=%20desk", "+desk", nil, 200)

	delete(fields, "sender_ref")
	requestWithKeys("POST", base, "%20desk", fields, 400, "")
	requestWithKeys("POST", base, "%20desk", fields, 400, "one", "two")
	require.Empty(t, request("GET", base, "%20desk", nil, 200)["data"])
	firstID := requestWithKeys("POST", base, "%20desk", fields, 200)["id"].(string)
	require.NotEqual(t, firstID, requestWithKeys("POST", base, "%20desk", fields, 200)["id"])
	request("GET", base+"/"+firstID+"?device_id=+desk", "", nil, 200)
}
