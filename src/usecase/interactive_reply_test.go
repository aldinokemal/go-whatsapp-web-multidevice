package usecase

import (
	"testing"

	domainSend "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow/proto/waE2E"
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
