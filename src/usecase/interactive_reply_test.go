package usecase

import (
	"context"
	"errors"
	"testing"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	domainSend "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/validations"
	"github.com/stretchr/testify/require"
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
	msg := buildInteractiveReply(domainSend.InteractiveReplyRequest{Kind: "native_flow", Name: "quick_reply", Title: "Confirmar"}, quoting())

	reply := msg.GetInteractiveResponseMessage()
	require.NotNil(t, reply)
	require.Equal(t, "Confirmar", reply.GetBody().GetText())
	require.Equal(t, "quick_reply", reply.GetNativeFlowResponseMessage().GetName())
	require.Equal(t, "{}", reply.GetNativeFlowResponseMessage().GetParamsJSON())
	require.Equal(t, int32(3), reply.GetNativeFlowResponseMessage().GetVersion())
	require.Equal(t, "3EB0ABC", reply.GetContextInfo().GetStanzaID())
}

func TestNativeFlowQuickReplyParamsComeFromSelectedID(t *testing.T) {
	msg := buildInteractiveReply(domainSend.InteractiveReplyRequest{Kind: "native_flow", Name: "quick_reply", Title: "Sim", SelectedID: "yes"}, quoting())

	require.JSONEq(t, `{"id":"yes"}`, msg.GetInteractiveResponseMessage().GetNativeFlowResponseMessage().GetParamsJSON())
}

func TestInteractiveReplyContextQuotesAMessageOfTheSameChat(t *testing.T) {
	chat := types.NewJID("5531932902300", types.DefaultUserServer)
	repo := &replyMessageRepo{message: &domainChatStorage.Message{ChatJID: chat.String(), Sender: chat.String(), Content: "Escolha o setor"}}
	service := serviceSend{chatStorageRepo: repo}
	ctx := whatsapp.ContextWithDevice(context.Background(), whatsapp.NewDeviceInstance("5531953492354@s.whatsapp.net", nil, nil))

	got, err := service.interactiveReplyContext(ctx, "LIST1", chat)

	require.NoError(t, err)
	require.Equal(t, "LIST1", got.GetStanzaID())
	require.Equal(t, "Escolha o setor", got.GetQuotedMessage().GetConversation())
	require.Equal(t, "5531953492354@s.whatsapp.net", repo.gotDeviceID)
}

func TestInteractiveReplyContextRefusesAMessageOfAnotherChat(t *testing.T) {
	other := types.NewJID("5531900000000", types.DefaultUserServer)
	to := types.NewJID("5531932902300", types.DefaultUserServer)
	service := serviceSend{chatStorageRepo: &replyMessageRepo{message: &domainChatStorage.Message{ChatJID: other.String(), Content: "private"}}}

	got, err := service.interactiveReplyContext(context.Background(), "LIST1", to)

	require.Nil(t, got)
	require.ErrorContains(t, err, "another chat")
}

func TestInteractiveReplyContextUnknownOrOtherDeviceIDIsAValidationError(t *testing.T) {
	// The lookup is device-scoped: an ID stored only for another device comes back as nil.
	service := serviceSend{chatStorageRepo: &replyMessageRepo{message: nil}}

	_, err := service.interactiveReplyContext(context.Background(), "LIST1", types.NewJID("5531932902300", types.DefaultUserServer))

	var validation pkgError.ValidationError
	require.ErrorAs(t, err, &validation)
	require.ErrorContains(t, err, "not found")
}

func TestInteractiveReplyContextStorageFailureIsNotAValidationError(t *testing.T) {
	service := serviceSend{chatStorageRepo: &replyMessageRepo{err: errors.New("database is locked")}}

	_, err := service.interactiveReplyContext(context.Background(), "LIST1", types.NewJID("5531932902300", types.DefaultUserServer))

	var validation pkgError.ValidationError
	require.Error(t, err)
	require.False(t, errors.As(err, &validation))
	require.ErrorContains(t, err, "database is locked")
}

func outgoingParams(t *testing.T, req domainSend.InteractiveReplyRequest) string {
	t.Helper()
	require.NoError(t, validations.ValidateInteractiveReply(context.Background(), req))
	msg := buildInteractiveReply(req, quoting())
	return msg.GetInteractiveResponseMessage().GetNativeFlowResponseMessage().GetParamsJSON()
}

func TestNativeFlowEmptyParamsObjectKeepsTheSelectedID(t *testing.T) {
	for _, name := range []string{"quick_reply", "single_select"} {
		t.Run(name, func(t *testing.T) {
			req := domainSend.InteractiveReplyRequest{
				Phone: "5531932902300", ReplyMessageID: "LIST1", Kind: "native_flow",
				Name: name, Title: "Sim", SelectedID: "yes", ParamsJSON: "{}",
			}
			require.JSONEq(t, `{"id":"yes"}`, outgoingParams(t, req))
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
				require.Error(t, validations.ValidateInteractiveReply(context.Background(), req))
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
