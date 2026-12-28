package cmd

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	storage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/sqlite"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/mcp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/rest"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/rest/middleware"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/usecase"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

func pageTestJID(i int) string {
	return fmt.Sprintf("120255500%02d@s.whatsapp.net", i)
}

func newPaginationTestApp(t *testing.T) (*fiber.App, storage.IChatStorageRepository) {
	t.Helper()
	db, err := sql.Open(sqlite.DriverName, filepath.Join(t.TempDir(), "pages.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	repo := chatstorage.NewStorageRepository(db)
	require.NoError(t, repo.InitializeSchema())
	dm := whatsapp.NewDeviceManager(nil, nil, nil)
	stamp := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	for n, alias := range []string{"office", "sales"} {
		account := types.NewJID(fmt.Sprint(441000+n), types.DefaultUserServer)
		client := &whatsmeow.Client{Store: &store.Device{ID: &account}}
		dm.AddDevice(whatsapp.NewDeviceInstance(alias, client, repo))
		count := 26
		if alias == "sales" {
			count = 2
		}
		// Equal timestamps put chat JIDs and message IDs at the page boundary.
		for i := count - 1; i >= 0; i-- {
			require.NoError(t, repo.StoreChat(&storage.Chat{
				DeviceID: account.String(), JID: pageTestJID(i), Name: fmt.Sprintf("%s %d", alias, i),
				LastMessageTime: stamp, Archived: i%2 == 0,
			}))
		}
		for i := 0; i < count; i++ {
			itemID := fmt.Sprintf("%s-%02d", alias, i)
			message := &storage.Message{ID: itemID, DeviceID: account.String(), ChatJID: pageTestJID(0),
				Sender: pageTestJID(0), Timestamp: stamp, Content: "invoice"}
			if i%2 == 0 {
				message.MediaType = "image"
			}
			if i == 0 {
				message.Content = "unrelated"
			}
			require.NoError(t, repo.StoreMessage(message))
			require.NoError(t, repo.StoreMessage(&storage.Message{
				ID: itemID, DeviceID: account.String(), ChatJID: pageTestJID(1), Sender: pageTestJID(1),
				Timestamp: stamp, MediaType: "call", CallMetadata: fmt.Sprintf(`{"call_id":"%s"}`, itemID),
			}))
			due := stamp.Add(time.Duration(i) * time.Minute)
			require.NoError(t, repo.CreateScheduledSend(&storage.ScheduledSend{
				ID: itemID, DeviceID: alias, MessageType: "text", Status: "active", Phone: "12025550000",
				PayloadJSON: `{"message":"fixture"}`, Recurrence: "once", Timezone: "UTC", ScheduledAt: due, NextRunAt: due,
			}))
		}
	}
	app := fiber.New()
	app.Use(middleware.Recovery())
	chat := usecase.NewChatService(repo)
	schedule := usecase.NewScheduleService(repo, nil, dm, t.TempDir())
	mcp.Register(app, dm, mcp.Deps{Chat: chat, Schedule: schedule})
	api := app.Group("", middleware.DeviceMiddleware(dm))
	rest.InitRestChat(api, chat)
	rest.InitRestSchedule(api, schedule)
	rest.InitRestCall(api, usecase.NewCallService(repo))
	return app, repo
}

type listRoute struct {
	path, tool, action, key string
}

func (r listRoute) read(t *testing.T, app *fiber.App, alias string, filters map[string]any) map[string]any {
	t.Helper()
	query := url.Values{}
	args := map[string]any{"action": r.action}
	if r.action == "get_messages" {
		args["chat_jid"] = pageTestJID(0)
	}
	for k, v := range filters {
		query.Set(k, fmt.Sprint(v))
		args[k] = v
	}

	req := httptest.NewRequest("GET", r.path+"?"+query.Encode(), nil)
	req.Header.Set("X-Device-Id", alias)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, 200, resp.StatusCode)
	var body struct{ Results map[string]any }
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	if r.tool != "" {
		rawArgs, err := json.Marshal(args)
		require.NoError(t, err)
		rpc := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, r.tool, rawArgs)
		rec, res := mcpRPCOnDevice(t, app, rpc, false, alias)
		require.Equal(t, 200, rec.Code)
		require.Contains(t, res, "result")
		result := res["result"].(map[string]any)
		require.NotEqual(t, true, result["isError"], "%v", result)
		require.Equal(t, body.Results, result["structuredContent"])
		content := result["content"].([]any)
		require.Len(t, content, 1)
		text := content[0].(map[string]any)
		require.Equal(t, "text", text["type"])
		var fallback map[string]any
		require.NoError(t, json.Unmarshal([]byte(text["text"].(string)), &fallback))
		require.Equal(t, body.Results, fallback)
	}
	return body.Results
}

func checkListPage(t *testing.T, page map[string]any, key string, wantIDs []string, limit, offset, total int) {
	t.Helper()
	require.Equal(t, map[string]any{"limit": float64(limit), "offset": float64(offset), "total": float64(total)}, page["pagination"])
	rows, ok := page["data"].([]any)
	require.True(t, ok, "expected data array")
	require.Len(t, rows, len(wantIDs))
	for i, row := range rows {
		require.Equal(t, wantIDs[i], row.(map[string]any)[key])
	}
}

