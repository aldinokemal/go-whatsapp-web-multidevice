package chatstorage

import (
	"strings"
	"time"
)

// Chat represents a WhatsApp chat/conversation
type Chat struct {
	DeviceID            string    `db:"device_id"`
	JID                 string    `db:"jid"`
	Name                string    `db:"name"`
	LastMessageTime     time.Time `db:"last_message_time"`
	EphemeralExpiration uint32    `db:"ephemeral_expiration"`
	CreatedAt           time.Time `db:"created_at"`
	UpdatedAt           time.Time `db:"updated_at"`
	Archived            bool      `db:"archived"`
	// Backfill imports older history without resetting current chat settings.
	Backfill bool `db:"-" json:"-"`
	// A write may omit either setting. Zero and false can also be explicit choices.
	TimerPending   bool `db:"-" json:"-"`
	ArchivePending bool `db:"-" json:"-"`
}

// Message represents a WhatsApp message
type Message struct {
	ID               string     `db:"id"`
	ChatJID          string     `db:"chat_jid"`
	DeviceID         string     `db:"device_id"`
	Sender           string     `db:"sender"`
	Content          string     `db:"content"`
	Timestamp        time.Time  `db:"timestamp"`
	IsFromMe         bool       `db:"is_from_me"`
	MediaType        string     `db:"media_type"`
	CallMetadata     string     `db:"call_metadata"`
	Filename         string     `db:"filename"`
	URL              string     `db:"url"`
	DirectPath       string     `db:"direct_path"`
	MediaKey         []byte     `db:"media_key"`
	FileSHA256       []byte     `db:"file_sha256"`
	FileEncSHA256    []byte     `db:"file_enc_sha256"`
	FileLength       uint64     `db:"file_length"`
	ReferralMetadata string     `db:"referral_metadata"`
	ContextMetadata  string     `db:"context_metadata"`
	Reactions        []Reaction `db:"-"`
	CreatedAt        time.Time  `db:"created_at"`
	UpdatedAt        time.Time  `db:"updated_at"`

	// Only supplied for poll creation. Storage writes the options with the message.
	Poll *PollDefinition `db:"-" json:"-"`
}

// MessageMedia is the location and integrity metadata of a stored message's
// media file. It changes when the phone re-uploads expired media.
type MessageMedia struct {
	URL           string
	DirectPath    string
	FileSHA256    []byte
	FileEncSHA256 []byte
	FileLength    uint64
}

// MessageAuthorMatches reports whether an edit or revoke was sent by the stored
// message's author. whatsmeow sets IsFromMe from the authenticated account, so
// the account may rewrite its own messages even when companion devices differ
// in the sender string. Otherwise the event sender — or the pre-normalization
// alias, when one was kept — must equal the stored sender.
func MessageAuthorMatches(storedSender string, storedFromMe bool, eventSender, eventAlias string, eventFromMe bool) bool {
	if storedFromMe && eventFromMe {
		return true
	}
	storedSender = strings.TrimSpace(storedSender)
	if storedSender == "" {
		return false
	}
	for _, candidate := range []string{eventSender, eventAlias} {
		if s := strings.TrimSpace(candidate); s != "" && s == storedSender {
			return true
		}
	}
	return false
}

// HistoryEdit keeps the message's send time separate from the edit time.
// A snapshot has the same outer event ID as the original message.
type HistoryEdit struct {
	Message
	EventID     string
	SenderAlias string
	EditedAt    time.Time
}

// MessageEdit represents a single edit applied to an existing WhatsApp message.
type MessageEdit struct {
	OriginalMessageID string    `db:"original_message_id"`
	EditEventID       string    `db:"edit_event_id"`
	ChatJID           string    `db:"chat_jid"`
	DeviceID          string    `db:"device_id"`
	Editor            string    `db:"editor"`
	PreviousContent   string    `db:"previous_content"`
	NewContent        string    `db:"new_content"`
	EditedAt          time.Time `db:"edited_at"`
	CreatedAt         time.Time `db:"created_at"`
}

// PollOption is one stable poll choice and its lowercase SHA-256 name hash.
type PollOption struct {
	Name string `json:"name"`
	Hash string `json:"hash"`
}

// PollDefinition stores the option catalogue required to resolve encrypted
// poll vote hashes after restarts and history synchronization.
type PollDefinition struct {
	DeviceID              string       `db:"device_id"`
	ChatJID               string       `db:"chat_jid"`
	PollMessageID         string       `db:"poll_message_id"`
	Question              string       `db:"question"`
	Options               []PollOption `db:"-"`
	SelectableOptionCount uint32       `db:"selectable_option_count"`
	Version               string       `db:"version"`
	CreatedAt             time.Time    `db:"created_at"`
	UpdatedAt             time.Time    `db:"updated_at"`
}

