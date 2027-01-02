package usecase

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"image"
	"image/png"
	"mime/multipart"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	domainMessage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/message"
	domainSend "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
)

var groupStatusNodes = []waBinary.Node{{Tag: "meta", Attrs: waBinary.Attrs{"is_group_status": "true", "origin": "group_status"}}}

func TestSendGroupStatus(t *testing.T) {
	f := newScopeFixture(t)
	f.storeChat(t, scopeDeviceA, 604800) // the group's own disappearing timer must not reach the status
	ctx := scopeContext(scopeDeviceA)
	service := NewSendService(f.repo)
	t.Cleanup(service.Wait)
	service.validateRecipient = func(_ *whatsmeow.Client, phone string) (types.JID, error) { return types.ParseJID(phone) }
	service.uploadMediaFn = func(context.Context, *whatsmeow.Client, whatsmeow.MediaType, []byte, types.JID) (whatsmeow.UploadResponse, error) {
		return whatsmeow.UploadResponse{URL: "https://mmg.example/m", DirectPath: "/m", FileLength: 4}, nil
	}
	var id string
	var sent *waE2E.Message
	var extra whatsmeow.SendRequestExtra
	service.sendMessage = func(_ *whatsmeow.Client, _ context.Context, to types.JID, msg *waE2E.Message, extras ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		require.Equal(t, scopeGroup, to)
		sent, extra = msg, whatsmeow.SendRequestExtra{}
		if len(extras) > 0 {
			extra = extras[0]
		}
		return whatsmeow.SendResponse{ID: id, Timestamp: time.Now().Truncate(time.Second)}, nil
	}
	file := func(t *testing.T, field, name, mime string, data []byte) *multipart.FileHeader {
		upload, cleanup, err := utils.NewMultipartFile(field, name, mime, bytes.NewReader(data))
		require.NoError(t, err)
		t.Cleanup(cleanup)
		return upload
	}
	var photo bytes.Buffer
	require.NoError(t, png.Encode(&photo, image.NewRGBA(image.Rect(0, 0, 8, 8))))
	base := domainSend.BaseRequest{Phone: scopeGroup.String()}

	for name, tt := range map[string]struct {
		send      func(*testing.T) error
		source    waE2E.ContextInfo_StatusSourceType
		mediaType string
		context   func(*waE2E.Message) *waE2E.ContextInfo
	}{
		"text": {func(t *testing.T) error {
			_, err := service.SendText(ctx, domainSend.MessageRequest{BaseRequest: base, Message: "highlight", BackgroundColor: "#00aa33", AsGroupStatus: true})
			return err
		}, waE2E.ContextInfo_TEXT, "", func(m *waE2E.Message) *waE2E.ContextInfo { return m.GetExtendedTextMessage().GetContextInfo() }},
		"image": {func(t *testing.T) error {
			_, err := service.SendImage(ctx, domainSend.ImageRequest{BaseRequest: base, Image: file(t, "image", "a.png", "image/png", photo.Bytes()), Caption: "highlight", AsGroupStatus: true})
			return err
		}, waE2E.ContextInfo_IMAGE, "image", func(m *waE2E.Message) *waE2E.ContextInfo { return m.GetImageMessage().GetContextInfo() }},
		"video": {func(t *testing.T) error {
			_, err := service.SendVideo(ctx, domainSend.VideoRequest{BaseRequest: base, Video: file(t, "video", "a.avi", "video/avi", testAVI(t)), AsGroupStatus: true})
			return err
		}, waE2E.ContextInfo_VIDEO, "video", func(m *waE2E.Message) *waE2E.ContextInfo { return m.GetVideoMessage().GetContextInfo() }},
		"gif": {func(t *testing.T) error {
			_, err := service.SendVideo(ctx, domainSend.VideoRequest{BaseRequest: base, Video: file(t, "video", "a.avi", "video/avi", testAVI(t)), GifPlayback: true, AsGroupStatus: true})
			return err
		}, waE2E.ContextInfo_GIF, "video", func(m *waE2E.Message) *waE2E.ContextInfo { return m.GetVideoMessage().GetContextInfo() }},
	} {
		t.Run(name, func(t *testing.T) {
			id = "STATUS-" + name
			require.NoError(t, tt.send(t))
			info := tt.context(sent.GetGroupStatusMessageV2().GetMessage())
			require.NotNil(t, info, "the content goes inside the group status wrapper")
			require.True(t, info.GetIsGroupStatus())
			require.NotNil(t, info.StatusSourceType, "image is the zero value, so it must be set explicitly")
			require.Equal(t, tt.source, info.GetStatusSourceType())
			require.Nil(t, info.Expiration)
			require.Len(t, sent.GetMessageContextInfo().GetMessageSecret(), 32)
			require.NotNil(t, extra.AdditionalNodes)
			require.Equal(t, groupStatusNodes, *extra.AdditionalNodes)
			require.True(t, extra.CheckPermissions, "WhatsApp accepts a status it then delivers to nobody")

			service.Wait()
			stored, err := f.repo.GetMessageByIDChatAndDevice(scopeDeviceA, scopeGroup.String(), id)
			require.NoError(t, err)
			require.NotNil(t, stored)
			require.Equal(t, tt.mediaType, stored.MediaType)
			require.True(t, utils.IsGroupStatusMetadata(stored.ContextMetadata))
		})
	}

	id = "CHAT"
	_, err := service.SendText(ctx, domainSend.MessageRequest{BaseRequest: base, Message: "hi"})
	require.NoError(t, err)
	require.Equal(t, "hi", sent.GetExtendedTextMessage().GetText())
	require.False(t, extra.CheckPermissions)
	require.Nil(t, extra.AdditionalNodes)

	service.sendMessage = func(*whatsmeow.Client, context.Context, types.JID, *waE2E.Message, ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		return whatsmeow.SendResponse{}, whatsmeow.ErrNoPermissionInGroup
	}
	_, err = service.SendText(ctx, domainSend.MessageRequest{BaseRequest: base, Message: "hi", AsGroupStatus: true})
	var refused pkgError.GenericError
	require.ErrorAs(t, err, &refused)
	require.Equal(t, http.StatusForbidden, refused.StatusCode())
	require.Equal(t, "GROUP_ADMIN_REQUIRED", refused.ErrCode())
}

