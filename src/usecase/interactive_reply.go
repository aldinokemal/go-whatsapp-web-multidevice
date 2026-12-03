package usecase

import (
	"context"
	"encoding/json"
	"fmt"

	domainSend "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/validations"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

// buildInteractiveReply maps a reply request to the response message a WhatsApp client sends
// when the user taps a list row or a button (waE2E ListResponseMessage, ButtonsResponseMessage,
// TemplateButtonReplyMessage or InteractiveResponseMessage). contextInfo quotes the answered
// message; bots read the selected id from the response, not from text.
func buildInteractiveReply(req domainSend.InteractiveReplyRequest, contextInfo *waE2E.ContextInfo) *waE2E.Message {
	switch req.Kind {
	case "list":
		reply := &waE2E.ListResponseMessage{
			Title:             proto.String(req.Title),
			ListType:          waE2E.ListResponseMessage_SINGLE_SELECT.Enum(),
			SingleSelectReply: &waE2E.ListResponseMessage_SingleSelectReply{SelectedRowID: proto.String(req.SelectedID)},
			ContextInfo:       contextInfo,
		}
		if req.Description != "" {
			reply.Description = proto.String(req.Description)
		}
		return &waE2E.Message{ListResponseMessage: reply}
	case "buttons":
		return &waE2E.Message{ButtonsResponseMessage: &waE2E.ButtonsResponseMessage{
			SelectedButtonID: proto.String(req.SelectedID),
			Response:         &waE2E.ButtonsResponseMessage_SelectedDisplayText{SelectedDisplayText: req.Title},
			Type:             waE2E.ButtonsResponseMessage_DISPLAY_TEXT.Enum(),
			ContextInfo:      contextInfo,
		}}
	case "template":
		reply := &waE2E.TemplateButtonReplyMessage{
			SelectedID:          proto.String(req.SelectedID),
			SelectedDisplayText: proto.String(req.Title),
			ContextInfo:         contextInfo,
		}
		if req.Index != nil {
			reply.SelectedIndex = proto.Uint32(*req.Index)
		}
		return &waE2E.Message{TemplateButtonReplyMessage: reply}
	default: // native_flow
		params := nativeFlowReplyParams(req)
		return &waE2E.Message{InteractiveResponseMessage: &waE2E.InteractiveResponseMessage{
			Body: &waE2E.InteractiveResponseMessage_Body{
				Text:   proto.String(req.Title),
				Format: waE2E.InteractiveResponseMessage_Body_DEFAULT.Enum(),
			},
			InteractiveResponseMessage: &waE2E.InteractiveResponseMessage_NativeFlowResponseMessage_{
				NativeFlowResponseMessage: &waE2E.InteractiveResponseMessage_NativeFlowResponseMessage{
					Name:       proto.String(req.Name),
					ParamsJSON: proto.String(params),
					Version:    proto.Int32(3),
				},
			},
			ContextInfo: contextInfo,
		}}
	}
}

// SendInteractiveReply answers a received list, buttons, template or native-flow message as if
// the option had been tapped on the phone. The answered message must be in this device's chat
// storage (it is quoted, like any reply).
func (service serviceSend) SendInteractiveReply(ctx context.Context, req domainSend.InteractiveReplyRequest) (response domainSend.GenericResponse, err error) {
	req.Kind = validations.NormalizeInteractiveReplyKind(req.Kind)
	if err = validations.ValidateInteractiveReply(ctx, req); err != nil {
		return response, err
	}
	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return response, pkgError.ErrWaCLI
	}
	to, err := utils.ValidateJidWithLogin(client, req.Phone)
	if err != nil {
		return response, err
	}
	if to.Server != types.DefaultUserServer && to.Server != types.HiddenUserServer && to.Server != types.GroupServer {
		return response, pkgError.ValidationError("interactive replies require a user or group recipient")
	}
	contextInfo, err := service.interactiveReplyContext(ctx, req.ReplyMessageID, to)
	if err != nil {
		return response, err
	}
	ts, err := service.wrapSendMessage(ctx, client, to, buildInteractiveReply(req, contextInfo), req.Title)
	if err != nil {
		return response, err
	}
	response.MessageID = ts.ID
	response.Status = fmt.Sprintf("Interactive %s reply sent to %s (server timestamp: %s)", req.Kind, req.Phone, ts.Timestamp.String())
	return response, nil
}

// interactiveReplyContext quotes the answered message. Unlike mergeReplyContext (which drops
// the quote on any problem), a reply to a menu is meaningless without it, so every problem is
// an error: a storage failure stays a server error, an unknown ID (or one stored for another
// device) is a validation error, and a message from another chat is refused so its content is
// never quoted to a different recipient.
func (service serviceSend) interactiveReplyContext(ctx context.Context, replyID string, to types.JID) (*waE2E.ContextInfo, error) {
	message, err := service.chatStorageRepo.GetMessageByIDAndDevice(deviceIDFromContext(ctx), replyID)
	if err != nil {
		return nil, fmt.Errorf("looking up reply_message_id %s: %w", replyID, err)
	}
	if message == nil {
		return nil, pkgError.ValidationError("reply_message_id not found for this device")
	}
	// WithChatwootQuote(ctx, "") makes ReplyChatAllowed require the same chat (an @lid side is
	// resolved to its phone JID), which is exactly the rule here.
	if !whatsapp.ReplyChatAllowed(whatsapp.WithChatwootQuote(ctx, ""), to.String(), message.ChatJID) {
		return nil, pkgError.ValidationError("reply_message_id belongs to another chat")
	}
	return &waE2E.ContextInfo{
		StanzaID:      proto.String(replyID),
		Participant:   proto.String(normalizeStoredSender(ctx, message.Sender)),
		QuotedMessage: &waE2E.Message{Conversation: proto.String(message.Content)},
	}, nil
}

// nativeFlowReplyParams is the response's paramsJSON. A quick_reply or single_select response
// carries the chosen option as {"id": ...}; when the caller only sent selected_id, it is built
// from it so the bot still gets the option it reads.
func nativeFlowReplyParams(req domainSend.InteractiveReplyRequest) string {
	if req.ParamsJSON != "" {
		return req.ParamsJSON
	}
	if req.SelectedID != "" {
		encoded, _ := json.Marshal(map[string]string{"id": req.SelectedID})
		return string(encoded)
	}
	return "{}"
}
