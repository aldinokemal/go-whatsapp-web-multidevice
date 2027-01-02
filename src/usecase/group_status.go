package usecase

import (
	"crypto/rand"

	domainSend "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"go.mau.fi/whatsmeow"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
)

// groupStatusExtra marks a stanza as part of the group's status feed. WhatsApp
// acknowledges a revoke without the marker, but leaves the status up.
func groupStatusExtra() whatsmeow.SendRequestExtra {
	return whatsmeow.SendRequestExtra{AdditionalNodes: &[]waBinary.Node{{
		Tag: "meta", Attrs: waBinary.Attrs{"is_group_status": "true", "origin": "group_status"},
	}}}
}

// asGroupStatus turns a text, image or video message into a status of the group
// it is sent to. The status lives for 24 hours, so the chat timer is dropped.
//
// shortcut: whatsmeow does not look inside the wrapper. It sends media as
// type="text", which phones display correctly, but a retry receipt loses the
// marker. Revisit once the pinned whatsmeow unwraps GroupStatusMessageV2.
func asGroupStatus(msg *waE2E.Message) (*waE2E.Message, whatsmeow.SendRequestExtra) {
	source := waE2E.ContextInfo_TEXT
	switch {
	case msg.GetImageMessage() != nil:
		source = waE2E.ContextInfo_IMAGE
	case msg.GetVideoMessage().GetGifPlayback():
		source = waE2E.ContextInfo_GIF
	case msg.GetVideoMessage() != nil:
		source = waE2E.ContextInfo_VIDEO
	}
	info := utils.ExtractContextInfo(msg)
	info.IsGroupStatus, info.StatusSourceType, info.Expiration = new(true), source.Enum(), nil

	secret := make([]byte, 32)
	rand.Read(secret)
	extra := groupStatusExtra()
	// In an admins-only group WhatsApp accepts a member's status and delivers it to nobody.
	extra.CheckPermissions = true
	return &waE2E.Message{
		GroupStatusMessageV2: &waE2E.FutureProofMessage{Message: msg},
		MessageContextInfo:   &waE2E.MessageContextInfo{MessageSecret: secret},
	}, extra
}

// unstoredGroupStatus answers for a status that WhatsApp accepted but GOWA could
// not store yet. A send error would make a schedule post it again.
func unstoredGroupStatus(ts whatsmeow.SendResponse, recipient types.JID) domainSend.GenericResponse {
	return domainSend.GenericResponse{MessageID: ts.ID, RecipientJID: recipient.String(),
		Status: "Group status posted, but local storage failed. Set as_group_status to revoke it."}
}