func TestRESTChatLabelsAreOptIn(t *testing.T) {
	app, repo := newPaginationTestApp(t)
	jid := pageTestJID(0)
	require.NoError(t, repo.SetChatLabel("441000@s.whatsapp.net", storage.ChatLabel{ChatJID: jid, LabelID: "5"}, true))
	chats := listRoute{path: "/chats"}
	history := listRoute{path: "/chat/" + jid + "/messages"}
	for _, query := range []map[string]any{nil, {"include_labels": false}, {"include_labels": true}, {"include_labels": 1}} {
		list := chats.read(t, app, "office", query)
		detail := history.read(t, app, "office", query)
		first := list["data"].([]any)[0].(map[string]any)
		require.Equal(t, jid, first["jid"])
		for _, chat := range []map[string]any{first, detail["chat_info"].(map[string]any)} {
			if query["include_labels"] == true || query["include_labels"] == 1 {
				require.Equal(t, []any{"5"}, chat["labels"])
			} else {
				require.NotContains(t, chat, "labels")
			}
		}
	}
	filtered := chats.read(t, app, "office", map[string]any{"label_id": "5"})
	checkListPage(t, filtered, "jid", []string{jid}, 25, 0, 1)
	require.NotContains(t, filtered["data"].([]any)[0], "labels")
	other := history.read(t, app, "sales", map[string]any{"include_labels": true})
	require.NotContains(t, other["chat_info"], "labels")
	for _, route := range []listRoute{chats, history} {
		req := httptest.NewRequest("GET", route.path+"?include_labels=invalid", nil)
		req.Header.Set("X-Device-Id", "office")
		resp, err := app.Test(req)
		require.NoError(t, err)
		resp.Body.Close()
		require.Equal(t, 400, resp.StatusCode)
	}
}

func TestListPaginationAcrossTransports(t *testing.T) {
	app, _ := newPaginationTestApp(t)
	chats := listRoute{"/chats", "whatsapp_chat", "list_chats", "jid"}
	history := listRoute{"/chat/" + pageTestJID(0) + "/messages", "whatsapp_chat", "get_messages", "id"}
	schedules := listRoute{"/send/schedules", "whatsapp_schedule", "list", "id"}
	calls := listRoute{"/call/logs", "", "", "id"}
	for _, r := range []listRoute{chats, history, schedules, calls} {
		t.Run(r.path, func(t *testing.T) {
			for _, device := range []struct {
				alias string
				count int
			}{{"office", 26}, {"sales", 2}} {
				wantIDs := make([]string, device.count)
				for i := range wantIDs {
					switch r {
					case chats:
						wantIDs[i] = pageTestJID(i)
					case schedules:
						wantIDs[i] = fmt.Sprintf("%s-%02d", device.alias, i)
					default:
						wantIDs[i] = fmt.Sprintf("%s-%02d", device.alias, device.count-1-i)
					}
				}
				first := r.read(t, app, device.alias, nil)
				n := min(25, device.count)
				checkListPage(t, first, r.key, wantIDs[:n], 25, 0, device.count)
				row := first["data"].([]any)[0].(map[string]any)
				switch r {
				case chats:
					require.Equal(t, device.alias+" 0", row["name"])
					require.Equal(t, true, row["archived"])
				case history:
					require.Equal(t, "invoice", row["content"])
					require.Equal(t, pageTestJID(0), row["chat_jid"])
					require.Equal(t, pageTestJID(0), first["chat_info"].(map[string]any)["jid"])
				case schedules:
					require.Equal(t, "text", row["message_type"])
					require.Equal(t, "active", row["status"])
				case calls:
					require.Equal(t, pageTestJID(1), row["chat_jid"])
					require.Equal(t, wantIDs[0], row["call_metadata"].(map[string]any)["call_id"])
				}
				require.Equal(t, first, r.read(t, app, device.alias, map[string]any{"limit": 25}))
				next := r.read(t, app, device.alias, map[string]any{"offset": 25})
				checkListPage(t, next, r.key, wantIDs[n:], 25, 25, device.count)
			}
		})
	}
	t.Run("archive filter distinguishes false from omission", func(t *testing.T) {
		for _, archived := range []bool{false, true} {
			want := []string{}
			for i := 0; i < 26; i++ {
				if (i%2 == 0) == archived {
					want = append(want, pageTestJID(i))
				}
			}
			page := chats.read(t, app, "office", map[string]any{"archived": archived})
			checkListPage(t, page, chats.key, want, 25, 0, len(want))
		}
	})
	t.Run("search and media filters before history offset and count", func(t *testing.T) {
		page := history.read(t, app, "office", map[string]any{"media_only": true, "search": "invoice", "offset": 10})
		checkListPage(t, page, history.key, []string{"office-04", "office-02"}, 25, 10, 12)
	})
}
