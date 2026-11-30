package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// AuditEvent is one line of the audit log. UserID is the account the event is
// about; ActorID is who did it when that is someone else (an admin). Detail is
// a short, non-secret note (an old and new number, a limit). Never put a
// token, session id or secret in any field.
type AuditEvent struct {
	UserID   string
	ActorID  string
	Action   string
	DeviceID string
	IP       string
	Detail   string
}

func (s *Store) Audit(ctx context.Context, e AuditEvent) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO audit_log (user_id, actor_id, action, device_id, ip, detail, at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		e.UserID, e.ActorID, e.Action, e.DeviceID, e.IP, e.Detail, s.now())
	return err
}

// AuditRow is a stored audit event.
type AuditRow struct {
	ID int64
	AuditEvent
	At time.Time
}

// AuditQuery pages the audit log. UserID, when set, keeps events about that
// user or done by them.
type AuditQuery struct {
	UserID string
	Limit  int
	Offset int
}

// ListAudit returns one page of the audit log, newest first, and how many
// events matched in all.
func (s *Store) ListAudit(ctx context.Context, q AuditQuery) ([]AuditRow, int, error) {
	if q.Limit <= 0 || q.Limit > 200 {
		q.Limit = 50
	}
	if q.Offset < 0 {
		q.Offset = 0
	}
	where, args := "", []any{}
	if q.UserID != "" {
		where = ` WHERE user_id = ? OR actor_id = ?`
		args = append(args, q.UserID, q.UserID)
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_log`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, user_id, actor_id, action, device_id, ip, detail, at FROM audit_log`+where+
			` ORDER BY id DESC LIMIT ? OFFSET ?`, append(args, q.Limit, q.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []AuditRow
	for rows.Next() {
		var r AuditRow
		if err := rows.Scan(&r.ID, &r.UserID, &r.ActorID, &r.Action, &r.DeviceID, &r.IP, &r.Detail, &r.At); err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}

// LastStatusAction returns the most recent status-changing action logged
// ABOUT userID ("user_disabled"/"user_enabled" from a Superadmin's
// /admin/users, or "company_user_disabled"/"company_user_enabled" from a
// company admin's own /company/users) - never one where userID was merely
// the actor. found is false when none was ever logged.
//
// A dedicated query, not ListAudit: ListAudit's own WHERE is
// "user_id = ? OR actor_id = ?" (it answers "everything about or done by
// this person", for the Activity page), which would also match rows where
// userID acted on someone ELSE's status - exactly the ambiguity a caller
// deciding "who most recently changed THIS account's own status" cannot
// afford to resolve by accident.
func (s *Store) LastStatusAction(ctx context.Context, userID string) (action string, found bool, err error) {
	err = s.db.QueryRowContext(ctx,
		`SELECT action FROM audit_log WHERE user_id = ? AND action IN ('user_disabled', 'user_enabled', 'company_user_disabled', 'company_user_enabled') ORDER BY id DESC LIMIT 1`,
		userID).Scan(&action)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return action, true, nil
}
