package cmd

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/app"
	storage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/device"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/message"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/newsletter"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/sqlite"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/deviceapi"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/usecase"
	"github.com/fasthttp/websocket"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

// The session probe never connects a WhatsApp client.
type sessionProbe struct {
	device.IDeviceUsecase
	id string
}

func (s *sessionProbe) LoginDevice(_ context.Context, id string) (app.LoginResponse, error) {
	s.id = id
	return app.LoginResponse{ImagePath: "statics/qrcode/test.png"}, nil
}

func (s *sessionProbe) LogoutDevice(_ context.Context, id string) error {
	s.id = id
	return nil
}

func (s *sessionProbe) ReconnectDevice(_ context.Context, id string) error {
	s.id = id
	return nil
}

type messageDownload struct{ message.IMessageUsecase }

func (messageDownload) DownloadMedia(context.Context, message.DownloadMediaRequest) (message.DownloadMediaResponse, error) {
	return message.DownloadMediaResponse{FilePath: "statics/media/test image.jpg"}, nil
}

// A phone can unlink the slot and pair another account during a download.
type repairedDownload struct {
	messageDownload
	repair func()
}

func (d repairedDownload) DownloadMedia(ctx context.Context, req message.DownloadMediaRequest) (message.DownloadMediaResponse, error) {
	d.repair()
	return d.messageDownload.DownloadMedia(ctx, req)
}

type newsletterDownload struct{ newsletter.INewsletterUsecase }

func (newsletterDownload) DownloadMedia(context.Context, newsletter.DownloadMediaRequest) (newsletter.DownloadMediaResponse, error) {
	return newsletter.DownloadMediaResponse{FilePath: "statics/media/test image.jpg"}, nil
}

type keyWriteLostAck struct{ storage.IChatStorageRepository }

func (r keyWriteLostAck) SetDeviceAPIKey(ctx context.Context, key storage.DeviceAPIKey, previous string) (bool, error) {
	if changed, err := r.IChatStorageRepository.SetDeviceAPIKey(ctx, key, previous); !changed || err != nil {
		return changed, err
	}
	return false, io.ErrUnexpectedEOF
}

type boundedKeyLookup struct {
	storage.IChatStorageRepository
	scopeBatches [][]string
}

func (r *boundedKeyLookup) ListDeviceAPIKeyScopes(ctx context.Context, ids []string) (map[string]storage.DeviceAPIKey, error) {
	r.scopeBatches = append(r.scopeBatches, ids)
	return r.IChatStorageRepository.ListDeviceAPIKeyScopes(ctx, ids)
}

func (r *boundedKeyLookup) DeviceAPIKeyByHash(ctx context.Context, hash string) (*storage.DeviceAPIKey, error) {
	if _, ok := ctx.Deadline(); !ok {
		return nil, context.DeadlineExceeded
	}
	return r.IChatStorageRepository.DeviceAPIKeyByHash(ctx, hash)
}

