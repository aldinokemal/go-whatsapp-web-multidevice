package usecase

import (
	"context"
	"errors"
	"testing"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	domainMessage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/message"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

func TestBuildPinMessage(t *testing.T) {
	key := &waCommon.MessageKey{ID: proto.String("3EB0789ABC123456")}
	now := time.UnixMilli(1700000000123)

	t.Run("pin carries type, timestamp and duration", func(t *testing.T) {
		msg := buildPinMessage(key, true, new(domainMessage.PinDuration24Hours), now)
		require.NotNil(t, msg.GetPinInChatMessage())
		assert.Equal(t, waE2E.PinInChatMessage_PIN_FOR_ALL, msg.GetPinInChatMessage().GetType())
		assert.Equal(t, int64(1700000000123), msg.GetPinInChatMessage().GetSenderTimestampMS())
		assert.Same(t, key, msg.GetPinInChatMessage().GetKey())
		assert.Equal(t, uint32(86400), msg.GetMessageContextInfo().GetMessageAddOnDurationInSecs())
	})

	t.Run("unpin explicitly clears duration", func(t *testing.T) {
		msg := buildPinMessage(key, false, new(domainMessage.PinDuration24Hours), now)
		assert.Equal(t, waE2E.PinInChatMessage_UNPIN_FOR_ALL, msg.GetPinInChatMessage().GetType())
		require.NotNil(t, msg.GetMessageContextInfo().MessageAddOnDurationInSecs)
		assert.Zero(t, msg.GetMessageContextInfo().GetMessageAddOnDurationInSecs())
	})
}

func TestPinMessageUsesStoredTarget(t *testing.T) {
	group := types.NewJID("120363000000000002", types.GroupServer)
	private := types.NewJID("628123456789", types.DefaultUserServer)
	const device = "device-a@s.whatsapp.net"
	const target = "pin-target"
	for _, tc := range []struct {
		name        string
		chat        types.JID
		sender      string
		outgoing    bool
		participant string
		pin         bool
	}{
		{"received group pin", group, "628123456789:3@s.whatsapp.net", false, private.String(), true},
		{"received group unpin with LID", group, "123456789@lid", false, "123456789@lid", false},
		{"own group pin", group, device, true, "", true},
		{"received private unpin", private, private.String(), false, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service, repo, ctx := newMessageActionTestService(t, nil)
			// The same ID in another account and another chat has the opposite direction.
			for _, m := range []domainChatStorage.Message{
				{DeviceID: "device-b@s.whatsapp.net", ChatJID: tc.chat.String(), Sender: private.String(), IsFromMe: !tc.outgoing},
				{DeviceID: device, ChatJID: "120363999999999999@g.us", Sender: private.String(), IsFromMe: !tc.outgoing},
				{DeviceID: device, ChatJID: tc.chat.String(), Sender: tc.sender, IsFromMe: tc.outgoing},
			} {
				m.ID = target
				m.Content = "message to pin"
				m.Timestamp = time.Now()
				require.NoError(t, repo.StoreMessage(&m))
			}
			service.validateJIDFn = func(_ *whatsmeow.Client, phone string) (types.JID, error) {
				return types.ParseJID(phone)
			}
			calls := 0
			service.sendMessageFn = func(_ context.Context, _ *whatsmeow.Client, recipient types.JID, m *waE2E.Message) (whatsmeow.SendResponse, error) {
				calls++
				require.Equal(t, tc.chat, recipient)
				pin := m.GetPinInChatMessage()
				key := pin.GetKey()
				require.Equal(t, target, key.GetID())
				require.Equal(t, tc.chat.String(), key.GetRemoteJID())
				require.Equal(t, tc.outgoing, key.GetFromMe())
				require.Equal(t, tc.participant, key.GetParticipant())
				require.NotNil(t, m.GetMessageContextInfo().MessageAddOnDurationInSecs)
				if tc.pin {
					require.Equal(t, waE2E.PinInChatMessage_PIN_FOR_ALL, pin.GetType())
					require.EqualValues(t, domainMessage.PinDuration7Days, m.GetMessageContextInfo().GetMessageAddOnDurationInSecs())
				} else {
					require.Equal(t, waE2E.PinInChatMessage_UNPIN_FOR_ALL, pin.GetType())
					require.Zero(t, m.GetMessageContextInfo().GetMessageAddOnDurationInSecs())
				}
				return whatsmeow.SendResponse{ID: "pin-action", Timestamp: time.Now()}, nil
			}
			resp, err := service.PinMessage(ctx, domainMessage.PinRequest{Phone: tc.chat.String(), MessageID: target, IsPinned: tc.pin})
			require.NoError(t, err)
			require.Equal(t, 1, calls)
			require.Equal(t, target, resp.MessageID)
			require.Contains(t, resp.Status, "request sent")
		})
	}
}

