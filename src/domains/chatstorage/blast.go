package chatstorage

import (
	"context"
	"time"
)

// Blast belongs to one registry slot. Account binds it to the original sender
// and shares the send interval across slots paired to that account.
type Blast struct {
	ID              string
	DeviceID        string
	Account         string
	Name            string
	MessageType     string
	AssetJSON       string
	RequestHash     string
	Status          string
	LastError       string
	IntervalSeconds int
	Total           int
	Pending         int
	Sending         int
	Sent            int
	Failed          int
	Unknown         int
	Cancelled       int
	ScheduledAt     time.Time
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

type BlastRecipient struct {
	Row       int
	Phone     string
	Message   string
	Status    string
	MessageID string
	LastError string
	SentAt    *time.Time
}

// BlastRepository exposes slot-scoped management and global worker operations.
type BlastRepository interface {
	CreateBlast(b *Blast, rows []BlastRecipient) error
	GetBlast(deviceID, id string) (*Blast, error)
	ListBlasts(deviceID, status string, limit, offset int) ([]Blast, int, error)
	ListBlastRecipients(deviceID, id, status string, limit, offset int) ([]BlastRecipient, int, error)
	ChangeBlastStatus(deviceID, id, action string) (bool, error)
	// DueBlasts returns candidate IDs, slots and accounts. Claim rechecks eligibility under a write lock.
	DueBlasts(now time.Time) ([]Blast, error)
	ClaimBlastRecipient(deviceID, id, messageID string, now time.Time) (*BlastRecipient, error)
	// Release only a claim known to have stopped before dispatch.
	ReleaseBlastRecipient(deviceID, id, messageID string, now time.Time) error
	// DeferBlastAccount keeps every Blast of the account from claiming before until.
	// It never shortens a later deadline.
	DeferBlastAccount(account string, until time.Time) error
	// ReserveBlastRecipient returns false if another row in this Blast already targets the resolved recipient.
	ReserveBlastRecipient(deviceID, id, messageID, resolvedJID string) (bool, error)
	// The internal "restricted" outcome fails the row and pauses all jobs for its account atomically.
	FinishBlastRecipient(deviceID, id, messageID, status, reason string, now time.Time) error
	// RecoverBlasts runs once before workers start. Never replay an orphaned send.
	RecoverBlasts(now time.Time) error
	// QueueBlastPause blocks claims immediately without waiting for a SQLite writer.
	QueueBlastPause(account, reason string)
	FlushBlastPauses(ctx context.Context) error
	PauseBlastsByAccount(account, reason string) error
	LiveBlastIDs() ([]string, error)
}
