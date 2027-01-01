package utils

import (
	"encoding/json"

	"go.mau.fi/whatsmeow/proto/waE2E"
)

type contextMetadata struct {
	RepliedToID     string `json:"replied_to_id,omitempty"`
	RepliedToSender string `json:"replied_to_sender,omitempty"`
	IsGroupStatus   bool   `json:"is_group_status,omitempty"`
}

// ExtractContextMetadata returns persisted reply and group status context as a
// JSON string. Live, sent, and history ingestion share this extraction, including
// disappearing and view-once wrappers. An empty string means no context was
// supplied; storage preserves any previously known context when replaying such a
// message.
func ExtractContextMetadata(msg *waE2E.Message) string {
	metadata := contextMetadata{IsGroupStatus: IsGroupStatus(msg)}
	if contextInfo := ExtractContextInfo(UnwrapMessage(msg)); contextInfo.GetStanzaID() != "" {
		metadata.RepliedToID, metadata.RepliedToSender = contextInfo.GetStanzaID(), contextInfo.GetParticipant()
	}
	if metadata == (contextMetadata{}) {
		return ""
	}
	// A struct of strings and booleans is always JSON-marshalable.
	encoded, _ := json.Marshal(metadata)
	return string(encoded)
}

// IsGroupStatus reports whether msg is a status posted to a group. It needs the
// wrapper that UnwrapMessage removes. A reply that quotes a status is not one.
func IsGroupStatus(msg *waE2E.Message) bool {
	return msg.GetGroupStatusMessageV2().GetMessage() != nil || msg.GetGroupStatusMessage().GetMessage() != nil
}

// IsGroupStatusMetadata is IsGroupStatus for a stored message's context metadata.
func IsGroupStatusMetadata(metadata string) bool {
	var stored contextMetadata
	return json.Unmarshal([]byte(metadata), &stored) == nil && stored.IsGroupStatus
}
