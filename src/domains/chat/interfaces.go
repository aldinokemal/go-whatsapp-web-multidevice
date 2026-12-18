package chat

import (
	"context"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"
)

// IChatUsecase defines the interface for chat-related operations
type IChatUsecase interface {
	ListChats(ctx context.Context, request ListChatsRequest) (response ListChatsResponse, err error)
	GetChatMessages(ctx context.Context, request GetChatMessagesRequest) (response GetChatMessagesResponse, err error)
	PinChat(ctx context.Context, request PinChatRequest) (response PinChatResponse, err error)
	SetDisappearingTimer(ctx context.Context, request SetDisappearingTimerRequest) (response SetDisappearingTimerResponse, err error)
	DeleteChat(ctx context.Context, request DeleteChatRequest) error
	ArchiveChat(ctx context.Context, request ArchiveChatRequest) (response ArchiveChatResponse, err error)
	// MarkChatAsRead sets the chat-level read/unread flag, like "Mark as
	// unread" in WhatsApp. It sends no read receipts.
	MarkChatAsRead(ctx context.Context, request MarkChatAsReadRequest) (response MarkChatAsReadResponse, err error)
	MuteChat(ctx context.Context, request MuteChatRequest) (response MuteChatResponse, err error)
	// RequestChatHistory asks the phone (via an on-demand history sync request)
	// for older messages of a chat, anchored at the oldest message currently
	// stored for that chat.
	RequestChatHistory(ctx context.Context, request RequestChatHistoryRequest) (response RequestChatHistoryResponse, err error)
	ListLabels(ctx context.Context, request pagination.Request) (pagination.Page[Label], error)
	CreateLabel(ctx context.Context, request CreateLabelRequest) (Label, error)
	UpdateLabel(ctx context.Context, request UpdateLabelRequest) (Label, error)
	DeleteLabel(ctx context.Context, request DeleteLabelRequest) error
	// LabelChat adds a label to a chat or removes it.
	LabelChat(ctx context.Context, request LabelChatRequest) (LabelChatResponse, error)
}
