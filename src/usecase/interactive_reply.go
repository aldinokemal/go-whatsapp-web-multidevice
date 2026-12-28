package usecase

import (
	"context"
	"fmt"

	domainSend "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/validations"
	"go.mau.fi/whatsmeow"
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
			SelectedIndex:       req.Index,
			ContextInfo:         contextInfo,
		}
		return &waE2E.Message{TemplateButtonReplyMessage: reply}
	default: // native_flow
		return &waE2E.Message{InteractiveResponseMessage: &waE2E.InteractiveResponseMessage{
			Body: &waE2E.InteractiveResponseMessage_Body{
				Text:   proto.String(req.Title),
				Format: waE2E.InteractiveResponseMessage_Body_DEFAULT.Enum(),
			},
			InteractiveResponseMessage: &waE2E.InteractiveResponseMessage_NativeFlowResponseMessage_{
				NativeFlowResponseMessage: &waE2E.InteractiveResponseMessage_NativeFlowResponseMessage{
					Name:       proto.String(req.Name),
					ParamsJSON: proto.String(req.ParamsJSON),
					Version:    proto.Int32(3),
				},
			},
			ContextInfo: contextInfo,
		}}
	}
}

// SendInteractiveReply submits a selection for a stored message in the same chat.
func (service *serviceSend) SendInteractiveReply(ctx context.Context, req domainSend.InteractiveReplyRequest) (response domainSend.GenericResponse, err error) {
	if err = validations.ValidateInteractiveReply(ctx, &req); err != nil {
		return response, err
	}
	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return response, pkgError.ErrWaCLI
	}
	to, err := service.resolveRecipient(ctx, client, req.Phone)
	if err != nil {
		return response, err
	}
	if to.Server != types.DefaultUserServer && to.Server != types.HiddenUserServer && to.Server != types.GroupServer {
		return response, pkgError.ValidationError("interactive replies require a user or group recipient")
	}
	receipt := func(ts whatsmeow.SendResponse) domainSend.GenericResponse {
		return domainSend.GenericResponse{
			MessageID: ts.ID,
			Status:    fmt.Sprintf("Experimental interactive %s reply accepted for %s at %s. Recipient handling is unverified.", req.Kind, req.Phone, ts.Timestamp.String()),
		}
	}
	if prior, err := service.completedSend(ctx, client, to); err != nil {
		return response, err
	} else if prior != nil {
		return receipt(prior.resp), nil
	}
	info, err := service.interactiveReplyContext(ctx, req.ReplyMessageID, to)
	if err != nil {
		return response, err
	}
	if expiration := service.getDefaultEphemeralExpiration(ctx, chatKeys(req.Phone, to)...); expiration != 0 {
		info.Expiration = proto.Uint32(expiration)
	}
	ts, err := service.wrapSendMessage(ctx, client, to, buildInteractiveReply(req, info), req.Title)
	if err != nil {
		return response, err
	}
	return receipt(ts), nil
}

// A selection must quote its menu. Ordinary replies can omit a missing quote.
func (service *serviceSend) interactiveReplyContext(ctx context.Context, replyID string, to types.JID) (*waE2E.ContextInfo, error) {
	message, err := service.chatStorageRepo.GetMessageByIDAndDevice(storageDeviceID(ctx), replyID)
	if err != nil {
		return nil, fmt.Errorf("looking up reply_message_id %s: %w", replyID, err)
	}
	if message == nil {
		return nil, pkgError.ValidationError("reply_message_id not found for this device")
	}
	if !whatsapp.ChatwootSameChat(ctx, to.String(), message.ChatJID) {
		return nil, pkgError.ValidationError("reply_message_id belongs to another chat")
	}
	return &waE2E.ContextInfo{
		StanzaID:      proto.String(replyID),
		Participant:   proto.String(normalizeStoredSender(ctx, message.Sender)),
		QuotedMessage: &waE2E.Message{Conversation: proto.String(message.Content)},
	}, nil
}
