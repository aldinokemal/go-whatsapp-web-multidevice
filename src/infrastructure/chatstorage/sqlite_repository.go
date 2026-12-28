package chatstorage

import (
	"database/sql"
	"sync"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/lib/pq"
)

// SQLiteRepository is retained for callers using the original concrete type.
type SQLiteRepository = SQLRepository

// SQLRepository shares business rules between SQLite and PostgreSQL.
type SQLRepository struct {
	outgoingRevisions sync.Map // account JID -> *atomic.Uint64 for active pacing readers
	db                *sql.DB
	statements        sync.Map // SQL text -> *sql.Stmt, closed with db
	postgres          bool
	removeBlastAsset  func(id, assetJSON string)
	blastPauseMu      sync.Mutex
	blastPauses       map[string]*blastPause
}

// NewStorageRepository creates a repository without a managed upload directory.
func NewStorageRepository(db *sql.DB) domainChatStorage.IChatStorageRepository {
	return NewStorageRepositoryWithMedia(db, nil)
}

// NewStorageRepositoryWithMedia removes owned uploads after a successful device purge.
func NewStorageRepositoryWithMedia(db *sql.DB, removeBlastAsset func(id, assetJSON string)) domainChatStorage.IChatStorageRepository {
	_, postgres := db.Driver().(*pq.Driver)
	return &SQLRepository{db: db, postgres: postgres, removeBlastAsset: removeBlastAsset}
}

// getCount is a private helper for count queries
func (r *SQLRepository) getCount(query sqlTemplate, args ...any) (int64, error) {
	var count int64
	err := r.bind(query).row(r.db, args...).Scan(&count)
	return count, err
}
