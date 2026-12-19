package utils

import (
	"encoding/json"
	"strings"

	"go.mau.fi/whatsmeow/proto/waE2E"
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
	Association     *MessageAssociation `json:"association,omitempty"`
}

// ExtractMessageAssociation returns the message's link to its parent, or nil
// when WhatsApp sent no parent ID. The association sits on the outer message
// of an associatedChildMessage, so the outer message is checked first.
func ExtractMessageAssociation(msg *waE2E.Message) *MessageAssociation {
	association := msg.GetMessageContextInfo().GetMessageAssociation()
	if association == nil {
		association = UnwrapMessage(msg).GetMessageContextInfo().GetMessageAssociation()
	}
	parentID := association.GetParentMessageKey().GetID()
	if parentID == "" {
		return nil
	}
	return &MessageAssociation{
		Type:     strings.ToLower(association.GetAssociationType().String()),
		ParentID: parentID,
	}
}

// IsDualUploadAssociation reports whether an association type names a second,
// higher-quality copy of the parent's media (HD photo or video, ...).
func IsDualUploadAssociation(associationType string) bool {
	return strings.HasSuffix(associationType, "_dual_upload")
}

// ExtractContextMetadata returns persisted reply and association context as a
// JSON string. Live, sent, and history ingestion share this extraction,
// including disappearing and view-once wrappers. An empty string means no
// context was supplied; storage preserves any previously known context when
// replaying such a message.
func ExtractContextMetadata(msg *waE2E.Message) string {
	var metadata contextMetadata
	if contextInfo := ExtractContextInfo(UnwrapMessage(msg)); contextInfo.GetStanzaID() != "" {
		metadata.RepliedToID = contextInfo.GetStanzaID()
		metadata.RepliedToSender = contextInfo.GetParticipant()
	}
	metadata.Association = ExtractMessageAssociation(msg)
	if metadata.RepliedToID == "" && metadata.Association == nil {
		return ""
	}
	// A struct of strings is always JSON-marshalable.
	encoded, _ := json.Marshal(metadata)
	return string(encoded)
}

// IsDualUploadCopyMetadata reports whether stored context metadata marks the
// message as a dual-upload copy of its parent.
func IsDualUploadCopyMetadata(metadata string) bool {
	if metadata == "" {
		return false
	}
	var decoded contextMetadata
	if json.Unmarshal([]byte(metadata), &decoded) != nil || decoded.Association == nil {
		return false
	}
	return IsDualUploadAssociation(decoded.Association.Type)
}
