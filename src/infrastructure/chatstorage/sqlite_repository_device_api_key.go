package chatstorage

import (
	"context"
	"database/sql"
	"errors"
	"time"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
)

func (r *SQLRepository) DeviceAPIKey(ctx context.Context, deviceID string) (*domain.DeviceAPIKey, error) {
	// A missing slot must never grant the Basic Auth fallback.
	return r.deviceAPIKey(ctx, "device_id = ?", deviceID)
}

func (r *SQLRepository) DeviceAPIKeyByHash(ctx context.Context, hash string) (*domain.DeviceAPIKey, error) {
	key, err := r.deviceAPIKey(ctx, "api_key_hash = ?", hash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return key, err
}

func (r *SQLRepository) deviceAPIKey(ctx context.Context, where sqlTemplate, value string) (*domain.DeviceAPIKey, error) {
	query := `SELECT device_id, ` + r.timeProjection("created_at") + `, api_key_hash, api_key_scopes FROM devices WHERE ` + where
	row := r.bind(query).rowContext(ctx, r.db, value)
	var key domain.DeviceAPIKey
	var hash, scopes sql.NullString
	if err := row.Scan(&key.DeviceID, scanTime(&key.CreatedAt), &hash, &scopes); err != nil {
		return nil, err
	}
	if !hash.Valid && !scopes.Valid {
		return nil, nil
	}
	if hash.String == "" || scopes.String == "" {
		return nil, errors.New("incomplete device API key")
	}
	key.Hash, key.Scopes = hash.String, scopes.String
	return &key, nil
}

func (r *SQLRepository) HasDeviceAPIKeys(ctx context.Context) (bool, error) {
	var active bool
	err := r.bind(`SELECT EXISTS (SELECT 1 FROM devices WHERE api_key_hash IS NOT NULL)`).rowContext(ctx, r.db).Scan(&active)
	return active, err
}

func (r *SQLRepository) SetDeviceAPIKey(ctx context.Context, key domain.DeviceAPIKey, previousHash string) (bool, error) {
	if key.Hash == "" {
		if previousHash == "" {
			return false, nil
		}
		key.Scopes = ""
	}
	const query = `UPDATE devices SET api_key_hash = NULLIF(?, ''), api_key_scopes = NULLIF(?, ''), updated_at = ?
		WHERE device_id = ? AND created_at = ? AND COALESCE(api_key_hash, '') = ?`
	result, err := r.bind(query).execContext(ctx, r.db, key.Hash, key.Scopes, time.Now(),
		key.DeviceID, formatMessageTime(key.CreatedAt), previousHash)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}