// slowSentStore gives a caller time to act between the send and its history row.
type slowSentStore struct {
	domainChatStorage.IChatStorageRepository
}

func (r slowSentStore) StoreSentMessage(ctx context.Context, message *domainChatStorage.Message) error {
	time.Sleep(100 * time.Millisecond)
	return r.IChatStorageRepository.StoreSentMessage(ctx, message)
}

// A revoke right after the send needs the stored marker to remove the status.
func TestGroupStatusIsStoredBeforeTheSendReturns(t *testing.T) {
	f := newScopeFixture(t)
	f.storeChat(t, scopeDeviceA, 0)
	service := NewSendService(slowSentStore{f.repo})
	t.Cleanup(service.Wait)
	service.validateRecipient = func(_ *whatsmeow.Client, phone string) (types.JID, error) { return types.ParseJID(phone) }
	service.sendMessage = func(*whatsmeow.Client, context.Context, types.JID, *waE2E.Message, ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		return whatsmeow.SendResponse{ID: "FRESH", Timestamp: time.Now().Truncate(time.Second)}, nil
	}
	_, err := service.SendText(scopeContext(scopeDeviceA), domainSend.MessageRequest{
		BaseRequest: domainSend.BaseRequest{Phone: scopeGroup.String()}, Message: "highlight", AsGroupStatus: true,
	})
	require.NoError(t, err)
	stored, err := f.repo.GetMessageByIDChatAndDevice(scopeDeviceA, scopeGroup.String(), "FRESH")
	require.NoError(t, err)
	require.NotNil(t, stored)
	require.True(t, utils.IsGroupStatusMetadata(stored.ContextMetadata))
}

