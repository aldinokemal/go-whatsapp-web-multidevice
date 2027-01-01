package usecase

import (
	"context"
	"errors"
	"testing"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	domainMessage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/message"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
)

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
		duration    *uint32
		wantSeconds uint32
	}{
		{"received group pin", group, "628123456789:3@s.whatsapp.net", false, private.String(), true, new(domainMessage.PinDuration24Hours), 86400},
		{"received group unpin with LID", group, "123456789@lid", false, "123456789@lid", false, new(domainMessage.PinDuration24Hours), 0},
		{"own group pin", group, device, true, "", true, nil, 604800},
		{"received private unpin", private, private.String(), false, "", false, nil, 0},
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
			start := time.Now().UnixMilli()
			service.sendMessageFn = func(_ context.Context, _ *whatsmeow.Client, recipient types.JID, m *waE2E.Message, _ ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
				calls++
				require.Equal(t, tc.chat, recipient)
				pin := m.GetPinInChatMessage()
				require.GreaterOrEqual(t, pin.GetSenderTimestampMS(), start)
				require.LessOrEqual(t, pin.GetSenderTimestampMS(), time.Now().UnixMilli())
				key := pin.GetKey()
				require.Equal(t, target, key.GetID())
				require.Equal(t, tc.chat.String(), key.GetRemoteJID())
				require.Equal(t, tc.outgoing, key.GetFromMe())
				require.Equal(t, tc.participant, key.GetParticipant())
				require.NotNil(t, m.GetMessageContextInfo().MessageAddOnDurationInSecs)
				require.Equal(t, tc.wantSeconds, m.GetMessageContextInfo().GetMessageAddOnDurationInSecs())
				if tc.pin {
					require.Equal(t, waE2E.PinInChatMessage_PIN_FOR_ALL, pin.GetType())
				} else {
					require.Equal(t, waE2E.PinInChatMessage_UNPIN_FOR_ALL, pin.GetType())
				}
				return whatsmeow.SendResponse{ID: "pin-action", Timestamp: time.Now()}, nil
			}
			resp, err := service.PinMessage(ctx, domainMessage.PinRequest{Phone: tc.chat.String(), MessageID: target, IsPinned: tc.pin, Duration: tc.duration})
			require.NoError(t, err)
			require.Equal(t, 1, calls)
			require.Equal(t, target, resp.MessageID)
			require.Contains(t, resp.Status, "request sent")
		})
	}
}

func TestPinMessageAfterLIDResolvesToPhone(t *testing.T) {
	const lid = "111@lid"
	phone := types.NewJID("628123", types.DefaultUserServer)
	service, repo, ctx := newMessageActionTestService(t, nil)
	client := whatsapp.ClientFromContext(ctx)
	client.Store.LIDs = callLogsLIDs{}
	service.validateJIDFn = func(_ *whatsmeow.Client, requested string) (types.JID, error) {
		return utils.ResolveLIDToPhone(ctx, utils.FormatJID(requested), client), nil
	}
	storeTarget := func(chat, id string, fromMe bool) {
		t.Helper()
		require.NoError(t, repo.StoreMessage(&domainChatStorage.Message{
			ID: id, ChatJID: chat, DeviceID: "device-a@s.whatsapp.net",
			Sender: chat, Content: "stored message", IsFromMe: fromMe, Timestamp: time.Now(),
		}))
	}
	var key *waCommon.MessageKey
	service.sendMessageFn = func(_ context.Context, _ *whatsmeow.Client, to types.JID, msg *waE2E.Message, _ ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		require.Equal(t, phone, to)
		key = msg.GetPinInChatMessage().GetKey()
		return whatsmeow.SendResponse{}, nil
	}
	checkTarget := func(requested, id, chat string, fromMe bool) {
		t.Helper()
		for _, pin := range []bool{true, false} {
			key = nil
			_, err := service.PinMessage(ctx, domainMessage.PinRequest{Phone: requested, MessageID: id, IsPinned: pin})
			require.NoError(t, err)
			require.Equal(t, chat, key.GetRemoteJID())
			require.Equal(t, fromMe, key.GetFromMe())
		}
	}

	storeTarget(lid, "target", false)
	checkTarget(phone.User, "target", lid, false)
	storeTarget(phone.String(), "later", true)
	checkTarget(lid, "later", phone.String(), true)
	storeTarget(phone.String(), "target", true)
	checkTarget(lid, "target", lid, false)
	checkTarget(phone.User, "target", phone.String(), true)
}

type failingPinLookup struct {
	messageStore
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
		repo    messageStore
		wantErr string
	}{
		{name: "no storage", wantErr: "without chat storage"},
		{name: "storage error", repo: failingPinLookup{newScopeFixture(t).repo}, wantErr: "lookup failed"},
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
			service.sendMessageFn = func(context.Context, *whatsmeow.Client, types.JID, *waE2E.Message, ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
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
