package usecase

import (
	"context"
	"errors"
	"testing"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	domainSend "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/validations"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

func quoting() *waE2E.ContextInfo {
	return &waE2E.ContextInfo{StanzaID: proto.String("3EB0ABC"), Participant: proto.String("5531932902300@s.whatsapp.net")}
}

func TestBuildInteractiveReplyList(t *testing.T) {
	msg := buildInteractiveReply(domainSend.InteractiveReplyRequest{Kind: "list", SelectedID: "2", Title: "💼 Comercial/Vendas", Description: "Propostas"}, quoting())

	reply := msg.GetListResponseMessage()
	require.NotNil(t, reply)
	require.Equal(t, "💼 Comercial/Vendas", reply.GetTitle())
	require.Equal(t, "Propostas", reply.GetDescription())
	require.Equal(t, waE2E.ListResponseMessage_SINGLE_SELECT, reply.GetListType())
	require.Equal(t, "2", reply.GetSingleSelectReply().GetSelectedRowID())
	require.Equal(t, "3EB0ABC", reply.GetContextInfo().GetStanzaID())
}

func TestBuildInteractiveReplyButtons(t *testing.T) {
	msg := buildInteractiveReply(domainSend.InteractiveReplyRequest{Kind: "buttons", SelectedID: "yes", Title: "Sim"}, quoting())

	reply := msg.GetButtonsResponseMessage()
	require.NotNil(t, reply)
	require.Equal(t, "yes", reply.GetSelectedButtonID())
	require.Equal(t, "Sim", reply.GetSelectedDisplayText())
	require.Equal(t, waE2E.ButtonsResponseMessage_DISPLAY_TEXT, reply.GetType())
	require.Equal(t, "3EB0ABC", reply.GetContextInfo().GetStanzaID())
}

func TestBuildInteractiveReplyTemplate(t *testing.T) {
	index := uint32(2)
	msg := buildInteractiveReply(domainSend.InteractiveReplyRequest{Kind: "template", SelectedID: "track", Title: "Rastrear", Index: &index}, quoting())

	reply := msg.GetTemplateButtonReplyMessage()
	require.NotNil(t, reply)
	require.Equal(t, "track", reply.GetSelectedID())
	require.Equal(t, "Rastrear", reply.GetSelectedDisplayText())
	require.Equal(t, uint32(2), reply.GetSelectedIndex())
}

func TestBuildInteractiveReplyNativeFlow(t *testing.T) {
	msg := buildInteractiveReply(domainSend.InteractiveReplyRequest{Kind: "native_flow", Name: "quick_reply", Title: "Confirmar", ParamsJSON: `{"id":"yes"}`}, quoting())

	reply := msg.GetInteractiveResponseMessage()
	require.NotNil(t, reply)
	require.Equal(t, "Confirmar", reply.GetBody().GetText())
	require.Equal(t, "quick_reply", reply.GetNativeFlowResponseMessage().GetName())
	require.JSONEq(t, `{"id":"yes"}`, reply.GetNativeFlowResponseMessage().GetParamsJSON())
	require.Equal(t, int32(3), reply.GetNativeFlowResponseMessage().GetVersion())
	require.Equal(t, "3EB0ABC", reply.GetContextInfo().GetStanzaID())
}

func TestInteractiveReplyUsesChatTimerAndReplaysWithoutQuote(t *testing.T) {
	f := newScopeFixture(t)
	f.storeChat(t, scopeDeviceA, 86400)
	f.storeChat(t, scopeDeviceB, 3600)
	f.storeMessage(t, domainChatStorage.Message{ID: "menu", DeviceID: scopeDeviceA, Sender: scopeMember.String(), Content: "Choose"})
	service := NewSendService(f.repo)
	t.Cleanup(service.Wait)
	service.validateRecipient = func(*whatsmeow.Client, string) (types.JID, error) { return scopeGroup, nil }
	var sent []*waE2E.Message
	service.sendMessage = func(_ *whatsmeow.Client, _ context.Context, _ types.JID, msg *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		sent = append(sent, msg)
		return whatsmeow.SendResponse{ID: extra[0].ID, Timestamp: time.Now().UTC()}, nil
	}
	req := domainSend.InteractiveReplyRequest{Phone: scopeGroup.String(), ReplyMessageID: "menu", Kind: "button", SelectedID: "yes", Title: "Yes"}
	_, err := service.SendInteractiveReply(scopeContext(scopeDeviceB), req)
	require.ErrorContains(t, err, "not found")
	require.Empty(t, sent)

	ctx := whatsapp.ContextWithIdempotencyKey(scopeContext(scopeDeviceA), t.Name())
	first, err := service.SendInteractiveReply(ctx, req)
	require.NoError(t, err)
	t.Cleanup(func() {
		sendIdempotency.mu.Lock()
		delete(sendIdempotency.sent, scopeDeviceA+"/"+first.MessageID)
		sendIdempotency.mu.Unlock()
	})
	service.Wait()
	require.Len(t, sent, 1)
	quote := sent[0].GetButtonsResponseMessage().GetContextInfo()
	require.Equal(t, "menu", quote.GetStanzaID())
	require.Equal(t, uint32(86400), quote.GetExpiration())

	require.NoError(t, f.repo.DeleteMessageByDevice(scopeDeviceA, "menu", scopeGroup.String()))
	_, err = service.SendInteractiveReply(scopeContext(scopeDeviceA), req)
	require.ErrorContains(t, err, "not found")
	replay, err := service.SendInteractiveReply(ctx, req)
	require.NoError(t, err)
	require.Equal(t, first, replay)
	require.Len(t, sent, 1)
}

func TestInteractiveReplyLooksUpTheMenuInItsChat(t *testing.T) {
	f := newScopeFixture(t)
	ctx := scopeContext(scopeDeviceA)
	service := NewSendService(f.repo)
	for _, chat := range []types.JID{scopeGroup, scopeMember} {
		storeChatWithTimer(t, f, chat, 0)
		require.NoError(t, f.repo.StoreMessage(&domainChatStorage.Message{
			ID: "menu", DeviceID: scopeDeviceA, ChatJID: chat.String(), Sender: scopeMember.String(),
			Content: chat.String(), Timestamp: time.Now(),
		}))
	}
	for _, chat := range []types.JID{scopeGroup, scopeMember} {
		info, err := service.interactiveReplyContext(ctx, domainSend.InteractiveReplyRequest{Phone: chat.String(), ReplyMessageID: "menu"}, chat)
		require.NoError(t, err)
		require.Equal(t, chat.String(), info.GetQuotedMessage().GetConversation())
	}
	_, err := service.interactiveReplyContext(ctx, domainSend.InteractiveReplyRequest{ReplyMessageID: "menu"}, types.NewJID("12345", types.DefaultUserServer))
	var invalid pkgError.ValidationError
	require.ErrorAs(t, err, &invalid)
}

func TestInteractiveReplyUsesKnownChatTimerAcrossAliases(t *testing.T) {
	f := newScopeFixture(t)
	ctx := scopeContext(scopeDeviceA)
	lid := types.NewJID("111", types.HiddenUserServer)
	whatsapp.ClientFromContext(ctx).Store.LIDs = mappedLIDs{pairs: map[types.JID]types.JID{scopeMember: lid}}
	storeTimedChat(t, f, lid)
	// A send creates the phone row before its timer is known.
	require.NoError(t, f.repo.StoreChat(&domainChatStorage.Chat{DeviceID: scopeDeviceA, JID: scopeMember.String(), Name: "Ana", TimerPending: true}))
	require.NoError(t, f.repo.StoreMessage(&domainChatStorage.Message{
		ID: "menu", DeviceID: scopeDeviceA, ChatJID: lid.String(), Sender: lid.String(),
		Content: "Choose", Timestamp: time.Now(),
	}))
	service := NewSendService(f.repo)
	req := domainSend.InteractiveReplyRequest{Phone: scopeMember.String(), ReplyMessageID: "menu"}
	_, err := service.interactiveReplyContext(scopeContext(scopeDeviceA), req, scopeMember)
	require.ErrorContains(t, err, "not found")
	check := func(want uint32) {
		t.Helper()
		info, err := service.interactiveReplyContext(ctx, req, scopeMember)
		require.NoError(t, err)
		require.Equal(t, "Choose", info.GetQuotedMessage().GetConversation())
		require.Equal(t, want, info.GetExpiration())
	}
	check(86400)
	storeChatWithTimer(t, f, lid, 0)
	storeChatWithTimer(t, f, scopeMember, 3600)
	check(3600)
	storeTimedChat(t, f, lid)
	storeChatWithTimer(t, f, scopeMember, 0)
	check(0)
	req.Phone = lid.String()
	check(0) // A known phone setting wins even for an explicit LID.

	// The requested LID still selects its own menu when a duplicate exists.
	// The timer, however, follows incoming changes on the resolved phone.
	require.NoError(t, f.repo.StoreMessage(&domainChatStorage.Message{
		ID: "menu", DeviceID: scopeDeviceA, ChatJID: scopeMember.String(), Sender: scopeMember.String(),
		Content: "Phone copy", Timestamp: time.Now(),
	}))
	storeChatWithTimer(t, f, scopeMember, 7*86400)
	check(7 * 86400)
	require.NoError(t, f.repo.DeleteMessageByDevice(scopeDeviceA, "menu", scopeMember.String()))

	// The direct LID is sufficient when the reverse lookup is unavailable.
	direct := scopeContext(scopeDeviceA)
	whatsapp.ClientFromContext(direct).Store.LIDs = mappedLIDs{err: errors.New("mapping unavailable")}
	info, err := service.interactiveReplyContext(direct, req, lid)
	require.NoError(t, err)
	require.Equal(t, uint32(86400), info.GetExpiration())
	_, err = service.interactiveReplyContext(direct, req, scopeMember)
	require.ErrorContains(t, err, "mapping unavailable")

	// Acknowledged timer changes apply to both existing copies in either direction.
	require.NoError(t, f.repo.UpdateChatTimer(scopeDeviceA, lid.String(), scopeMember.String(), 3600))
	req.Phone = scopeMember.String()
	check(3600)
	require.NoError(t, f.repo.UpdateChatTimer(scopeDeviceA, scopeMember.String(), lid.String(), 0))
	req.Phone = lid.String()
	check(0)

	// A reassigned LID must never supply a quote for the original recipient.
	other := types.NewJID("628555555555", types.DefaultUserServer)
	whatsapp.ClientFromContext(ctx).Store.LIDs = mappedLIDs{pairs: map[types.JID]types.JID{other: lid}}
	_, err = service.interactiveReplyContext(ctx, req, scopeMember)
	require.ErrorContains(t, err, "no longer matches")
}

type failedMenuStore struct{ sendStore }

func (failedMenuStore) GetMessageByIDChatAndDevice(string, string, string) (*domainChatStorage.Message, error) {
	return nil, errors.New("database is locked")
}

func TestInteractiveReplyContextStorageFailureIsNotAValidationError(t *testing.T) {
	service := serviceSend{chatStorageRepo: failedMenuStore{}}
	_, err := service.interactiveReplyContext(scopeContext(scopeDeviceA), domainSend.InteractiveReplyRequest{ReplyMessageID: "menu"}, scopeMember)
	require.ErrorContains(t, err, "database is locked")
}

func outgoingParams(t *testing.T, req domainSend.InteractiveReplyRequest) string {
	t.Helper()
	require.NoError(t, validations.ValidateInteractiveReply(context.Background(), &req))
	msg := buildInteractiveReply(req, quoting())
	return msg.GetInteractiveResponseMessage().GetNativeFlowResponseMessage().GetParamsJSON()
}

func TestNativeFlowEmptyParamsObjectKeepsTheSelectedID(t *testing.T) {
	for _, name := range []string{"quick_reply", "single_select"} {
		t.Run(name, func(t *testing.T) {
			req := domainSend.InteractiveReplyRequest{
				Phone: "5531932902300", ReplyMessageID: "LIST1", Kind: "native_flow",
				Name: name, Title: "Sim", SelectedID: " yes ", ParamsJSON: "{}",
			}
			require.JSONEq(t, `{"id":" yes "}`, outgoingParams(t, req))
		})
	}
}

func TestNativeFlowEmptyParamsWithoutSelectedIDIsRejected(t *testing.T) {
	for _, name := range []string{"quick_reply", "single_select"} {
		for _, params := range []string{"{}", `{"id":""}`, `{"id":"  "}`, ""} {
			t.Run(name+"/"+params, func(t *testing.T) {
				req := domainSend.InteractiveReplyRequest{
					Phone: "5531932902300", ReplyMessageID: "LIST1", Kind: "native_flow",
					Name: name, Title: "Sim", ParamsJSON: params,
				}
				require.Error(t, validations.ValidateInteractiveReply(context.Background(), &req))
			})
		}
	}
}

func TestNativeFlowParamsIDWinsAndOtherFieldsAreKept(t *testing.T) {
	req := domainSend.InteractiveReplyRequest{
		Phone: "5531932902300", ReplyMessageID: "LIST1", Kind: "native_flow",
		Name: "single_select", Title: "Dois", SelectedID: "ignored",
		ParamsJSON: `{"id":"row-2","description":"Segunda opção","n":1.50}`,
	}
	require.JSONEq(t, `{"id":"row-2","description":"Segunda opção","n":1.50}`, outgoingParams(t, req))
}

func TestOtherNativeFlowsSendTheirParamsUnchanged(t *testing.T) {
	req := domainSend.InteractiveReplyRequest{
		Phone: "5531932902300", ReplyMessageID: "LIST1", Kind: "native_flow",
		Name: "payment_info", Title: "Pix", ParamsJSON: `{"reference_id":"r1"}`,
	}
	require.Equal(t, `{"reference_id":"r1"}`, outgoingParams(t, req))
}

func TestTemplateReplyKeepsAZeroIndex(t *testing.T) {
	zero := uint32(0)
	msg := buildInteractiveReply(domainSend.InteractiveReplyRequest{Kind: "template", SelectedID: "a", Title: "A", Index: &zero}, quoting())
	require.NotNil(t, msg.GetTemplateButtonReplyMessage().SelectedIndex)
	require.Equal(t, uint32(0), msg.GetTemplateButtonReplyMessage().GetSelectedIndex())

	msg = buildInteractiveReply(domainSend.InteractiveReplyRequest{Kind: "template", SelectedID: "a", Title: "A"}, quoting())
	require.Nil(t, msg.GetTemplateButtonReplyMessage().SelectedIndex)
}