// ChatwootMessageLink maps a WhatsApp message to the Chatwoot message created
// for it. It is device-scoped because the same WhatsApp message ID can appear
// in independent device stores.
type ChatwootMessageLink struct {
	DeviceID                     string    `db:"device_id"`
	WhatsAppMessageID            string    `db:"wa_message_id"`
	WhatsAppChatJID              string    `db:"wa_chat_jid"`
	ChatwootMessageID            int       `db:"chatwoot_message_id"`
	ChatwootConversationID       int       `db:"chatwoot_conversation_id"`
	ChatwootInboxID              int       `db:"chatwoot_inbox_id"`
	ChatwootContactInboxSourceID string    `db:"chatwoot_contact_inbox_source_id"`
	SourceID                     string    `db:"source_id"`
	Direction                    string    `db:"direction"`
	IsRead                       bool      `db:"is_read"`
	CreatedAt                    time.Time `db:"created_at"`
	UpdatedAt                    time.Time `db:"updated_at"`
	// ChatwootConfigID is the id of the chatwoot_device_configs row this link
	// belongs to. 0 means the legacy/env config (single-account). It scopes
	// reverse routing so conversation/message ids cannot collide across accounts.
	ChatwootConfigID int64 `db:"chatwoot_config_id"`
	// ChatwootAccountID is the resolved Chatwoot account id, denormalized so the
	// conversation lookup can be account-scoped without a join. 0 = legacy.
	ChatwootAccountID int `db:"chatwoot_account_id"`
}

// ChatwootReplyLinkFilter scopes the lookup of the link behind a quoted
// Chatwoot message. Every field must match; AllowLegacyAccountZero also lets
// account 0 (legacy) rows match when ChatwootConfigID is 0.
type ChatwootReplyLinkFilter struct {
	DeviceID               string
	ChatwootMessageID      int
	ChatwootConversationID int
	ChatwootAccountID      int
	ChatwootInboxID        int
	ChatwootConfigID       int64
	AllowLegacyAccountZero bool
}

// ChatwootDeviceConfig is the per-device Chatwoot destination (URL + account +
// inbox + token). It enables routing each WhatsApp device to its own Chatwoot
// inbox. DeviceID is the user-facing device id; DeviceJID mirrors the WhatsApp
// storage JID so the registry can resolve a client from either identity (the
// forward/link paths key on the JID, the REST/reverse paths on the device id).
type ChatwootDeviceConfig struct {
	ID          int64     `db:"id"`
	DeviceID    string    `db:"device_id"`
	DeviceJID   string    `db:"device_jid"`
	ChatwootURL string    `db:"chatwoot_url"`
	AccountID   int       `db:"account_id"`
	InboxID     int       `db:"inbox_id"`
	APIToken    string    `db:"api_token"`
	Enabled     bool      `db:"enabled"`
	CreatedAt   time.Time `db:"created_at"`
	UpdatedAt   time.Time `db:"updated_at"`
	// WebhookSecret authenticates Chatwoot's webhooks on this device's own
	// endpoint. Empty means the global CHATWOOT_WEBHOOK_SECRET applies.
	WebhookSecret string `db:"webhook_secret"`
	// SignMsg and SignDelimiter replace CHATWOOT_SIGN_MSG and
	// CHATWOOT_SIGN_DELIMITER for this device; nil inherits the global value.
	SignMsg       *bool   `db:"sign_msg"`
	SignDelimiter *string `db:"sign_delimiter"`
}

// ChatwootForwardEvent is a durable retry record for a live WhatsApp event
// that could not be delivered to Chatwoot because of a transient failure.
type ChatwootForwardEvent struct {
	ID                int64     `db:"id"`
	DeviceID          string    `db:"device_id"`
	EventName         string    `db:"event_name"`
	WhatsAppMessageID string    `db:"wa_message_id"`
	PayloadJSON       string    `db:"payload_json"`
	Attempts          int       `db:"attempts"`
	LastError         string    `db:"last_error"`
	NextAttemptAt     time.Time `db:"next_attempt_at"`
	CreatedAt         time.Time `db:"created_at"`
	UpdatedAt         time.Time `db:"updated_at"`
}

