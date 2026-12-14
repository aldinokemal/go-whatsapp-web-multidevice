package chatstorage

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// bind handles the two placeholder forms used by the repository's static SQL.
// Values always travel separately. A bare ? follows the highest numbered ?N.
func (r *SQLRepository) bind(template sqlTemplate) statement {
	query := string(template)
	if !r.postgres || !strings.Contains(query, "?") {
		return statement{query}
	}
	var out strings.Builder
	out.Grow(len(query))
	var last int
	for {
		prefix, tail, found := strings.Cut(query, "?")
		out.WriteString(prefix)
		if !found {
			return statement{out.String()}
		}
		out.WriteByte('$')
		i := 0
		for i < len(tail) && tail[i] >= '0' && tail[i] <= '9' {
			i++
		}
		if i == 0 {
			last++
			out.WriteString(strconv.Itoa(last))
		} else {
			n, _ := strconv.Atoi(tail[:i])
			last = max(last, n)
			out.WriteString(tail[:i])
		}
		query = tail[i:]
	}
}

// PostgreSQL's default READ COMMITTED snapshot changes between statements.
func (r *SQLRepository) readSnapshot(ctx context.Context) (*sql.Tx, error) {
	options := &sql.TxOptions{ReadOnly: true}
	if r.postgres {
		options.Isolation = sql.LevelRepeatableRead
	}
	return r.db.BeginTx(ctx, options)
}

// The CGO SQLite driver turns old modernc time.Time.String values into
// year one before Scan. Read those columns as text in the projection only,
// keeping the indexed columns unchanged for filtering and sorting.
func (r *SQLRepository) timeProjection(column sqlTemplate) sqlTemplate {
	if r.postgres {
		return column
	}
	return "CAST(" + column + " AS TEXT)"
}

// PostgreSQL uses C-collated UTC text where it needs nanosecond precision
// and native TIMESTAMPTZ elsewhere. SQLite may also return driver-native times.
type timestampScanner struct{ dest any }

func scanTime(dest any) sql.Scanner { return timestampScanner{dest} }
func (s timestampScanner) Scan(value any) error {
	var stamp time.Time
	switch v := value.(type) {
	case time.Time:
		stamp = v
	case string:
		var err error
		stamp, err = time.ParseInLocation(storageTimeLayout, v, time.UTC)
		if err != nil {
			stamp, err = legacyTimestamp(v, nil)
			if err != nil {
				return fmt.Errorf("invalid storage timestamp: %w", err)
			}
			if _, offset := stamp.Zone(); offset == 0 {
				stamp = stamp.UTC()
			}
		}
	case nil:
		if dest, ok := s.dest.(**time.Time); ok {
			*dest = nil
			return nil
		}
		return fmt.Errorf("unexpected null timestamp")
	default:
		return fmt.Errorf("unsupported timestamp type %T", v)
	}
	switch dest := s.dest.(type) {
	case *time.Time:
		*dest = stamp
	case **time.Time:
		*dest = &stamp
	default:
		return fmt.Errorf("unsupported timestamp destination %T", s.dest)
	}
	return nil
}

// Keep SQLite's case-insensitive LIKE semantics and literal backslashes.
func (r *SQLRepository) containsText(column sqlTemplate) sqlTemplate {
	if r.postgres {
		return column + " ILIKE '%' || ? || '%' ESCAPE ''"
	}
	return column + " LIKE '%' || ? || '%'"
}

func (r *SQLRepository) jsonArrayValues() sqlTemplate {
	if r.postgres {
		return "SELECT value FROM json_array_elements_text(?::json)"
	}
	return "SELECT value FROM json_each(?)"
}