func TestDeviceAPI(t *testing.T) {
	auth, ui, base, statics := config.AppBasicAuthCredential, config.AppUIEnabled, config.AppBasePath, config.AppStaticsRequireAuth
	chatwoot, voice := config.ChatwootEnabled, config.WhatsappVoIPEnabled
	mcp, oauth, uri := config.McpEnabled, config.McpOAuthEnabled, config.McpOAuthDBURI
	t.Cleanup(func() {
		config.AppBasicAuthCredential, config.AppUIEnabled, config.AppBasePath, config.AppStaticsRequireAuth = auth, ui, base, statics
		config.ChatwootEnabled, config.WhatsappVoIPEnabled = chatwoot, voice
		config.McpEnabled, config.McpOAuthEnabled, config.McpOAuthDBURI = mcp, oauth, uri
	})
	dir := t.TempDir()
	oldRoot := storedStaticRoot
	storedStaticRoot = dir
	t.Cleanup(func() { storedStaticRoot = oldRoot })
	for _, file := range []string{"qrcode/test.png", "media/test image.jpg"} {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, filepath.Dir(file)), 0700))
		require.NoError(t, os.WriteFile(filepath.Join(dir, file), []byte("fixture"), 0600))
	}
	config.AppBasicAuthCredential, config.AppUIEnabled, config.AppBasePath, config.AppStaticsRequireAuth = []string{"admin:secret"}, false, "/Gowa/", false
	config.ChatwootEnabled, config.WhatsappVoIPEnabled = true, true
	config.McpEnabled, config.McpOAuthEnabled, config.McpOAuthDBURI = false, false, "file:"+filepath.Join(dir, "oauth.db")
	db, err := sql.Open(sqlite.DriverName, filepath.Join(dir, "chat.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	repo := chatstorage.NewStorageRepository(db)
	require.NoError(t, repo.InitializeSchema())
	dm := whatsapp.NewDeviceManager(nil, nil, repo)
	jid := types.JID{User: "15550000001", Server: types.DefaultUserServer, Device: 3}
	client := &whatsmeow.Client{Store: &store.Device{ID: &jid}}
	require.NoError(t, dm.AddDevice(whatsapp.NewDeviceInstance("one", client, repo)))
	lookup := &boundedKeyLookup{IChatStorageRepository: repo}
	svc := services{dm: dm, repo: lookup, Call: usecase.NewCallService(repo)}
	svc.App = usecase.NewAppService(dm, nil)
	probe := &sessionProbe{IDeviceUsecase: usecase.NewDeviceService(dm, svc.App, nil)}
	svc.Device = probe
	svc.Message, svc.Newsletter = messageDownload{}, newsletterDownload{}
	svc.Chat = usecase.NewChatService(repo)
	send := &documentSendProbe{}
	svc.Send = send
	build := func() *fiber.App {
		t.Helper()
		server, err := buildApp(t.Context(), svc)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, server.Shutdown()) })
		return server
	}
	server := build()
	const admin = "admin"
	const endpoint = "/devices/one/api-key"
	const read = `{"scopes":["whatsapp:read"]}`
	request := func(auth, method, path, header, body string, want int) string {
		t.Helper()
		target := "/gOWa" + path
		if strings.HasPrefix(path, "http://") {
			target = path
		}
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if strings.HasPrefix(body, "reply_message_id=") {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		if auth == admin {
			req.SetBasicAuth("admin", "secret")
		} else if auth != "" {
			req.Header.Set("Authorization", "Bearer "+auth)
		}
		if header != "" {
			req.Header.Set("X-Device-Id", header)
		}
		if strings.Contains(path, "authorization=") {
			req.Header.Set("Connection", "Upgrade")
			req.Header.Set("Upgrade", "websocket")
		}
		res, err := server.Test(req)
		require.NoError(t, err)
		defer res.Body.Close()
		raw, err := io.ReadAll(res.Body)
		require.NoError(t, err)
		require.Equal(t, want, res.StatusCode, "%s %s", method, strings.Split(path, "?")[0])
		if want == 403 && method != http.MethodHead {
			require.Contains(t, string(raw), "ACCESS_DENIED")
		}
		if want == 200 && strings.HasPrefix(path, endpoint) && method == "POST" {
			require.Contains(t, res.Header.Get("Cache-Control"), "no-store")
		}
		return string(raw)
	}
	issue := func(path, body string) string {
		t.Helper()
		raw := request(admin, "POST", path, "", body, 200)
		var envelope struct {
			Results struct {
				Key string `json:"api_key"`
			}
		}
		require.NoError(t, json.Unmarshal([]byte(raw), &envelope))
		require.True(t, strings.HasPrefix(envelope.Results.Key, deviceapi.Prefix))
		return envelope.Results.Key
	}

	require.Contains(t, request(admin, "GET", "/app/info", "", "", 200), `"device_api_keys":false`)
	request(admin, "GET", "/devices?include_api_key_scopes=true", "", "", 200)
	require.Empty(t, lookup.scopeBatches)
	config.AppStaticsRequireAuth = true
	server = build()
	request(admin, "GET", "/devices/one/status", "", "", 200)
	request("", "POST", endpoint, "", read, 401)
	for _, invalid := range []string{"", "{}", `{"scopes":[]}`, `{"scopes":["whatsapp:reed"]}`, `{"scopes":["whatsapp:read","device:*"]}`, `{"scopes":["whatsapp:send","whatsapp:send"]}`} {
		request(admin, "POST", endpoint, "", invalid, 400)
	}
	key := issue(endpoint, read)
	request(admin, "POST", endpoint, "", read, 409)
	stored, err := repo.DeviceAPIKey(t.Context(), "one")
	require.NoError(t, err)
	require.Equal(t, deviceapi.Hash(key), stored.Hash)
	request(admin, "GET", "/chats", "", "", 403) // sole device cannot bypass key
	config.AppStaticsRequireAuth = false
	_, err = buildApp(t.Context(), svc)
	require.ErrorContains(t, err, "APP_STATICS_REQUIRE_AUTH")
	config.AppStaticsRequireAuth = true
	server = build() // persisted key survives rebuilding the app
	require.NoError(t, dm.AddDevice(whatsapp.NewDeviceInstance("two", nil, repo)))
	request(admin, "GET", "/devices/two/status", "", "", 200)
	request(admin, "GET", "/devices/one/status", "", "", 403)
	request(admin, "GET", "/devices/unknown/status", "", "", 404)
	request(admin, "GET", "/chats", "unknown", "", 404)
	inventory := request(admin, "GET", "/devices?limit=1", "", "", 200)
	require.Contains(t, inventory, `"total":2`)
	require.NotContains(t, inventory, key)
	require.NotContains(t, inventory, stored.Hash)
	require.NotContains(t, inventory, "api_key_scopes")
	inventory = request(admin, "GET", "/devices?include_api_key_scopes=true", "", "", 200)
	require.Equal(t, [][]string{{"one", "two"}}, lookup.scopeBatches)
	require.Contains(t, inventory, `"api_key_scopes":["whatsapp:read"]`)
	require.Equal(t, 1, strings.Count(inventory, "api_key_scopes"), "omitted for a slot without a key")
	require.NotContains(t, inventory, key)
	require.NotContains(t, inventory, stored.Hash)
	request(key, "GET", "/devices?include_api_key_scopes=true", "", "", 403)
	require.Contains(t, request(admin, "GET", "/app/info", "", "", 200), `"device_api_keys":true`)
	request(key, "GET", "/DeViCes/%6Fne/StAtUs///", "", "", 200)
	request(key, "GET", "/devices/"+jid.String()+"/status", "", "", 200)
	request(key, "GET", "/chats", "", "", 200)
	request(key, "GET", "/chats", jid.ToNonAD().String(), "", 200)
	request(key, "GET", "/chats?device_id=two", "one", "", 403)
	request(key, "GET", "/chats?device_id=one&device_id=two", "", "", 403)
	request(key, "POST", "/send/message", "", "{}", 403)
	request(key, "POST", "/send/interactive-reply", "", "{}", 403)
	request(admin, "GET", "/chats", jid.String(), "", 403)
	request(admin, "POST", "/chatwoot/sync", "", `{"device_id":"one"}`, 403)
	request(admin, "GET", "/chatwoot/sync/status?device_id=one", "", "", 403)
	for _, id := range []string{"unknown", ""} {
		require.Contains(t, request(admin, "POST", "/chatwoot/sync", "", `{"device_id":"`+id+`"}`, 400), "DEVICE_NOT_FOUND")
		require.Contains(t, request(admin, "GET", "/chatwoot/sync/status?device_id="+id, "", "", 400), "DEVICE_NOT_FOUND")
	}
	request(key, "POST", "/chatwoot/sync", "", `{"device_id":"unknown"}`, 403)
	request(admin, "GET", "/statics/media/example", "", "", 403)
	require.Equal(t, request(key, "GET", "/chats", "unknown", "", 403), request(key, "GET", "/chats", "two", "", 403))
	require.Equal(t, request(key, "GET", "/devices/unknown/status", "", "", 403), request(key, "GET", "/devices/two/status", "", "", 403))
	for _, route := range []string{
		"GET /", "GET /app/info", "GET /app/metrics", "HEAD /MeTRics/", "GET /devices", "POST /devices", "DELETE /devices/one",
		"POST " + endpoint, "POST " + endpoint + "/rotate", "DELETE " + endpoint,
		"PATCH /devices/one/webhook", "GET /devices/one/WEBHOOK/", "GET /devices/one/%77ebhook",
		"PUT /devices/one/proxy", "GET /devices/one/proxy", "POST /devices/one/proxy/check",
		"POST /chatwoot/sync", "GET /chatwoot/sync/status", "GET /chatwoot/configs", "GET /devices/one/chatwoot/config",
		"PUT /devices/one/chatwoot/config", "DELETE /devices/one/chatwoot/config", "GET /statics/media/file",
		"GET /unknown", "GET /group/invite-link?reset=true", "POST /user/block", "POST /chat/1/delete", "POST /message/1/delete",
		"GET /call/recording", "POST /call/media", "POST /call/answer", "POST /call/start",
	} {
		method, path, _ := strings.Cut(route, " ")
		request(key, method, path, "", "", 403)
	}
	for _, route := range []string{"GET /login", "HEAD /LOGIN/", "POST /login/code", "POST /logout", "POST /reconnect", "GET /passkey", "POST /passkey/response", "POST /passkey/confirm"} {
		method, path, _ := strings.Cut(route, " ")
		for _, credential := range []string{admin, key} {
			request(credential, method, "/devices/one"+path, "", "", 403)
		}
	}
	require.Empty(t, probe.id)
	fileURL := func(auth, path, slot, field string) string {
		t.Helper()
		var data struct{ Results map[string]any }
		body := request(auth, "GET", path, slot, "", 200)
		require.NoError(t, json.Unmarshal([]byte(body), &data))
		link := data.Results[field].(string)
		require.Contains(t, link, "/Gowa/statics/")
		require.NotContains(t, link, deviceapi.Prefix)
		require.Equal(t, "fixture", request(auth, "GET", link, "", "", 200))
		return link
	}
	qr := fileURL(admin, "/devices/two/login", "", "qr_link")
	request(key, "GET", qr, "", "", 403)
	for _, path := range []string{"/message/id/download", "/newsletter/messages/123/download"} {
		media := fileURL(key, path, "one", "file_url")
		request("", "GET", media, "", "", 401)
		request(admin, "GET", media, "", "", 403)
		request(key, "GET", strings.Replace(media, "test%20image", "other", 1), "", "", 403)
		request(key, "GET", strings.Replace(media, "device_id=one", "device_id=two", 1), "", "", 403)
		other := fileURL(admin, path, "two", "file_url")
		request(key, "GET", other, "", "", 403)
	}
	basicQuery := url.QueryEscape(base64.StdEncoding.EncodeToString([]byte("admin:secret")))
	for _, socket := range []string{"/ws", "/call/audio", "/call/video"} {
		request("", "GET", socket+"?device_id=one&authorization="+basicQuery, "", "", 403)
		request("", "GET", socket+"?device_id=one&authorization="+key, "", "", 403)
		request(admin, "GET", socket+"?device_id=one&authorization="+key, "", "", 403)
		request(key, "GET", socket+"?device_id=two", "", "", 403)
	}
	request(key, "GET", "/call/audio?device_id=one", "", "", 403)
	request(key, "GET", "/call/video?device_id=one", "", "", 403)
	request("", "GET", "/devices/one/status?authorization="+key, "", "", 401)

	// Use a real handshake so the browser sees only the negotiated protocol.
	t.Run("browser socket", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		defer ln.Close()
		socketApp, err := buildApp(t.Context(), svc)
		require.NoError(t, err)
		go socketApp.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true})
		defer socketApp.Shutdown()
		dialer := websocket.Dialer{HandshakeTimeout: 3 * time.Second, Subprotocols: []string{"gowa.device", key}}
		addr := "ws://" + ln.Addr().String() + "/Gowa/call/audio?call_id=test&device_id=" + jid.String()
		_, resp, err := dialer.Dial(addr, nil)
		require.Error(t, err)
		require.NotNil(t, resp)
		resp.Body.Close()
		require.Equal(t, 403, resp.StatusCode, "read alone cannot open a call")
		dialer.Subprotocols[1] = issue(endpoint+"/rotate", `{"scopes":["whatsapp:read","whatsapp:send"]}`)
		cached := http.Header{"Authorization": {"Basic " + base64.StdEncoding.EncodeToString([]byte("admin:secret"))}}
		conn, resp, err := dialer.Dial(addr, cached)
		require.NoError(t, err)
		defer conn.Close()
		resp.Body.Close()
		require.Equal(t, "gowa.device", conn.Subprotocol())
		require.Equal(t, []string{"gowa.device"}, resp.Header.Values("Sec-WebSocket-Protocol"))
		dialer.Subprotocols[1] = "gowa_dev_invalid"
		_, resp, err = dialer.Dial(addr, cached)
		require.Error(t, err)
		require.NotNil(t, resp)
		resp.Body.Close()
		require.Equal(t, 401, resp.StatusCode, "never fall back to cached Basic Auth")
	})

	sendKey := issue(endpoint+"/rotate", `{"scopes":["whatsapp:send","whatsapp:manage"]}`)
	require.Contains(t, request(admin, "GET", "/devices?include_api_key_scopes=true&limit=1", "", "", 200), `"api_key_scopes":["whatsapp:send","whatsapp:manage"]`)
	require.Equal(t, []string{"one"}, lookup.scopeBatches[len(lookup.scopeBatches)-1])
	request(key, "GET", "/devices/one/status", "", "", 401)
	request(sendKey, "GET", "/chats", "", "", 403)
	for _, kind := range []string{"message", "image", "file", "video", "audio", "sticker"} {
		request(sendKey, "POST", "/send/"+kind, "", `{"reply_message_id":"m","scheduled_at":"2031-05-05T00:00:00Z"}`, 403)
	}
	request(sendKey, "POST", "/send/message", "", "reply_message_id=M", 403)
	request(sendKey, "POST", "/send/interactive-reply", "", "{}", 403)
	request(sendKey, "POST", "/message/1/forward", "", "{}", 403)
	require.Nil(t, send.device)
	request(sendKey, "POST", "/send/file", "", `{"phone":"628","file_url":"https://example.org/file.pdf"}`, 200)
	require.Equal(t, "one", send.device.ID())
	manage := issue(endpoint+"/rotate", `{"scopes":["whatsapp:manage"]}`)
	request(manage, "POST", "/group/participants", "", `{"send_invite":true}`, 403)
	request(manage, "POST", "/user/my/privacy", "", "{}", 403)
	session := issue(endpoint+"/rotate", `{"scopes":["whatsapp:session"]}`)
	rotated := issue(endpoint+"/rotate", "")
	request(session, "POST", "/devices/one/logout", "", "", 401)
	request(rotated, "GET", "/devices/one/status", "", "", 403)
	request(rotated, "POST", "/devices/two/logout", "", "", 403)
	request(rotated, "POST", "/devices/one/logout", "two", "", 403)
	request(rotated, "POST", "/devices/one/logout?device_id=two", "", "", 403)
	for _, op := range []string{"logout", "reconnect"} {
		probe.id = ""
		request(rotated, "POST", "/devices/one/"+op, "", "", 200)
		require.Equal(t, "one", probe.id)
	}
	login := fileURL(rotated, "/devices/one/login", "", "qr_link")
	request(admin, "GET", login, "", "", 403)
	rotated = issue(endpoint+"/rotate", "")
	request(rotated, "GET", login, "", "", 403)
	request(admin, "DELETE", endpoint, "", "", 200)
	require.NotContains(t, request(admin, "GET", "/devices?include_api_key_scopes=true", "", "", 200), "api_key_scopes")
	request(rotated, "POST", "/devices/one/logout", "", "", 401)
	request(admin, "GET", "/devices/one/status", "", "", 200)
	request(admin, "POST", "/devices/one/reconnect", "", "", 200)
	request(admin, "DELETE", endpoint, "", "", 409)
	key = issue(endpoint, read)
	// A client-chosen alias can be identical to the storage JID of "one".
	// Neither Basic nor a separate key may select its history via this slot.
	alias := jid.ToNonAD().String()
	require.NoError(t, dm.AddDevice(whatsapp.NewDeviceInstance(alias, nil, repo)))
	request(admin, "GET", "/chats", alias, "", 409)
	request(admin, "GET", "/chatwoot/sync/status?device_id="+alias, "", "", 403)
	otherKey := issue("/devices/"+alias+"/api-key", read)
	request(otherKey, "GET", "/chats", "", "", 409)
	request(otherKey, "GET", "/call/logs", "", "", 409)
	request(otherKey, "GET", "/devices/"+alias+"/status", "", "", 200)
	request(key, "GET", "/chats", alias, "", 403)
	// A link names the account that was authorized, not one paired meanwhile.
	next := types.JID{User: "15550000009", Server: types.DefaultUserServer, Device: 4}
	paired, _ := dm.GetDevice("one")
	svc.Message = repairedDownload{repair: func() {
		paired.SetClient(&whatsmeow.Client{Store: &store.Device{ID: &next}})
	}}
	server = build()
	var stale struct{ Results map[string]any }
	require.NoError(t, json.Unmarshal([]byte(request(key, "GET", "/message/id/download", "", "", 200)), &stale))
	require.Equal(t, next.ToNonAD().String(), paired.JID())
	request(key, "GET", stale.Results["file_url"].(string), "", "", 403)
	svc.Message = messageDownload{}
	server = build()
	fileURL(key, "/message/id/download", "one", "file_url")
	// A committed key rotation can lose its database acknowledgement.
	svc.repo = keyWriteLostAck{repo}
	server = build()
	slot, _ := dm.GetDevice("one")
	invalidated := slot.WatchSockets()
	request(admin, "POST", endpoint+"/rotate", "", "", 503)
	request(key, "GET", "/devices/one/status", "", "", 401)
	select {
	case <-invalidated:
	default:
		t.Fatal("uncertain key write left old sockets authorized")
	}
	// The registry can replace a slot after the manager took its list snapshot.
	old, _ := dm.GetDevice("two")
	replacement := old.CreatedAt().Add(time.Nanosecond)
	require.NoError(t, repo.PurgeDeviceData("two"))
	require.NoError(t, repo.CreateDeviceRecord(t.Context(), "two", replacement, nil, ""))
	changed, err := repo.SetDeviceAPIKey(t.Context(), storage.DeviceAPIKey{
		DeviceID: "two", CreatedAt: replacement, Hash: "fixture", Scopes: "whatsapp:session",
	}, "")
	require.NoError(t, err)
	require.True(t, changed)
	inventory = request(admin, "GET", "/devices?include_api_key_scopes=true&offset=1&limit=1", "", "", 200)
	require.Contains(t, inventory, `"id":"two"`)
	require.NotContains(t, inventory, "api_key_scopes")
	require.NoError(t, db.Close())
	// An unreadable registry cannot prove that Basic Auth may use a slot.
	for _, path := range []string{"/devices/one/status", "/chats?device_id=two"} {
		require.Contains(t, request(admin, "GET", path, "", "", 503), "DEVICE_API_UNAVAILABLE")
	}
	request(key, "GET", "/devices/one/status", "", "", 503)
	request(admin, "GET", "/devices?include_api_key_scopes=true", "", "", 503)
	request(admin, "GET", "/devices?include_api_key_scopes=true&offset=99", "", "", 200)
}
