package chatstorage

import (
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

// Use the same text for both drivers. A UTC suffix (+00:00) sorts before the
// fractional digits, so whole seconds and trimmed fractions order correctly.
func formatMessageTime(t time.Time) string {
	return t.UTC().Format("2006-01-02 15:04:05.999999999-07:00")
}

// ErrMessageTimestampMigration means chronological queries cannot safely start.
var ErrMessageTimestampMigration = errors.New("message timestamp migration failed")

const updateMessageTimestamp = "UPDATE messages SET timestamp = ? WHERE rowid = ?"

func normalizeMessageTimestamps(tx *sql.Tx, version int) error {
	// Take the SQLite write lock before the first read. A concurrent upgrader
	// then sees the committed version and skips the scan. Rollback removes
	// this marker together with any timestamp changes.
	result, err := tx.Exec("INSERT INTO schema_info (version) VALUES (?) ON CONFLICT(version) DO NOTHING", version)
	if err != nil {
		return err
	}
	inserted, err := result.RowsAffected()
	if err != nil || inserted == 0 {
		return err
	}

	update, err := tx.Prepare(updateMessageTimestamp)
	if err != nil {
		return err
	}
	defer update.Close()

	// Close the cursor before updating its rows. Page by the unchanged rowid
	// to keep the migration's memory bounded even for large chat histories.
	const batchSize = 512
	type change struct {
		id   int64
		time string
	}
	var changes []change
	for first := int64(math.MinInt64); ; {
		rows, err := tx.Query(`SELECT rowid, CAST(timestamp AS TEXT), timestamp
			FROM messages WHERE rowid >= ? ORDER BY rowid LIMIT ?`, first, batchSize)
		if err != nil {
			return err
		}
		changes = changes[:0]
		var last int64
		var count int
		for rows.Next() {
			var raw string
			var decoded any
			if err := rows.Scan(&last, &raw, &decoded); err != nil {
				rows.Close()
				return err
			}
			stamp, err := legacyMessageTime(raw, decoded)
			if err != nil {
				rows.Close()
				return fmt.Errorf("message rowid %d: %w", last, err)
			}
			if value := formatMessageTime(stamp); value != raw {
				changes = append(changes, change{last, value})
			}
			count++
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, c := range changes {
			if _, err := update.Exec(c.time, c.id); err != nil {
				return err
			}
		}
		if count < batchSize || last == math.MaxInt64 {
			return nil
		}
		first = last + 1
	}
}

func legacyMessageTime(raw string, decoded any) (time.Time, error) {
	if t, ok := decoded.(time.Time); ok && !t.IsZero() {
		return t, nil
	}
	// modernc historically wrote time.Time.String(), including a zone name
	// and possibly a monotonic suffix. mattn cannot decode those databases.
	parts := strings.Fields(raw)
	if len(parts) >= 3 {
		if t, err := time.Parse("2006-01-02 15:04:05 -0700", strings.Join(parts[:3], " ")); err == nil {
			return t, nil
		}
	}
	// mattn returns year one for malformed text. Verify a legitimate zero
	// against the supported SQLite date formats before rewriting anything.
	s := strings.Replace(raw, "T", " ", 1)
	for _, layout := range []string{"2006-01-02 15:04:05Z07:00", time.DateTime, "2006-01-02 15:04", time.DateOnly} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, errors.New("unrecognized stored message timestamp")
}
