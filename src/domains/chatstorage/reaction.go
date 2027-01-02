package chatstorage

import "time"

// Reaction represents a single reaction stored alongside a message.
type Reaction struct {
	MessageID  string    `db:"message_id"`
	ChatJID    string    `db:"chat_jid"`
	DeviceID   string    `db:"device_id"`
	ReactorJID string    `db:"reactor_jid"`
	Emoji      string    `db:"emoji"`
	IsFromMe   bool      `db:"is_from_me"`
	Timestamp  time.Time `db:"reaction_timestamp"`
	CreatedAt  time.Time `db:"created_at"`
	UpdatedAt  time.Time `db:"updated_at"`

	// A verified LID for matching reactions stored before the phone was known.
	ChatAlias string `db:"-" json:"-"`

	// A verified LID for matching replay markers saved before the reactor's
	// phone was known. In a group this is independent of the chat JID.
	ReactorAlias string `db:"-" json:"-"`

	// Embedded history snapshots have no server timestamp. Keep the original
	// event identity for replay detection when Timestamp had to fall back.
	EmbeddedID       string `db:"-" json:"-"`
	EmbeddedSenderMS int64  `db:"-" json:"-"`
}
