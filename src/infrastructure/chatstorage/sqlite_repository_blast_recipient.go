package chatstorage

import "errors"

// Reserve the destination on the active claim before sending. A duplicate
// leaves the row unreserved, while a stale claim returns sql.ErrNoRows.
func (r *SQLRepository) ReserveBlastRecipient(deviceID, id, messageID, resolvedJID string) (bool, error) {
	if resolvedJID == "" {
		return false, errors.New("resolved blast recipient required")
	}
	var reserved bool
	err := r.db.QueryRow(r.bind(`UPDATE blast_recipients SET resolved_jid=CASE WHEN NOT EXISTS (
		SELECT 1 FROM blast_recipients WHERE blast_id=?2 AND resolved_jid=?1 AND message_id<>?3
	) THEN ?1 END
	WHERE blast_id=(SELECT id FROM blasts WHERE id=?2 AND device_id=?4)
		AND status='sending' AND message_id=?3 AND (resolved_jid IS NULL OR resolved_jid=?1)
	RETURNING resolved_jid IS NOT NULL`), resolvedJID, id, messageID, deviceID).Scan(&reserved)
	return reserved, err
}