// firstWriteFails loses the first history row and holds the retry until released.
type firstWriteFails struct {
	domainChatStorage.IChatStorageRepository
	writes  *atomic.Int32
	release chan struct{}
}

func (r firstWriteFails) StoreSentMessage(ctx context.Context, message *domainChatStorage.Message) error {
	if r.writes.Add(1) == 1 {
		return errors.New("database is locked")
	}
	<-r.release
	return r.IChatStorageRepository.StoreSentMessage(ctx, message)
}

// Until the retry writes the row, only the caller can tell a revoke what to delete.
func TestUnstoredGroupStatusTellsTheCaller(t *testing.T) {
	var photo bytes.Buffer
	require.NoError(t, png.Encode(&photo, image.NewRGBA(image.Rect(0, 0, 8, 8))))
	base := domainSend.BaseRequest{Phone: scopeGroup.String()}
	for name, send := range map[string]func(context.Context, *testing.T, domainSend.ISendUsecase) (domainSend.GenericResponse, error){
		"text": func(ctx context.Context, _ *testing.T, s domainSend.ISendUsecase) (domainSend.GenericResponse, error) {
			return s.SendText(ctx, domainSend.MessageRequest{BaseRequest: base, Message: "highlight", AsGroupStatus: true})
		},
		"image": func(ctx context.Context, t *testing.T, s domainSend.ISendUsecase) (domainSend.GenericResponse, error) {
			upload, cleanup, err := utils.NewMultipartFile("image", "a.png", "image/png", bytes.NewReader(photo.Bytes()))
			require.NoError(t, err)
			t.Cleanup(cleanup)
			return s.SendImage(ctx, domainSend.ImageRequest{BaseRequest: base, Image: upload, AsGroupStatus: true})
		},
		"video": func(ctx context.Context, t *testing.T, s domainSend.ISendUsecase) (domainSend.GenericResponse, error) {
			upload, cleanup, err := utils.NewMultipartFile("video", "a.avi", "video/avi", bytes.NewReader(testAVI(t)))
			require.NoError(t, err)
			t.Cleanup(cleanup)
			return s.SendVideo(ctx, domainSend.VideoRequest{BaseRequest: base, Video: upload, AsGroupStatus: true})
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newScopeFixture(t)
			f.storeChat(t, scopeDeviceA, 0)
			release := make(chan struct{})
			service := NewSendService(firstWriteFails{f.repo, new(atomic.Int32), release})
			service.validateRecipient = func(_ *whatsmeow.Client, phone string) (types.JID, error) { return types.ParseJID(phone) }
			service.uploadMediaFn = func(context.Context, *whatsmeow.Client, whatsmeow.MediaType, []byte, types.JID) (whatsmeow.UploadResponse, error) {
				return whatsmeow.UploadResponse{URL: "https://mmg.example/m", DirectPath: "/m", FileLength: 4}, nil
			}
			var sends atomic.Int32
			service.sendMessage = func(*whatsmeow.Client, context.Context, types.JID, *waE2E.Message, ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
				sends.Add(1)
				return whatsmeow.SendResponse{ID: "UNSTORED", Timestamp: time.Now().Truncate(time.Second)}, nil
			}

			ctx := whatsapp.ContextWithIdempotencyKey(scopeContext(scopeDeviceA), rand.Text())
			response, err := send(ctx, t, service)
			repeat, repeatErr := send(ctx, t, service)
			close(release)
			service.Wait()
			require.NoError(t, repeatErr)
			require.Equal(t, response, repeat, "a caller who lost the first response needs the same warning")
			require.NoError(t, err, "WhatsApp accepted it, so a schedule must not send it again")
			require.Equal(t, "UNSTORED", response.MessageID)
			require.Equal(t, scopeGroup.String(), response.RecipientJID)
			require.Contains(t, response.Status, "as_group_status")
			require.EqualValues(t, 1, sends.Load())
			stored, err := f.repo.GetMessageByIDChatAndDevice(scopeDeviceA, scopeGroup.String(), "UNSTORED")
			require.NoError(t, err)
			require.NotNil(t, stored, "the background write repairs the row")
			require.True(t, utils.IsGroupStatusMetadata(stored.ContextMetadata))
		})
	}
}

