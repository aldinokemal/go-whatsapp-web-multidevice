package usecase

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatwoot"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/rest"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

func TestRESTTextAndFileMirrorToChatwoot(t *testing.T) {
	for _, tc := range []struct {
		name          string
		forward       bool
		event, ignore string
		wantMirror    bool
	}{
		{"default", false, "message", "", false},
		{"opted in", true, "message", "", true},
		{"message event filtered", true, "device.logged_out", "", false},
		{"recipient JID excluded", true, "message", "@s.whatsapp.net", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			forward, events, ignore := config.ChatwootForwardRESTSends, config.ChatwootEvents, config.ChatwootIgnoreJids
			t.Cleanup(func() {
				config.ChatwootForwardRESTSends, config.ChatwootEvents, config.ChatwootIgnoreJids = forward, events, ignore
			})
			config.ChatwootForwardRESTSends, config.ChatwootEvents, config.ChatwootIgnoreJids = tc.forward, []string{tc.event}, nil
			if tc.ignore != "" {
				config.ChatwootIgnoreJids = []string{tc.ignore}
			}
			if tc.wantMirror {
				t.Run("extensionless filename", func(t *testing.T) { testRESTTextAndFileMirror(t, true, "Receipt Copy", false) })
				t.Run("document storage unavailable", func(t *testing.T) { testRESTTextAndFileMirror(t, true, "Receipt Copy.txt", true) })
			}
			testRESTTextAndFileMirror(t, tc.wantMirror, "Receipt Copy.txt", false)
		})
	}
}

type gatedRESTMirrorStore struct {
	domain.IChatStorageRepository
	ready        <-chan struct{}
	fileAttempts atomic.Int32
	failDocument bool
}