type failingPinLookup struct {
	domainChatStorage.IChatStorageRepository
}

func (failingPinLookup) GetMessageByIDChatAndDevice(string, string, string) (*domainChatStorage.Message, error) {
	return nil, errors.New("lookup failed")
}

func TestPinMessageRejectsUnresolvedTargetsBeforeSend(t *testing.T) {
	const chat = "120363000000000002@g.us"
	const device = "device-a@s.whatsapp.net"
	for _, tc := range []struct {
		name    string
		row     *domainChatStorage.Message
		repo    domainChatStorage.IChatStorageRepository
		wantErr string
	}{
		{name: "no storage", wantErr: "without chat storage"},
		{name: "storage error", repo: failingPinLookup{}, wantErr: "lookup failed"},
		{name: "wrong device", row: &domainChatStorage.Message{DeviceID: "device-b@s.whatsapp.net", ChatJID: chat, IsFromMe: true}, wantErr: "not found"},
		{name: "wrong chat", row: &domainChatStorage.Message{DeviceID: device, ChatJID: "628555123@s.whatsapp.net", IsFromMe: true}, wantErr: "not found"},
		{name: "missing sender", row: &domainChatStorage.Message{DeviceID: device, ChatJID: chat}, wantErr: "invalid sender"},
		{name: "non-user sender", row: &domainChatStorage.Message{DeviceID: device, ChatJID: chat, Sender: chat}, wantErr: "invalid sender"},
		{name: "malformed sender", row: &domainChatStorage.Message{DeviceID: device, ChatJID: chat, Sender: "unknown"}, wantErr: "invalid sender"},
		{name: "malformed device suffix", row: &domainChatStorage.Message{DeviceID: device, ChatJID: chat, Sender: "628123:abc@s.whatsapp.net"}, wantErr: "invalid sender"},
		{name: "extra domain", row: &domainChatStorage.Message{DeviceID: device, ChatJID: chat, Sender: "628123@lid@unknown"}, wantErr: "invalid sender"},
		{name: "own LID on incoming row", row: &domainChatStorage.Message{DeviceID: device, ChatJID: chat, Sender: "12345@lid"}, wantErr: "conflicts with stored message direction"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service, repo, ctx := newMessageActionTestService(t, nil)
			whatsapp.ClientFromContext(ctx).Store.LID = types.NewJID("12345", types.HiddenUserServer)
			if tc.row == nil {
				service.chatStorageRepo = tc.repo
			} else {
				tc.row.ID = "target"
				tc.row.Content = "message to pin"
				tc.row.Timestamp = time.Now()
				require.NoError(t, repo.StoreMessage(tc.row))
			}
			service.validateJIDFn = func(_ *whatsmeow.Client, phone string) (types.JID, error) {
				return types.ParseJID(phone)
			}
			service.sendMessageFn = func(context.Context, *whatsmeow.Client, types.JID, *waE2E.Message) (whatsmeow.SendResponse, error) {
				t.Fatal("sent an action for an unresolved target")
				return whatsmeow.SendResponse{}, nil
			}
			for _, pin := range []bool{true, false} {
				resp, err := service.PinMessage(ctx, domainMessage.PinRequest{Phone: chat, MessageID: "target", IsPinned: pin})
				require.ErrorContains(t, err, tc.wantErr)
				require.Empty(t, resp)
			}
		})
	}
}

func TestPinMessageReportsSendFailure(t *testing.T) {
	sendErr := errors.New("request rejected")
	service, _, ctx := newMessageActionTestService(t, sendErr)
	resp, err := service.PinMessage(ctx, domainMessage.PinRequest{Phone: "628123456789@s.whatsapp.net", MessageID: "message-1", IsPinned: true})
	require.ErrorIs(t, err, sendErr)
	require.Empty(t, resp)
}