// WhatsApp acknowledges a plain revoke of a group status and leaves the status up.
func TestRevokeGroupStatusCarriesTheStatusMarker(t *testing.T) {
	const marker = `{"is_group_status":true}`
	for name, tt := range map[string]struct {
		message domainChatStorage.Message
		flag    bool
		nodes   []waBinary.Node
	}{
		"own status":                {domainChatStorage.Message{Sender: scopeDeviceA, IsFromMe: true, ContextMetadata: marker}, false, groupStatusNodes},
		"member's status":           {domainChatStorage.Message{Sender: scopeMember.String(), ContextMetadata: marker}, false, groupStatusNodes},
		"ordinary message":          {domainChatStorage.Message{Sender: scopeDeviceA, IsFromMe: true}, false, nil},
		"stored row beats the flag": {domainChatStorage.Message{Sender: scopeDeviceA, IsFromMe: true}, true, nil},
	} {
		t.Run(name, func(t *testing.T) {
			f := newScopeFixture(t)
			tt.message.ID, tt.message.DeviceID, tt.message.Content = "target", scopeDeviceA, "highlight"
			f.storeMessage(t, tt.message)
			var nodes []waBinary.Node
			f.service.sendMessageFn = func(_ context.Context, _ *whatsmeow.Client, _ types.JID, msg *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
				// whatsmeow sets the edit attribute only on an unwrapped revoke.
				require.Equal(t, "target", msg.GetProtocolMessage().GetKey().GetID())
				require.Equal(t, tt.message.IsFromMe, msg.GetProtocolMessage().GetKey().GetFromMe())
				if len(extra) > 0 {
					require.False(t, extra[0].CheckPermissions)
					nodes = *extra[0].AdditionalNodes
				}
				return whatsmeow.SendResponse{ID: "revoke"}, nil
			}
			_, err := f.service.RevokeMessage(scopeContext(scopeDeviceA), domainMessage.RevokeRequest{MessageID: "target", Phone: scopeGroup.String(), AsGroupStatus: tt.flag})
			require.NoError(t, err)
			require.Equal(t, tt.nodes, nodes)
		})
	}
}

// The row can be gone, for example after the chat was deleted here.
func TestRevokeGroupStatusWithoutItsRow(t *testing.T) {
	f := newScopeFixture(t)
	var sent []whatsmeow.SendRequestExtra
	f.service.sendMessageFn = func(_ context.Context, _ *whatsmeow.Client, _ types.JID, msg *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		require.True(t, msg.GetProtocolMessage().GetKey().GetFromMe())
		sent = extra
		return whatsmeow.SendResponse{ID: "revoke"}, nil
	}
	ctx := scopeContext(scopeDeviceA)
	_, err := f.service.RevokeMessage(ctx, domainMessage.RevokeRequest{MessageID: "gone", Phone: scopeGroup.String(), AsGroupStatus: true})
	require.NoError(t, err)
	require.Len(t, sent, 1)
	require.Equal(t, groupStatusNodes, *sent[0].AdditionalNodes)

	_, err = f.service.RevokeMessage(ctx, domainMessage.RevokeRequest{MessageID: "gone", Phone: scopeMember.String(), AsGroupStatus: true})
	var invalid pkgError.ValidationError
	require.ErrorAs(t, err, &invalid)
}