// DeviceRecord tracks a registered device for persistence purposes.
// JID holds the bare-number (NonAD) form used for chat storage partitioning; ADJID
// holds the full companion identity (number:NN@s.whatsapp.net) that pins the slot to
// one specific whatsmeow session. ADJID is empty until the first connect after
// pairing (the :NN suffix is only known once the socket authenticates).
type DeviceRecord struct {
	DeviceID                  string  `db:"device_id"`
	HasAPIKey                 bool    `json:"-"` // Startup reconciliation must not guess a keyed slot's owner.
	PurgeAccount              string  `json:"-"` // Confirmed before unlink for a retry of an interrupted purge.
	DisplayName               string  `db:"display_name"`
	JID                       string  `db:"jid"`
	ADJID                     string  `db:"ad_jid"`
	WebhookURL                *string `db:"webhook_url"`
	WebhookSecret             string  `db:"webhook_secret"`
	WebhookEvents             string  `db:"webhook_events"`
	WebhookInsecureSkipVerify bool    `db:"webhook_insecure_skip_verify"`
	WebhookHeaders            map[string]string
	LastPairedJID             string    `db:"last_paired_jid"` // Retained on logout for send pacing only.
	PairedAt                  time.Time `db:"paired_at"`
	CreatedAt                 time.Time `db:"created_at"`
	UpdatedAt                 time.Time `db:"updated_at"`
}

// DeviceAPIKey belongs to one registry slot. CreatedAt identifies the slot
// generation, so a delayed key change cannot affect a reused device ID.
type DeviceAPIKey struct {
	DeviceID  string
	Hash      string `json:"-"`
	Scopes    string
	CreatedAt time.Time
}

// DeviceWebhookPatch distinguishes omitted fields from explicit empty values.
// A non-nil header map replaces all custom headers, including an empty map.
type DeviceWebhookPatch struct {
	WebhookURL                *string           `json:"webhook_url" form:"webhook_url"`
	WebhookSecret             *string           `json:"webhook_secret" form:"webhook_secret"`
	WebhookEvents             *string           `json:"webhook_events" form:"webhook_events"`
	WebhookInsecureSkipVerify *bool             `json:"webhook_insecure_skip_verify" form:"webhook_insecure_skip_verify"`
	WebhookHeaders            map[string]string `json:"webhook_headers" form:"webhook_headers"`
}

// DeviceWebhookConfig holds the complete webhook configuration for a device.
type DeviceWebhookConfig struct {
	WebhookURL                *string `json:"webhook_url,omitempty" form:"webhook_url"`
	WebhookSecret             string  `json:"webhook_secret,omitempty" form:"webhook_secret"`
	WebhookEvents             string  `json:"webhook_events,omitempty" form:"webhook_events"`
	WebhookInsecureSkipVerify bool    `json:"webhook_insecure_skip_verify,omitempty" form:"webhook_insecure_skip_verify"`
	// WebhookHeaders are sent to the device's own webhook URLs only.
	WebhookHeaders map[string]string `json:"webhook_headers,omitempty" form:"webhook_headers"`
}

// MessageFilter represents query filters for messages
type MessageFilter struct {
	Search    string
	DeviceID  string
	ChatJID   string
	Limit     int
	Offset    int
	StartTime *time.Time
	EndTime   *time.Time
	MediaOnly bool
	IsFromMe  *bool
	// Verified alternate JID for reaction reads only. Messages stay scoped to ChatJID.
	ReactionChatAlias string `json:"-"`
}

// CallRecordFilter represents query filters for stored call records
// (synthetic messages with media_type "call").
type CallRecordFilter struct {
	DeviceID string
	// ChatJIDs matches records stored under any of these chat JIDs.
	ChatJIDs []string
	Limit    int
	Offset   int
}

// ScheduledSendFilter represents query filters for scheduled sends
type ScheduledSendFilter struct {
	DeviceID    string
	Status      string
	Search      string
	MessageType string
	Limit       int
	Offset      int
}

// ChatFilter represents query filters for chats
type ChatFilter struct {
	DeviceID      string
	Limit         int
	Offset        int
	SearchName    string
	ContactNames  map[string]string // current device contact names keyed by chat JID for search
	UnnamedGroups bool              // only group chats eligible for FillGroupSubject
	HasMedia      bool
	IsArchived    *bool
	LabelID       string // only chats carrying this label
}

// Label is one of an account's WhatsApp labels. WhatsApp keeps its chat lists
// (Unread, Favorites, ...) in the same place; Type tells them apart.
type Label struct {
	ID    string
	Name  string
	Color int
	Type  string
	// Deleted keeps a tombstone that is hidden from lists but keeps its ID taken.
	Deleted bool
	// Action is WhatsApp's whole encoded label value; edits start from it so
	// fields GOWA does not model survive.
	Action []byte
	// UpdatedAt is the WhatsApp mutation time in milliseconds. whatsmeow
	// delivers app state events asynchronously, so storage keeps the newest.
	UpdatedAt int64
}

// ChatLabel keeps the WhatsApp association under its original key.
// AliasJID is for matching stored chats only, never a second assignment.
type ChatLabel struct {
	ChatJID   string
	AliasJID  string
	LabelID   string
	UpdatedAt int64
}
