package chatstorage

import (
	"context"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"
)

// DeliveredReplyLookup is an optional reverse route for repositories that
// retain delivered agent replies. Other repositories use normal contact routing.
type DeliveredReplyLookup interface {
	// GetLatestOutgoingChatwootMessageLinkByChat finds a delivered agent reply in the exact scope.
	GetLatestOutgoingChatwootMessageLinkByChat(deviceID, waChatJID string, configID int64, accountID, inboxID int) (*ChatwootMessageLink, error)
}

// ScheduledSendRepository persists scheduled sends and leases their occurrences.
type ScheduledSendRepository interface {
	CreateScheduledSend(job *ScheduledSend) error
	ListScheduledSends(filter ScheduledSendFilter) ([]*ScheduledSend, error)
	CountScheduledSends(filter ScheduledSendFilter) (int, error)
	GetScheduledSend(deviceID, id string) (*ScheduledSend, error)
	// ClaimNextScheduledSend atomically leases the earliest due active job, or
	// returns nil when nothing is due.
	ClaimNextScheduledSend(now, leaseUntil time.Time, leaseToken string) (*ScheduledSend, error)
	// ClaimExpiredScheduledSend atomically takes over one expired lease and returns
	// its current occurrence state, fencing writes from the previous worker.
	ClaimExpiredScheduledSend(now, leaseUntil time.Time, leaseToken string) (*ScheduledSend, error)
	// ListScheduledSendIDs returns every job that may still need its media.
	ListScheduledSendIDs() ([]string, error)
	// SetScheduledSendPendingAttempt atomically records the identity and poll
	// secret before dispatch, or validates the existing pair. It reports false
	// when the lease expired, ownership changed, or the pair differs.
	SetScheduledSendPendingAttempt(id, leaseToken, messageID string, pollSecret []byte, now time.Time) (bool, error)
	// ClearScheduledSendPendingMessageID forgets the message id of a paused
	// job's occurrence and its poll secret when moving to another occurrence.
	ClearScheduledSendPendingMessageID(deviceID, id string) error
	// DeferScheduledSend releases the lease without changing the occurrence's
	// attempt count, pending message ID or poll secret.
	DeferScheduledSend(id, leaseToken, lastError string, nextRunAt time.Time) error
	// RetryScheduledSend updates the attempt budget. A reset to zero clears
	// the previous occurrence's pending message ID and poll secret.
	RetryScheduledSend(id, leaseToken, lastError string, attempts int, nextRunAt time.Time) error
	CompleteScheduledSend(id, leaseToken, status, lastMessageID string, occurrenceCount int, nextRunAt *time.Time) error
	FailScheduledSend(id, leaseToken, lastError string) error
	// SetScheduledSendStatus moves a job to status only from one of the given
	// statuses, and reports whether a row changed.
	SetScheduledSendStatus(deviceID, id string, from []string, status string, nextRunAt *time.Time) (bool, error)
}

// ChatEventStore persists chat activity and fills missing group subjects.
type ChatEventStore interface {
	StoreChat(chat *Chat) error
	GetChatByDevice(deviceID, jid string) (*Chat, error)
	StoreChatContext(ctx context.Context, chat *Chat) error
	GetChatByDeviceContext(ctx context.Context, deviceID, jid string) (*Chat, error)
	GetChats(filter *ChatFilter) ([]*Chat, error)
	// UpdateGroupSubject renames an existing group for one device and reports whether the row exists.
	UpdateGroupSubject(deviceID, groupJID, subject string) (bool, error)
	// FillGroupSubject replaces a generated or empty name after a background lookup.
	FillGroupSubject(deviceID, groupJID, subject string) error
}

type MessageEventStore interface {
	ChatEventStore
	StoreMessage(message *Message) error
	GetMessageByIDChatAndDevice(deviceID, chatJID, id string) (*Message, error)
	DeleteMessageByDevice(deviceID, id, chatJID string) error
	// ApplyMessageEdit changes the row and appends its history in one transaction.
	ApplyMessageEdit(ctx context.Context, message *Message, eventID, senderAlias string) (applied bool, err error)
	// StoreHistoryEdit also accepts a live channel revision carrying the original post ID.
	StoreHistoryEdit(ctx context.Context, edit *HistoryEdit) error
}

