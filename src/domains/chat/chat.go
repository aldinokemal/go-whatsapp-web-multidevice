package chat

import "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"

// Request and Response structures for chat operations

type ListChatsRequest struct {
	Limit         int    `json:"limit" query:"limit"`
	Offset        int    `json:"offset" query:"offset"`
	Search        string `json:"search" query:"search"`
	HasMedia      bool   `json:"has_media" query:"has_media"`
	Archived      *bool  `json:"archived" query:"archived"`
	LabelID       string `json:"label_id" query:"label_id"`
	IncludeLabels bool   `json:"include_labels" query:"include_labels"`
}

type ListChatsResponse struct {
	Data       []ChatInfo          `json:"data"`
	Pagination pagination.Metadata `json:"pagination"`
}

type GetChatMessagesRequest struct {
	ChatJID       string  `json:"chat_jid" uri:"chat_jid"`
	Limit         int     `json:"limit" query:"limit"`
	Offset        int     `json:"offset" query:"offset"`
	StartTime     *string `json:"start_time" query:"start_time"`
	EndTime       *string `json:"end_time" query:"end_time"`
	MediaOnly     bool    `json:"media_only" query:"media_only"`
	IsFromMe      *bool   `json:"is_from_me" query:"is_from_me"`
	Search        string  `json:"search" query:"search"`
	IncludeLabels bool    `json:"include_labels" query:"include_labels"`
}

type GetChatMessagesResponse struct {
	Data       []MessageInfo       `json:"data"`
	Pagination pagination.Metadata `json:"pagination"`
	ChatInfo   ChatInfo            `json:"chat_info"`
}

// Pin Chat operations
type PinChatRequest struct {
	ChatJID string `json:"chat_jid" uri:"chat_jid"`
	Pinned  bool   `json:"pinned"`
}

type PinChatResponse struct {
	Status  string `json:"status"`
	Message string `json:"message"`
	ChatJID string `json:"chat_jid"`
	Pinned  bool   `json:"pinned"`
}

type ChatInfo struct {
	JID                 string `json:"jid"`
	Name                string `json:"name"`
	LastMessageTime     string `json:"last_message_time"`
	EphemeralExpiration uint32 `json:"ephemeral_expiration"`
	CreatedAt           string `json:"created_at"`
	UpdatedAt           string `json:"updated_at"`
	Archived            bool   `json:"archived"`
	// Labels holds the IDs of the chat's labels.
	Labels []string `json:"labels,omitempty"`
}

type MessageInfo struct {
	ID                string         `json:"id"`
	ChatJID           string         `json:"chat_jid"`
	SenderJID         string         `json:"sender_jid"`
	SenderDisplayName string         `json:"sender_display_name"`
	Content           string         `json:"content"`
	Timestamp         string         `json:"timestamp"`
	IsFromMe          bool           `json:"is_from_me"`
	MediaType         string         `json:"media_type"`
	Reactions         []ReactionInfo `json:"reactions,omitempty"`
	// CallMetadata is JSON when media_type is "call" (incoming call log).
	CallMetadata string `json:"call_metadata,omitempty"`
	// ContextMetadata is a JSON string with replied_to_id for a reply, is_group_status for a status posted to
	// the group, and association ({type, parent_id}) for a message that belongs to another one.
	ContextMetadata  string `json:"context_metadata,omitempty"`
	ReferralMetadata string `json:"referral_metadata,omitempty"`
	Filename         string `json:"filename"`
	URL              string `json:"url"`
	FileLength       uint64 `json:"file_length"`
	CreatedAt        string `json:"created_at"`
	UpdatedAt        string `json:"updated_at"`
}

// Disappearing Messages operations
type SetDisappearingTimerRequest struct {
	ChatJID      string `json:"chat_jid" uri:"chat_jid"`
	TimerSeconds uint32 `json:"timer_seconds"`
}

type SetDisappearingTimerResponse struct {
	Status       string `json:"status"`
	Message      string `json:"message"`
	ChatJID      string `json:"chat_jid"`
	TimerSeconds uint32 `json:"timer_seconds"`
}

// RequestChatHistory operations (on-demand history sync)
type RequestChatHistoryRequest struct {
	ChatJID string `json:"chat_jid" uri:"chat_jid"`
	Count   int    `json:"count"`
}

type RequestChatHistoryResponse struct {
	Status          string `json:"status"`
	ChatJID         string `json:"chat_jid"`
	RequestedCount  int    `json:"requested_count"`
	AnchorMessageID string `json:"anchor_message_id"`
	AnchorTimestamp string `json:"anchor_timestamp"`
}

// Mark Chat As Read operations
type MarkChatAsReadRequest struct {
	ChatJID string `json:"chat_jid" uri:"chat_jid"`
	// Read is required: true marks the chat as read, false as unread. A
	// pointer, so a request without the field is rejected instead of marking
	// the chat as unread.
	Read *bool `json:"read"`
}

type MarkChatAsReadResponse struct {
	Status  string `json:"status"`
	Message string `json:"message"`
	ChatJID string `json:"chat_jid"`
	Read    bool   `json:"read"`
}

// Mute Chat operations
type MuteChatRequest struct {
	ChatJID string `json:"chat_jid" uri:"chat_jid"`
	// Muted is required: true mutes the chat, false unmutes it. A pointer, so
	// a request without the field is rejected instead of unmuting.
	Muted *bool `json:"muted"`
	// DurationSeconds is how long the chat stays muted: 28800 (8 hours),
	// 604800 (1 week) or 0 (always). It is not used when unmuting.
	DurationSeconds int64 `json:"duration_seconds"`
}

type MuteChatResponse struct {
	Status          string `json:"status"`
	Message         string `json:"message"`
	ChatJID         string `json:"chat_jid"`
	Muted           bool   `json:"muted"`
	DurationSeconds int64  `json:"duration_seconds"`
	// MutedUntil is the RFC3339 end of a timed mute; empty when the chat is
	// muted until it is unmuted, or when it is unmuted.
	MutedUntil string `json:"muted_until,omitempty"`
}

// Archive Chat operations
type ArchiveChatRequest struct {
	ChatJID  string `json:"chat_jid" uri:"chat_jid"`
	Archived bool   `json:"archived"`
}

type ArchiveChatResponse struct {
	Status   string `json:"status"`
	Message  string `json:"message"`
	ChatJID  string `json:"chat_jid"`
	Archived bool   `json:"archived"`
}

type DeleteChatRequest struct {
	ChatJID string `json:"chat_jid" uri:"chat_jid"`
}

// Label is a WhatsApp label. WhatsApp keeps its chat lists (Unread,
// Favorites, ...) in the same place; Type tells them apart.
type Label struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Color int    `json:"color"`
	Type  string `json:"type"`
}

type CreateLabelRequest struct {
	Name  string `json:"name"`
	Color int    `json:"color"`
}

// UpdateLabelRequest changes the fields that are set.
type UpdateLabelRequest struct {
	LabelID string  `json:"label_id" uri:"label_id"`
	Name    *string `json:"name"`
	Color   *int    `json:"color"`
}

type DeleteLabelRequest struct {
	LabelID string `json:"label_id" uri:"label_id"`
}

type LabelChatRequest struct {
	ChatJID string `json:"chat_jid" uri:"chat_jid"`
	LabelID string `json:"label_id"`
	// Labeled is required: true adds the label, false removes it.
	Labeled *bool `json:"labeled"`
}

type LabelChatResponse struct {
	ChatJID string `json:"chat_jid"`
	LabelID string `json:"label_id"`
	Labeled bool   `json:"labeled"`
}
