package chatstorage

import (
	"database/sql"
	"sync"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
)

// SQLiteRepository implements Repository using SQLite
type SQLiteRepository struct {
	db               *sql.DB
	removeBlastAsset func(id, assetJSON string)
	blastPauseMu     sync.Mutex
	blastPauses      map[string]*blastPause
}

// NewStorageRepository creates a repository without a managed upload directory.
func NewStorageRepository(db *sql.DB) domainChatStorage.IChatStorageRepository {
	return NewStorageRepositoryWithMedia(db, nil)
}

// NewStorageRepositoryWithMedia removes owned uploads after a successful device purge.
func NewStorageRepositoryWithMedia(db *sql.DB, removeBlastAsset func(id, assetJSON string)) domainChatStorage.IChatStorageRepository {
	return &SQLiteRepository{db: db, removeBlastAsset: removeBlastAsset}
}

// getCount is a private helper for count queries
func (r *SQLiteRepository) getCount(query string, args ...any) (int64, error) {
	var count int64
	err := r.db.QueryRow(query, args...).Scan(&count)
	return count, err
}
