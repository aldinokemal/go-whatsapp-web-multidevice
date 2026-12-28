package chatstorage

import (
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// Use the same text for both drivers. A UTC suffix (+00:00) sorts before the
// fractional digits, so whole seconds and trimmed fractions order correctly.
const storageTimeLayout = "2006-01-02 15:04:05.999999999-07:00"

func formatMessageTime(t time.Time) string {
	return t.UTC().Format(storageTimeLayout)
}

const updateMessageTimestamp = "UPDATE messages SET timestamp = ? WHERE rowid = ?"
const updateDeviceCreationTime = "UPDATE devices SET created_at = ? WHERE rowid = ?"

// stampToUTC converts a stamp(seconds, tail) CTE from either SQLite driver.
// Keep the fractional digits separate because datetime rounds to milliseconds.
const stampToUTC = `parts(seconds, tail, zone) AS (
				SELECT seconds, tail, ltrim(tail, '.0123456789') FROM stamp
			)
			SELECT datetime(seconds || CASE
				-- modernc writes " -0500 EST", mattn writes "-05:00".
				WHEN zone GLOB ' [+-][0-9][0-9][0-9][0-9] *'
					THEN substr(zone, 2, 3) || ':' || substr(zone, 5, 2)
				ELSE zone END)
				|| substr(tail, 1, length(tail) - length(zone)) || '+00:00'
			FROM parts`

// Both legacy drivers can write through an already-open connection. Keep the
// conversion in SQLite so those connections need no application-defined function.
const normalizeLegacyMessageWrite = ` ON messages
	WHEN ltrim(substr(NEW.timestamp, 20), '.0123456789') <> '+00:00'
	BEGIN
		UPDATE messages SET timestamp = (
			WITH stamp(seconds, tail) AS (
				SELECT substr(NEW.timestamp, 1, 19), substr(NEW.timestamp, 20)
			), ` + stampToUTC + `
		) WHERE rowid = NEW.rowid;
	END;`

const legacyMessageTimestampTriggers = `CREATE TRIGGER IF NOT EXISTS messages_legacy_time_insert AFTER INSERT` + normalizeLegacyMessageWrite +
	`CREATE TRIGGER IF NOT EXISTS messages_legacy_time_update AFTER UPDATE OF timestamp` + normalizeLegacyMessageWrite +
	// Repair legacy writes made after migration 55 and before these triggers existed.
	`UPDATE messages SET timestamp = timestamp WHERE ltrim(substr(timestamp, 20), '.0123456789') <> '+00:00'`

func normalizeTimestamps(tx *sql.Tx, migration string) error {
	kind := "message"
	query := `SELECT rowid, CAST(timestamp AS TEXT), timestamp FROM messages
		WHERE rowid >= ? ORDER BY rowid LIMIT ?`
	if migration == updateDeviceCreationTime {
		kind = "device"
		query = `SELECT rowid, CAST(created_at AS TEXT), created_at FROM devices
			WHERE rowid >= ? ORDER BY rowid LIMIT ?`
	}
	update, err := tx.Prepare(migration)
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
		rows, err := tx.Query(query, first, batchSize)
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
			stamp, err := legacyTimestamp(raw, decoded)
			if err != nil {
				rows.Close()
				return fmt.Errorf("%s rowid %d: %w", kind, last, err)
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

func legacyTimestamp(raw string, decoded any) (time.Time, error) {
	if t, ok := decoded.(time.Time); ok && !t.IsZero() {
		return t, nil
	}
	// A text projection also bypasses SQLite's seconds/milliseconds decoding.
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
		if n > 1e12 || n < -1e12 {
			return time.UnixMilli(n).UTC(), nil
		}
		return time.Unix(n, 0).UTC(), nil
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
	return time.Time{}, errors.New("unrecognized stored timestamp")
}