func (s *gatedRESTMirrorStore) StoreSentMessage(ctx context.Context, msg *domain.Message) error {
	if msg.MediaType == "document" && (s.fileAttempts.Add(1) == 1 || s.failDocument) {
		return context.DeadlineExceeded
	}
	select {
	case <-s.ready:
		err := s.IChatStorageRepository.StoreSentMessage(ctx, msg)
		if err == nil && msg.MediaType == "document" {
			// SQLite can save the message and then time out updating the chat.
			return context.DeadlineExceeded
		}
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func testRESTTextAndFileMirror(t *testing.T, wantMirror bool, filename string, failDocument bool) {
	t.Helper()
	enabled, auto, dir := config.ChatwootEnabled, config.WhatsappAutoDownloadMedia, config.PathStorages
	config.ChatwootEnabled, config.WhatsappAutoDownloadMedia, config.PathStorages = true, false, t.TempDir()
	t.Cleanup(func() {
		config.ChatwootEnabled, config.WhatsappAutoDownloadMedia, config.PathStorages = enabled, auto, dir
		chatwoot.InitClientRegistry(nil)
	})

	const phone, slot = "628333333333", "support"
	const caption, contents = "Your receipt", "original receipt bytes"
	repo := newScopeFixture(t).repo
	jid, _ := types.ParseJID(scopeDeviceA)
	client := &whatsmeow.Client{Store: &store.Device{ID: &jid}}
	device := whatsapp.NewDeviceInstance(slot, client, repo)
	dm := whatsapp.NewDeviceManager(nil, nil, repo)
	dm.AddDevice(device)
	var sends atomic.Int32
	service := NewSendService(repo)
	ready := make(chan struct{})
	releaseStore := sync.OnceFunc(func() { close(ready) })
	t.Cleanup(releaseStore)
	history := &gatedRESTMirrorStore{IChatStorageRepository: repo, ready: ready, failDocument: failDocument}
	if wantMirror {
		service.chatStorageRepo = history
	}
	service.validateRecipient = func(_ context.Context, _ *whatsmeow.Client, phone string) (types.JID, error) {
		return utils.ParseJID(phone)
	}
	service.uploadMediaFn = func(_ context.Context, _ *whatsmeow.Client, _ whatsmeow.MediaType, data []byte, _ types.JID) (whatsmeow.UploadResponse, error) {
		return whatsmeow.UploadResponse{FileLength: uint64(len(data))}, nil
	}
	service.sendMessage = func(_ *whatsmeow.Client, _ context.Context, to types.JID, _ *waE2E.Message, _ ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		return whatsmeow.SendResponse{ID: fmt.Sprintf("rest-%d", sends.Add(1)), Chat: to, Timestamp: time.Now()}, nil
	}

	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.SetContext(whatsapp.ContextWithDevice(c.Context(), device))
		return c.Next()
	})
	rest.InitRestSend(app, service)
	handler := rest.NewChatwootHandler(nil, service, nil, dm, repo)
	app.Post("/chatwoot/webhook/:device_id", handler.HandleDeviceWebhook)

	type mirror struct {
		Content    string `json:"content"`
		Type       string `json:"message_type"`
		Source     string `json:"source_id"`
		name, file string
		ack        chan int
	}
	mirrors := make(chan mirror)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/accounts/1/contacts/search":
			_ = json.NewEncoder(w).Encode(map[string]any{"payload": []chatwoot.Contact{{ID: 7, Name: "Customer", PhoneNumber: "+" + phone}}})
		case "GET /api/v1/accounts/1/contacts/7/conversations":
			io.WriteString(w, `{"payload":[{"id":42,"inbox_id":2,"status":"open"}]}`)
		case "POST /api/v1/accounts/1/conversations/42/messages":
			message := mirror{ack: make(chan int, 1)}
			if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
				part, header, err := r.FormFile("attachments[]")
				if err != nil {
					http.Error(w, err.Error(), 400)
					return
				}
				defer part.Close()
				data, err := io.ReadAll(part)
				if err != nil {
					http.Error(w, err.Error(), 400)
					return
				}
				message.name, message.file = header.Filename, string(data)
				message.Content, message.Type, message.Source = r.FormValue("content"), r.FormValue("message_type"), r.FormValue("source_id")
			} else if err := json.NewDecoder(r.Body).Decode(&message); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			select {
			case mirrors <- message:
			case <-t.Context().Done():
				return
			}
			select {
			case id := <-message.ack:
				_ = json.NewEncoder(w).Encode(chatwoot.Message{ID: id})
			case <-t.Context().Done():
			}
		default:
			t.Errorf("unexpected Chatwoot request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	require.NoError(t, repo.SaveChatwootDeviceConfig(&domain.ChatwootDeviceConfig{
		DeviceID: slot, Enabled: true, ChatwootURL: server.URL, APIToken: "test", WebhookSecret: "test", AccountID: 1, InboxID: 2,
	}))
	chatwoot.InitClientRegistry(repo)
	route, err := chatwoot.GetClientRegistry().Resolve(slot)
	require.NoError(t, err)
	route.Client.HTTPClient = server.Client()

	callback := func(id int, source, body string) {
		t.Helper()
		callbackBody := fmt.Sprintf(`{"id":%d,"event":"message_created","message_type":"outgoing","source_id":%q,"content":%q,"account":{"id":1},"conversation":{"id":42,"inbox_id":2,"meta":{"sender":{"phone_number":"+%s"}}}}`, id, source, body, phone)
		req := httptest.NewRequest(http.MethodPost, "/chatwoot/webhook/"+slot, strings.NewReader(callbackBody))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Chatwoot-Webhook-Secret", "test")
		resp, err := app.Test(req)
		require.NoError(t, err)
		resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
	}
	post := func(req *http.Request, contentType, waID, content, name, file string) {
		t.Helper()
		req.Header.Set("Content-Type", contentType)
		resp, err := app.Test(req)
		require.NoError(t, err)
		resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		if !wantMirror {
			return
		}
		drained := make(chan struct{})
		go func() {
			service.Wait()
			close(drained)
		}()
		if waID == "rest-1" {
			select {
			case <-drained:
				t.Fatal("shutdown finished while an acknowledged write was still blocked")
			case <-mirrors:
				t.Fatal("Chatwoot received a message before it was available for a quoted reply")
			case <-time.After(100 * time.Millisecond):
			}
			releaseStore()
		}
		select {
		case message := <-mirrors:
			stored, err := repo.GetMessageByIDAndDevice(scopeDeviceA, waID)
			require.NoError(t, err)
			if name != "" {
				require.EqualValues(t, 2, history.fileAttempts.Load())
			}
			if name != "" && failDocument {
				require.Nil(t, stored)
			} else {
				require.NotNil(t, stored, "the message must be available for quoting")
			}
			require.Equal(t, content, message.Content)
			require.Equal(t, "outgoing", message.Type)
			require.Equal(t, "WAID:"+waID, message.Source)
			require.Equal(t, name, message.name)
			require.Equal(t, file, message.file)
			// Deliver the callback before Chatwoot replies to the create request,
			// so only the source ID can prevent a second send to WhatsApp.
			id := int(time.Now().UnixNano())
			callback(id, message.Source, message.Content)
			message.ack <- id
		case <-time.After(3 * time.Second):
			t.Fatalf("Chatwoot never received %s", waID)
		}
		select {
		case <-drained:
		case <-time.After(3 * time.Second):
			t.Fatal("acknowledged send did not drain after Chatwoot replied")
		}
		link, err := repo.GetChatwootMessageLinkByWhatsAppID(scopeDeviceA, waID)
		require.NoError(t, err)
		require.NotNil(t, link)
		require.Equal(t, 42, link.ChatwootConversationID)
		require.Equal(t, "WAID:"+waID, link.SourceID)
	}
	post(httptest.NewRequest(http.MethodPost, "/send/message", strings.NewReader(`{"phone":"`+phone+`","message":"Hello"}`)), "application/json", "rest-1", "Hello", "", "")
	var buf bytes.Buffer
	form := multipart.NewWriter(&buf)
	require.NoError(t, form.WriteField("phone", phone))
	require.NoError(t, form.WriteField("caption", caption))
	file, err := form.CreateFormFile("file", filename)
	require.NoError(t, err)
	_, err = io.WriteString(file, contents)
	require.NoError(t, err)
	require.NoError(t, form.Close())
	post(httptest.NewRequest(http.MethodPost, "/send/file", &buf), form.FormDataContentType(), "rest-2", caption, filename, contents)

	require.EqualValues(t, 2, sends.Load(), "both REST sends must reach WhatsApp exactly once")
	if !wantMirror {
		select {
		case message := <-mirrors:
			t.Fatalf("unexpected Chatwoot mirror for %s", message.Source)
		case <-time.After(100 * time.Millisecond):
		}
		files, err := os.ReadDir(config.PathStorages)
		require.NoError(t, err)
		require.Empty(t, files, "no document should be staged")
	}
	// A genuine agent reply shares SendText with REST. It sends once and its
	// existing Chatwoot message remains the owner of the WhatsApp link.
	callback(72, "", "Agent reply")
	require.EqualValues(t, 3, sends.Load())
	link, err := repo.GetChatwootMessageLinkByWhatsAppID(scopeDeviceA, "rest-3")
	require.NoError(t, err)
	require.NotNil(t, link)
	require.Equal(t, 72, link.ChatwootMessageID)
	require.Empty(t, link.SourceID)
	service.Wait()
	stored, err := repo.GetMessageByIDAndDevice(scopeDeviceA, "rest-3")
	require.NoError(t, err)
	require.NotNil(t, stored)
	require.Eventually(t, func() bool {
		files, err := os.ReadDir(config.PathStorages)
		return err == nil && len(files) == 0
	}, time.Second, 10*time.Millisecond)
}
