package chatstorage

import (
	"database/sql"
	"errors"
	"time"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
)

const updateChatwootQueueTimes = `UPDATE chatwoot_forward_queue SET
	next_attempt_at=?, created_at=?, updated_at=?, lease_until=?, attempts=MAX(attempts, ?) WHERE id=?`

func normalizeChatwootQueueTimes(tx *sql.Tx) error {
	// Read text before the driver decodes it. The CGO and pure-Go drivers used
	// different representations even for the same UTC instant.
	const next = `SELECT id, CAST(next_attempt_at AS TEXT), CAST(created_at AS TEXT),
		CAST(updated_at AS TEXT), CAST(lease_until AS TEXT) FROM chatwoot_forward_queue
		WHERE id > ? ORDER BY id LIMIT 1`
	epoch := time.Unix(0, 0)
	holdUntil := time.Now().Add(domain.ChatwootForwardLeaseDuration)
	var id int64
	for {
		var due, created, updated, lease sql.NullString
		err := tx.QueryRow(next, id).Scan(&id, &due, &created, &updated, &lease)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		// On an unreadable timestamp, keep the job and reconcile before
		// posting. An unknown creation date searches the entire conversation.
		minAttempts := 0
		normalize := func(value sql.NullString, fallback time.Time) string {
			t, err := legacyMessageTime(value.String, nil)
			if err != nil || t.IsZero() {
				minAttempts = 1
				t = fallback
			}
			return formatMessageTime(t)
		}
		dueAt, createdAt, updatedAt := normalize(due, epoch), normalize(created, epoch), normalize(updated, epoch)
		var leaseUntil any
		if lease.Valid {
			// Wait out a whole lease if the previous owner's deadline is unknown.
			leaseUntil = normalize(lease, holdUntil)
		}
		if _, err := tx.Exec(updateChatwootQueueTimes, dueAt, createdAt, updatedAt, leaseUntil, minAttempts, id); err != nil {
			return err
		}
	}
}