type SentMessageStore interface {
	ChatEventStore
	// A delayed outgoing write must preserve edits recorded before its acknowledgement.
	StoreSentMessage(ctx context.Context, message *Message) error
}

type MediaUpdater interface {
	// UpdateMessageMedia replaces only the media location and integrity fields of
	// one device's stored message, leaving content and every other field as is.
	UpdateMessageMedia(deviceID, chatJID, messageID string, media MessageMedia) error
}

// PacingChatStart is one direct conversation after merging known phone and LID keys.
type PacingChatStart struct {
	Chat, Alias string
	At          time.Time
}

// SendPacingStore tracks an account's activity for the opt-in send pacing gate.
type SendPacingStore interface {
	// OutgoingRevision changes when a live event or history sync can add phone sends.
	OutgoingRevision(deviceID string) uint64
	SentIDsSince(ctx context.Context, deviceID string, since time.Time) ([]string, error)
	// Each dispatch gets its own slot, even for retries with the same message ID.
	ReserveSendSlot(ctx context.Context, deviceID, messageID string, now time.Time) (string, error)
	// A zero outcome time releases a slot that provably never dispatched.
	FinishSendSlot(ctx context.Context, id, messageID string, at time.Time) error
	// Recover interrupted slots once at startup, before clients or workers can send.
	RecoverSendSlots(ctx context.Context, now time.Time) error
	RecentSendTimes(ctx context.Context, deviceID string, now time.Time, limit int) ([]time.Time, error)
	RecentPhoneSends(ctx context.Context, deviceID string, since time.Time, tracked []string) (map[string]time.Time, error)
	// HasChatHistory checks both keys before a send.
	HasChatHistory(ctx context.Context, deviceID, chat, alias string) (bool, error)
	// ChatStartsSince returns the first outbound message time for each new direct
	// chat key. The caller resolves aliases before counting conversations.
	ChatStartsSince(ctx context.Context, deviceID string, since time.Time) (map[string]time.Time, error)
	// CountChatStarts excludes candidates with prior history under either key.
	CountChatStarts(ctx context.Context, deviceID string, candidates []PacingChatStart) (int, error)
}

// LabelStore keeps an account's WhatsApp labels and the chats under them.
type LabelStore interface {
	// ReplaceLabels stores a full read from WhatsApp: it upserts the labels
	// with the UpsertLabel guard, turns labels missing from the read into
	// tombstones and replaces the associations.
	ReplaceLabels(deviceID string, labels []Label, chats []ChatLabel) error
	// UpsertLabel stores the label unless a newer value is stored. A deleted
	// label stays as a tombstone and loses its chats.
	UpsertLabel(deviceID string, label Label) error
	// SetChatLabel keeps a removed association as labeled=false so an older
	// event cannot add it back. Older writes than the stored one are ignored.
	SetChatLabel(deviceID string, chat ChatLabel, labeled bool) error
	// ListLabels returns every label of the account, tombstones included.
	ListLabels(deviceID string) ([]Label, error)
	// ListChatLabels returns the label IDs of the given chats that carry any.
	ListChatLabels(deviceID string, chatJIDs []string) (map[string][]string, error)
}

type DeviceAPIKeyRepository interface {
	// DeviceAPIKey returns nil only for a known slot without a key.
	DeviceAPIKey(ctx context.Context, deviceID string) (*DeviceAPIKey, error)
	DeviceAPIKeyByHash(ctx context.Context, hash string) (*DeviceAPIKey, error)
	// ListDeviceAPIKeyScopes returns active keys for the listed slots without their hashes.
	ListDeviceAPIKeyScopes(ctx context.Context, deviceIDs []string) (map[string]DeviceAPIKey, error)
	HasDeviceAPIKeys(ctx context.Context) (bool, error)
	// SetDeviceAPIKey changes a key only if the slot and its previous hash
	// still match. An empty previous hash generates, an empty new hash revokes.
	SetDeviceAPIKey(ctx context.Context, key DeviceAPIKey, previousHash string) (bool, error)
}

