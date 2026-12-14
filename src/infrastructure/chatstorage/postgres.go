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
func (r *SQLRepository) bind(query string) string {
	if !r.postgres || !strings.Contains(query, "?") {
		return query
	}
	var out strings.Builder
	out.Grow(len(query))
	var last int
	for {
		prefix, tail, found := strings.Cut(query, "?")
		out.WriteString(prefix)
		if !found {
			return out.String()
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

// PostgreSQL rounds TIMESTAMPTZ to microseconds. For ordering, deadlines and
// identity comparisons that need nanoseconds, keep the exact UTC representation
// of formatMessageTime in a C-collated text column. SQLite returns time.Time.
type timestampScanner struct{ dest any }

func scanTime(dest any) sql.Scanner { return timestampScanner{dest} }
func (s timestampScanner) Scan(value any) error {
	var stamp time.Time
	switch v := value.(type) {
	case time.Time:
		stamp = v
	case string:
		var err error
		stamp, err = time.Parse(storageTimeLayout, v)
		if err != nil {
			return fmt.Errorf("invalid storage timestamp: %w", err)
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
func (r *SQLRepository) containsText(column string) string {
	if r.postgres {
		return column + " ILIKE '%' || ? || '%' ESCAPE ''"
	}
	return column + " LIKE '%' || ? || '%'"
}

func (r *SQLRepository) jsonArrayValues() string {
	if r.postgres {
		return "SELECT value FROM json_array_elements_text(?::json)"
	}
	return "SELECT value FROM json_each(?)"
}
