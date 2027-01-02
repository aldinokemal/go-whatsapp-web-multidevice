package utils

import (
	"encoding/json"
	"strings"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types/events"
)

// MessageAssociation is the persisted and webhook form of a message's link to
// the message it belongs to (an album item, a motion photo's clip, an HD copy).
type MessageAssociation struct {
	Type     string `json:"type"`
	ParentID string `json:"parent_id"`
}

type contextMetadata struct {
	RepliedToID     string              `json:"replied_to_id,omitempty"`
	RepliedToSender string              `json:"replied_to_sender,omitempty"`
	IsGroupStatus   bool                `json:"is_group_status,omitempty"`
	Association     *MessageAssociation `json:"association,omitempty"`
}

// ExtractMessageAssociation returns the message's link to its parent, or nil
// when WhatsApp sent no parent ID. The association sits next to the
// associatedChildMessage envelope, which an unparsed history message can still
// carry inside an ephemeral or view-once wrapper.
func ExtractMessageAssociation(msg *waE2E.Message) *MessageAssociation {
	body := UnwrapMessage(msg)
	// A retained envelope has its own content. The child's association would
	// cause consumers to discard the outer message as a duplicate HD upload.
	if body.GetAssociatedChildMessage() != nil && hasOuterContent(body) {
		return nil
	}
	for _, level := range []*waE2E.Message{msg, events.UnwrapMessage(msg), body} {
		association := level.GetMessageContextInfo().GetMessageAssociation()
		if parentID := association.GetParentMessageKey().GetID(); parentID != "" {
			return &MessageAssociation{
				Type:     strings.ToLower(association.GetAssociationType().String()),
				ParentID: parentID,
			}
		}
	}
	return nil
}

// IsDualUploadAssociation reports whether an association type names a second,
// higher-quality copy of the parent's media (HD photo or video, ...).
func IsDualUploadAssociation(associationType string) bool {
	return strings.HasSuffix(associationType, "_dual_upload")
}

// ExtractContextMetadata returns persisted reply, group status and association
// context as a JSON string. Live, sent, and history ingestion share this extraction, including
// disappearing and view-once wrappers. An empty string means no context was
// supplied; storage preserves any previously known context when replaying such a
// message.
func ExtractContextMetadata(msg *waE2E.Message) string {
	metadata := contextMetadata{IsGroupStatus: IsGroupStatus(msg), Association: ExtractMessageAssociation(msg)}
	if contextInfo := ExtractContextInfo(UnwrapMessage(msg)); contextInfo.GetStanzaID() != "" {
		metadata.RepliedToID, metadata.RepliedToSender = contextInfo.GetStanzaID(), contextInfo.GetParticipant()
	}
	if metadata == (contextMetadata{}) {
		return ""
	}
	// This struct is always JSON-marshalable.
	encoded, _ := json.Marshal(metadata)
	return string(encoded)
}

// IsGroupStatus reports whether msg is a status posted to a group. It needs the
// wrapper that UnwrapMessage removes. A reply that quotes a status is not one.
func IsGroupStatus(msg *waE2E.Message) bool {
	// History can still carry the outer envelopes that live events have shed.
	msg = unwrapOuterMessage(msg)
	return msg.GetGroupStatusMessageV2().GetMessage() != nil || msg.GetGroupStatusMessage().GetMessage() != nil
}

// IsGroupStatusMetadata is IsGroupStatus for a stored message's context metadata.
func IsGroupStatusMetadata(metadata string) bool {
	var stored contextMetadata
	return json.Unmarshal([]byte(metadata), &stored) == nil && stored.IsGroupStatus
}

// IsDualUploadCopyMetadata reports whether stored context metadata marks the
// message as a dual-upload copy of its parent.
func IsDualUploadCopyMetadata(metadata string) bool {
	var stored contextMetadata
	return json.Unmarshal([]byte(metadata), &stored) == nil && stored.Association != nil &&
		IsDualUploadAssociation(stored.Association.Type)
}