type IChatStorageRepository interface {
	DeviceAPIKeyRepository
	BlastRepository
	ScheduledSendRepository
	LabelStore
	MessageEventStore
	SentMessageStore
	MediaUpdater
	SendPacingStore

	GetPrivateChatNames(deviceID string) (map[string]string, error)

	// Message operations
	StoreMessagesBatch(messages []*Message) error
	GetMessageByIDAndDevice(deviceID, id string) (*Message, error)
	GetMessages(filter *MessageFilter) ([]*Message, error)
	GetFilteredMessageCount(filter *MessageFilter) (int64, error)
	// GetOldestMessageByDevice returns the earliest stored message for a chat,
	// used to anchor on-demand history sync requests. Returns nil (no error)
	// when the chat has no stored messages.
	GetOldestMessageByDevice(deviceID, chatJID string) (*Message, error)
	// GetNewestMessageAnchor returns only the identity, sender, direction, time and context metadata of the newest non-call message.
	GetNewestMessageAnchor(ctx context.Context, deviceID string, chatJIDs ...string) (*Message, error)
	UpdateChatTimer(deviceID, chatJID, alias string, seconds uint32) error
	DeleteChatByDevice(deviceID string, through, storedBefore time.Time, chatJIDs ...string) error
	// GetCallRecords lists call records (media_type "call") newest first, plus the unpaginated total.
	GetCallRecords(filter *CallRecordFilter) ([]*Message, int64, error)
	StoreReaction(reaction *Reaction) error
	// ApplyReaction reports whether the chat and timestamp guards accepted the write.
	ApplyReaction(reaction *Reaction) (bool, error)
	// RemoveReaction returns the emoji actually removed, or "" if none was removed.
	RemoveReaction(ctx context.Context, reaction *Reaction) (string, error)
	GetReaction(ctx context.Context, target *Reaction) (*Reaction, error)

	// Poll definition operations
	UpsertPollDefinition(definition *PollDefinition) error
	GetPollDefinition(deviceID, chatJID, pollMessageID string) (*PollDefinition, error)
	GetPollDefinitionByIDAndDevice(deviceID, pollMessageID string) (*PollDefinition, error)
	AppendPollOption(deviceID, chatJID, pollMessageID string, option PollOption) error

	// Chatwoot correlation operations
	UpsertChatwootMessageLink(link *ChatwootMessageLink) error
	GetChatwootMessageLinkByWhatsAppID(deviceID, waMessageID string) (*ChatwootMessageLink, error)
	// ListChatwootMessageLinksByChatwootID returns every link of a Chatwoot
	// message, oldest first: a reply with several attachments goes out as one
	// WhatsApp message per attachment.
	ListChatwootMessageLinksByChatwootID(deviceID string, chatwootMessageID int) ([]*ChatwootMessageLink, error)
	// GetChatwootMessageLinkForReply returns the link of a quoted Chatwoot
	// message within the filter's scope, or nil when there is none.
	GetChatwootMessageLinkForReply(filter ChatwootReplyLinkFilter) (*ChatwootMessageLink, error)
	// GetLatestChatwootMessageLinkByConversation resolves a conversation to its
	// most recent link. Conversation ids are numbered per Chatwoot account, so the
	// lookup is account-scoped. allowLegacyZero additionally matches rows whose
	// account id is 0 (pre-migration legacy links) — pass true only in legacy
	// single-account mode; in per-device mode it must be false, or a colliding
	// conversation id from another account could match a legacy row and misroute.
	// configID, when non-zero, further restricts the match to links written under
	// that device config: separate Chatwoot servers can collide on
	// (conversation_id, account_id), so per-device (forced-route) callers must
	// scope by their own config. configID 0 does not mean "any server". Each
	// chatwoot_device_configs row is one server (URL + account + inbox). If the
	// matching links span more than one non-zero config, the lookup returns nil
	// so the shared webhook cannot pick the newest row from the wrong server.
	// Legacy config-id 0 rows are used only when they are the only matches.
	GetLatestChatwootMessageLinkByConversation(conversationID, accountID int, allowLegacyZero bool, configID int64) (*ChatwootMessageLink, error)
	GetLatestUnreadChatwootMessageLinkByChat(deviceID, waChatJID string) (*ChatwootMessageLink, error)
	CountChatwootMessageLinksByConfig(configID int64) (int, error)
	// BackfillChatwootMessageLinkAccount stamps the given account id onto legacy
	// links whose account id is still 0, so they resolve under exact-account
	// scoping instead of relying on the legacy-zero wildcard. Idempotent.
	BackfillChatwootMessageLinkAccount(accountID int) (int64, error)
	EnqueueChatwootForwardEvent(event *ChatwootForwardEvent) error
	ListDueChatwootForwardEvents(now time.Time, limit int) ([]*ChatwootForwardEvent, error)
	MarkChatwootForwardEventFailed(id int64, lastError string, nextAttemptAt time.Time) error
	MarkChatwootForwardEventDone(id int64) error

	// Chatwoot per-device configuration (multi-device / multi-inbox routing)
	SaveChatwootDeviceConfig(cfg *ChatwootDeviceConfig) error
	// UpdateChatwootDeviceConfigJID stamps the device's current WhatsApp JID
	// onto its config row (no-op without a row or when already current).
	// Reports whether the stored JID changed. Called on connect so a config
	// created before pairing — or stale after a re-pair — resolves on the
	// JID-keyed forward path.
	UpdateChatwootDeviceConfigJID(deviceID, deviceJID string) (bool, error)
	GetChatwootDeviceConfig(deviceID string) (*ChatwootDeviceConfig, error)
	GetChatwootDeviceConfigByIdentifier(identifier string) (*ChatwootDeviceConfig, error)
	GetChatwootDeviceConfigByInbox(accountID, inboxID int) (*ChatwootDeviceConfig, error)
	ListChatwootDeviceConfigs() ([]*ChatwootDeviceConfig, error)
	ListChatwootDeviceConfigsPage(ctx context.Context, request pagination.Request) (pagination.Page[*ChatwootDeviceConfig], error)
	// DeleteChatwootDeviceConfig removes the config and its owned message links atomically.
	DeleteChatwootDeviceConfig(deviceID string) error
	CountChatwootDeviceConfigs() (int, error)

	// Chat summaries
	GetFilteredChatCount(filter *ChatFilter) (int64, error)

	// MarkDevicePurge records a confirmed account before unlinking its session.
	MarkDevicePurge(ctx context.Context, id string, createdAt time.Time, account string) error
	// PurgeDeviceData removes a slot and its unshared storage partitions atomically.
	PurgeDeviceData(deviceID string, partitions ...string) error

	// Device registry operations
	SaveDeviceRecord(record *DeviceRecord) error
	// UpdateDeviceSession returns false if a callback's slot was purged or replaced.
	UpdateDeviceSession(record *DeviceRecord) (bool, error)
	ListDeviceRecords() ([]*DeviceRecord, error)
	// GetDeviceRecordByJID fetches a device record by its JID. A full AD JID resolves
	// the exact slot; a bare-number JID resolves only while unambiguous — when several
	// slots share the number it returns nil rather than an arbitrary sibling's record.
	GetDeviceRecordByJID(jid string) (*DeviceRecord, error)
	// CreateDeviceRecord inserts the unpaired slot and its settings in one statement.
	CreateDeviceRecord(ctx context.Context, id string, createdAt time.Time, webhook *DeviceWebhookConfig, proxyURL string) error
	PatchDeviceWebhookConfig(ctx context.Context, deviceID string, patch DeviceWebhookPatch) (*DeviceWebhookConfig, error)
	// GetDeviceWebhookConfig retrieves the full webhook configuration for a device.
	GetDeviceWebhookConfig(ctx context.Context, deviceID string) (*DeviceWebhookConfig, error)
	// SetDeviceProxyURL stores the device's outbound proxy; empty uses WHATSAPP_PROXY.
	SetDeviceProxyURL(deviceID, proxyURL string) error
	// GetDeviceProxyURL returns the device's own proxy, or "" when it has none.
	GetDeviceProxyURL(deviceID string) (string, error)

	// Schema operations
	InitializeSchema() error
}
