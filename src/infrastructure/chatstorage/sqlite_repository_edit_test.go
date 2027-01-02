package chatstorage

import (
	"context"
	"database/sql"
	"testing"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

type SQLiteRepositoryEditTestSuite struct {
	suite.Suite
	db   *sql.DB
	repo *SQLiteRepository
	ctx  context.Context
}

func (suite *SQLiteRepositoryEditTestSuite) SetupTest() {
	suite.db = openTestDB(suite.T())
	suite.repo = NewStorageRepository(suite.db).(*SQLiteRepository)
	require.NoError(suite.T(), suite.repo.InitializeSchema())
	suite.ctx = whatsapp.ContextWithDevice(context.Background(), whatsapp.NewDeviceInstance("device-1", nil, nil))
}

func (suite *SQLiteRepositoryEditTestSuite) TestCreateMessageStoresEditHistoryAndUpdatesOriginalMessage() {
	tests := []struct {
		name                 string
		originalMessageID    string
		originalContent      string
		editedEventID        string
		editedContent        string
		editedTimestampDelta time.Duration
	}{
		{
			name:                 "persists edit history and updates the original row",
			originalMessageID:    "MSG-1",
			originalContent:      "hello",
			editedEventID:        "EDIT-1",
			editedContent:        "hello again",
			editedTimestampDelta: 5 * time.Minute,
		},
	}

	for _, tc := range tests {
		suite.T().Run(tc.name, func(t *testing.T) {
			originalTimestamp := time.Date(2026, time.May, 16, 10, 0, 0, 0, time.UTC)
			editedTimestamp := originalTimestamp.Add(tc.editedTimestampDelta)

			original := &events.Message{
				Info: types.MessageInfo{
					MessageSource: types.MessageSource{
						Chat:     types.NewJID("123", types.DefaultUserServer),
						Sender:   types.NewJID("123", types.DefaultUserServer),
						IsFromMe: false,
					},
					ID:        tc.originalMessageID,
					Timestamp: originalTimestamp,
				},
				Message: &waE2E.Message{
					Conversation: editProtoString(tc.originalContent),
				},
			}

			require.NoError(t, whatsapp.StoreMessageEvent(suite.ctx, suite.repo, original))

			edited := &events.Message{
				Info: types.MessageInfo{
					MessageSource: types.MessageSource{
						Chat:     types.NewJID("123", types.DefaultUserServer),
						Sender:   types.NewJID("123", types.DefaultUserServer),
						IsFromMe: false,
					},
					ID:        tc.editedEventID,
					Timestamp: editedTimestamp,
				},
				Message: &waE2E.Message{
					ProtocolMessage: &waE2E.ProtocolMessage{
						Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(),
						Key: &waCommon.MessageKey{
							ID:        editProtoString(tc.originalMessageID),
							RemoteJID: editProtoString("123@s.whatsapp.net"),
							FromMe:    editProtoBool(false),
						},
						EditedMessage: &waE2E.Message{
							Conversation: editProtoString(tc.editedContent),
						},
					},
				},
			}

			require.NoError(t, whatsapp.StoreMessageEvent(suite.ctx, suite.repo, edited))

			got, err := suite.repo.GetMessageByIDAndDevice("device-1", tc.originalMessageID)
			require.NoError(t, err)
			require.NotNil(t, got)
			assert.Equal(t, tc.editedContent, got.Content)

			rows, err := suite.db.Query(`
				SELECT original_message_id, edit_event_id, previous_content, new_content
				FROM message_edits
				WHERE original_message_id = ?
				ORDER BY edited_at ASC
			`, tc.originalMessageID)
			require.NoError(t, err)
			defer rows.Close()

			type messageEditRow struct {
				OriginalMessageID string
				EditEventID       string
				PreviousContent   string
				NewContent        string
			}

			var histories []messageEditRow
			for rows.Next() {
				var edit messageEditRow
				require.NoError(t, rows.Scan(&edit.OriginalMessageID, &edit.EditEventID, &edit.PreviousContent, &edit.NewContent))
				histories = append(histories, edit)
			}
			require.NoError(t, rows.Err())
			require.Len(t, histories, 1)

			assert.Equal(t, tc.originalContent, histories[0].PreviousContent)
			assert.Equal(t, tc.editedContent, histories[0].NewContent)
			assert.Equal(t, tc.editedEventID, histories[0].EditEventID)
		})
	}
}

func TestSQLiteRepositoryEditTestSuite(t *testing.T) {
	suite.Run(t, new(SQLiteRepositoryEditTestSuite))
}

func TestHistoryEdit(t *testing.T) { testHistoryEdit(t, newTestSQLiteRepository(t)) }

func TestPostgresHistoryEdit(t *testing.T) { testHistoryEdit(t, newPostgresTestRepository(t)) }

func testHistoryEdit(t *testing.T, repo *SQLRepository) {
	ctx := t.Context()
	sent := time.Unix(1788249600, 0)
	edit := &domainChatStorage.HistoryEdit{
		Message: domainChatStorage.Message{
			ID: "original", DeviceID: "a", ChatJID: "chat", Sender: "me", IsFromMe: true, Timestamp: sent, Content: "first",
		},
		EventID: "original", EditedAt: sent.Add(time.Second),
	}
	revision := repo.OutgoingRevision("a")
	require.NoError(t, repo.StoreHistoryEdit(ctx, edit))
	require.Greater(t, repo.OutgoingRevision("a"), revision)

	// The same message ID can occur in two chats on this account.
	otherChat := *edit
	otherChat.ChatJID = "other"
	require.NoError(t, repo.StoreHistoryEdit(ctx, &otherChat))
	edits, err := repo.GetMessageEdits(edit.ID, edit.DeviceID)
	require.NoError(t, err)
	require.Len(t, edits, 2)
	require.NotEqual(t, edits[0].ChatJID, edits[1].ChatJID)

	// A live delivery after a snapshot must not append the same edit again.
	echo := edit.Message
	echo.Timestamp = edit.EditedAt.Truncate(time.Second)
	_, err = repo.ApplyMessageEdit(ctx, &echo, "echo", "")
	require.NoError(t, err)
	edits, err = repo.GetMessageEdits(edit.ID, edit.DeviceID)
	require.NoError(t, err)
	require.Len(t, edits, 2)

	// A duplicate snapshot can be the first copy carrying the quoted parent.
	reply := *edit
	reply.ContextMetadata = replyContextJSON
	require.NoError(t, repo.StoreHistoryEdit(ctx, &reply))
	reply.ContextMetadata = `{"replied_to_id":"stale"}`
	require.NoError(t, repo.StoreHistoryEdit(ctx, &reply))
	quoted, err := repo.GetMessageByIDChatAndDevice(edit.DeviceID, edit.ChatJID, edit.ID)
	require.NoError(t, err)
	require.Equal(t, replyContextJSON, quoted.ContextMetadata)

	// Live delivery has second precision. The phone later sends the same
	// edit as a snapshot with a millisecond timestamp and no event ID.
	live := edit.Message
	live.Content, live.Timestamp = "second", sent.Add(5*time.Second)
	applied, err := repo.ApplyMessageEdit(ctx, &live, "live", "")
	require.NoError(t, err)
	require.True(t, applied)
	edit.Content, edit.EditedAt = live.Content, live.Timestamp.Add(123*time.Millisecond)
	require.NoError(t, repo.StoreHistoryEdit(ctx, edit))

	// A different author cannot overwrite a stored snapshot, but a separate
	// event creates the original. A late original only restores the send time.
	edit.IsFromMe, edit.Sender, edit.Content = false, "other", "invalid"
	edit.EditedAt = sent.Add(10 * time.Second)
	require.NoError(t, repo.StoreHistoryEdit(ctx, edit))
	edit.EventID, edit.DeviceID, edit.Content = "event", "b", "only the edit"
	require.NoError(t, repo.StoreHistoryEdit(ctx, edit))
	late := edit.Message
	late.Content, late.Timestamp = "before", sent.Add(-time.Minute)
	require.NoError(t, repo.StoreMessagesBatch([]*domainChatStorage.Message{&late}))
	other, err := repo.GetMessageByIDChatAndDevice("b", "chat", "original")
	require.NoError(t, err)
	require.NotNil(t, other)
	require.Equal(t, "only the edit", other.Content)
	require.Equal(t, "other", other.Sender)
	require.Equal(t, late.Timestamp.Unix(), other.Timestamp.Unix())
	row, err := repo.GetMessageByIDChatAndDevice("a", "chat", "original")
	require.NoError(t, err)
	require.Equal(t, "second", row.Content)
	edits, err = repo.GetMessageEdits("original", "a")
	require.NoError(t, err)
	require.Len(t, edits, 3)

	// A caption-only live edit can create a stub without a downloadable file.
	caption := domainChatStorage.Message{ID: "image", DeviceID: "a", ChatJID: "chat", IsFromMe: true,
		Sender: "me", Content: "new caption", MediaType: "image", Timestamp: sent.Add(time.Minute)}
	applied, err = repo.ApplyMessageEdit(ctx, &caption, "caption", "")
	require.NoError(t, err)
	require.True(t, applied)
	snapshot := domainChatStorage.HistoryEdit{Message: caption, EventID: caption.ID, EditedAt: caption.Timestamp}
	snapshot.Timestamp = sent
	snapshot.URL, snapshot.MediaKey = "image.jpg", []byte{1, 2}
	require.NoError(t, repo.StoreHistoryEdit(ctx, &snapshot))
	snapshot.URL, snapshot.MediaKey = "stale.jpg", []byte{3, 4}
	snapshot.EditedAt = sent.Add(time.Second)
	require.NoError(t, repo.StoreHistoryEdit(ctx, &snapshot))
	row, err = repo.GetMessageByIDChatAndDevice("a", "chat", caption.ID)
	require.NoError(t, err)
	require.NotNil(t, row)
	require.Equal(t, "image.jpg", row.URL)
	require.Equal(t, []byte{1, 2}, row.MediaKey)
	edits, err = repo.GetMessageEdits(caption.ID, "a")
	require.NoError(t, err)
	require.Len(t, edits, 1)
}

func TestHistoryRestoresSendTime(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	sent := time.Unix(1788249600, 0)
	msg := domainChatStorage.Message{
		ID: "m", ChatJID: "chat", DeviceID: "a", Sender: "me", IsFromMe: true,
		Content: "latest", Timestamp: sent.Add(15 * time.Second),
	}
	applied, err := repo.ApplyMessageEdit(t.Context(), &msg, "live", "")
	require.NoError(t, err)
	require.True(t, applied)
	snapshot := domainChatStorage.HistoryEdit{Message: msg, EventID: msg.ID, EditedAt: msg.Timestamp}
	snapshot.Timestamp = sent
	require.NoError(t, repo.StoreHistoryEdit(t.Context(), &snapshot))
	got, err := repo.GetMessageByIDChatAndDevice("a", "chat", msg.ID)
	require.NoError(t, err)
	require.Equal(t, sent.Unix(), got.Timestamp.Unix())
	edits, err := repo.GetMessageEdits(msg.ID, "a")
	require.NoError(t, err)
	require.Len(t, edits, 1)

	// The original can also arrive as an ordinary history message.
	msg.ID = "other"
	applied, err = repo.ApplyMessageEdit(t.Context(), &msg, "second", "")
	require.NoError(t, err)
	require.True(t, applied)
	msg.Timestamp, msg.Content, msg.ContextMetadata = sent, "before", replyContextJSON
	require.NoError(t, repo.StoreMessagesBatch([]*domainChatStorage.Message{&msg}))
	got, err = repo.GetMessageByIDChatAndDevice("a", "chat", msg.ID)
	require.NoError(t, err)
	require.Equal(t, sent.Unix(), got.Timestamp.Unix())
	require.Equal(t, "latest", got.Content)
	require.Equal(t, replyContextJSON, got.ContextMetadata)
}

func TestHistoryReplayKeepsEditedPost(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) { testHistoryReplayKeepsEditedPost(t, newTestSQLiteRepository(t)) })
	t.Run("postgres", func(t *testing.T) { testHistoryReplayKeepsEditedPost(t, newPostgresTestRepository(t)) })
}

func testHistoryReplayKeepsEditedPost(t *testing.T, repo *SQLRepository) {
	post := domainChatStorage.Message{
		DeviceID: "a", ChatJID: "123@newsletter", ID: "post", Sender: "123@newsletter",
		Timestamp: time.Unix(1788249600, 0), Content: "before", MediaType: "image", URL: "before.jpg", ContextMetadata: "old",
	}
	edit := domainChatStorage.HistoryEdit{Message: post, EventID: "E1", EditedAt: post.Timestamp.Add(time.Minute)}
	edit.Content, edit.URL, edit.ContextMetadata = "after", "after.jpg", "new"
	for range 2 {
		require.NoError(t, repo.StoreMessagesBatch([]*domainChatStorage.Message{&post}))
		require.NoError(t, repo.StoreHistoryEdit(t.Context(), &edit))
	}
	got, err := repo.GetMessageByIDChatAndDevice(post.DeviceID, post.ChatJID, post.ID)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, edit.Content, got.Content)
	assert.Equal(t, edit.URL, got.URL)
	assert.Equal(t, edit.ContextMetadata, got.ContextMetadata)

	// Two separate image revisions can keep the same caption in one second.
	edit.EventID, edit.URL = "E2", "replacement.jpg"
	edit.EditedAt = edit.EditedAt.Add(800 * time.Millisecond)
	require.NoError(t, repo.StoreHistoryEdit(t.Context(), &edit))
	got, err = repo.GetMessageByIDChatAndDevice(post.DeviceID, post.ChatJID, post.ID)
	require.NoError(t, err)
	assert.Equal(t, edit.URL, got.URL)

	// WhatsApp reuses the post ID for successive newsletter edits.
	for _, text := range []string{"one", "two"} {
		edit.Timestamp = edit.Timestamp.Add(2 * time.Minute)
		edit.Content = text
		applied, err := repo.ApplyMessageEdit(t.Context(), &edit.Message, post.ID, "")
		require.NoError(t, err)
		require.True(t, applied)
	}
	edit.Timestamp, edit.EventID, edit.Content = post.Timestamp, post.ID, "one"
	edit.EditedAt = post.Timestamp.Add(2*time.Minute + 123*time.Millisecond)
	require.NoError(t, repo.StoreHistoryEdit(t.Context(), &edit))
	got, err = repo.GetMessageByIDChatAndDevice(post.DeviceID, post.ChatJID, post.ID)
	require.NoError(t, err)
	require.Equal(t, "two", got.Content)
}

func TestHistoryReplayOfEarlierLiveEdit(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	msg := domainChatStorage.Message{
		ID: "m", ChatJID: "chat", DeviceID: "a", Sender: "me", IsFromMe: true, Timestamp: time.Unix(1788249600, 0),
	}
	for _, id := range []string{"first", "second"} {
		msg.Content = id
		applied, err := repo.ApplyMessageEdit(t.Context(), &msg, id, "")
		require.NoError(t, err)
		require.True(t, applied)
	}
	msg.Content = "first"
	require.NoError(t, repo.StoreHistoryEdit(t.Context(), &domainChatStorage.HistoryEdit{
		Message: msg, EventID: "first", EditedAt: msg.Timestamp.Add(123 * time.Millisecond),
	}))
	got, err := repo.GetMessageByIDChatAndDevice("a", "chat", msg.ID)
	require.NoError(t, err)
	require.Equal(t, "second", got.Content)
}

func TestSameTextEditKeepsLatestTime(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) { testSameTextEdit(t, newTestSQLiteRepository(t)) })
	t.Run("postgres", func(t *testing.T) { testSameTextEdit(t, newPostgresTestRepository(t)) })
}

func testSameTextEdit(t *testing.T, repo *SQLRepository) {
	sent := time.Unix(1788249600, 0)
	edit := domainChatStorage.HistoryEdit{
		Message: domainChatStorage.Message{DeviceID: "a", ChatJID: "chat", ID: "m", Sender: "peer", Timestamp: sent},
		EventID: "m",
	}
	snapshot := func(ms int, body string) {
		edit.EditedAt = sent.Add(time.Duration(ms) * time.Millisecond)
		edit.Content = body
		require.NoError(t, repo.StoreHistoryEdit(t.Context(), &edit))
	}
	snapshot(100, "A")
	snapshot(900, "A")
	snapshot(500, "B")
	got, err := repo.GetMessageByIDChatAndDevice("a", "chat", "m")
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, "A", got.Content)
	edits, err := repo.GetMessageEdits("m", "a")
	require.NoError(t, err)
	require.Len(t, edits, 1)
	require.True(t, edits[0].EditedAt.Equal(sent.Add(100*time.Millisecond)))
	snapshot(950, "C")
	got, err = repo.GetMessageByIDChatAndDevice("a", "chat", "m")
	require.NoError(t, err)
	require.Equal(t, "C", got.Content)
}

func TestHistoryReplayWithMixedSQLiteOffsets(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	sent := time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC)
	seedChatMessage(t, repo, "a", "peer", "m", "latest", sent)
	for id, stamp := range []string{"2026-11-18 15:31:00+05:30", "2026-11-18 05:05:00 -0500 EST"} {
		_, err := repo.db.Exec(`INSERT INTO message_edits (original_message_id,edit_event_id,chat_jid,device_id,edited_at)
			VALUES ('m',?,'peer','a',?)`, id, stamp)
		require.NoError(t, err)
	}
	row, err := repo.GetMessageByIDChatAndDevice("a", "peer", "m")
	require.NoError(t, err)
	require.NotNil(t, row)
	row.Content = "older"
	require.NoError(t, repo.StoreHistoryEdit(t.Context(), &domainChatStorage.HistoryEdit{
		Message: *row, EventID: "old", EditedAt: sent.Add(2 * time.Minute),
	}))
	got, err := repo.GetMessageByIDChatAndDevice("a", "peer", "m")
	require.NoError(t, err)
	require.Equal(t, "latest", got.Content)
}

func TestCreateMessageEditRejectsOtherAuthor(t *testing.T) {
	db := openTestDB(t)
	repo := NewStorageRepository(db).(*SQLiteRepository)
	require.NoError(t, repo.InitializeSchema())
	deviceID := authzDevice(t)
	ctx := whatsapp.ContextWithDevice(context.Background(), whatsapp.NewDeviceInstance(deviceID, nil, nil))

	original := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Chat:   types.NewJID("123", types.DefaultUserServer),
				Sender: types.NewJID("123", types.DefaultUserServer),
			},
			ID:        "MSG-1",
			Timestamp: time.Date(2026, time.May, 16, 10, 0, 0, 0, time.UTC),
		},
		Message: &waE2E.Message{Conversation: editProtoString("hello")},
	}
	require.NoError(t, whatsapp.StoreMessageEvent(ctx, repo, original))

	edited := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Chat:   types.NewJID("123", types.DefaultUserServer),
				Sender: types.NewJID("999", types.DefaultUserServer),
			},
			ID:        "EDIT-FOREIGN",
			Timestamp: time.Date(2026, time.May, 16, 10, 5, 0, 0, time.UTC),
		},
		Message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
			Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(),
			Key: &waCommon.MessageKey{
				ID:        editProtoString("MSG-1"),
				RemoteJID: editProtoString("123@s.whatsapp.net"),
			},
			EditedMessage: &waE2E.Message{Conversation: editProtoString("pwned")},
		}},
	}
	require.NoError(t, whatsapp.StoreMessageEvent(ctx, repo, edited))

	got, err := repo.GetMessageByIDAndDevice(deviceID, "MSG-1")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "hello", got.Content)
	authorized, ok := whatsapp.MessageEventAuthorized(deviceID, "EDIT-FOREIGN")
	require.True(t, ok)
	require.False(t, authorized)

	// whatsmeow strips each wrapper once, so a doubly wrapped edit still
	// arrives wrapped. It is the same edit and needs the same author check.
	wrapped := &events.Message{Info: edited.Info, Message: &waE2E.Message{
		EphemeralMessage: &waE2E.FutureProofMessage{Message: edited.Message},
	}}
	wrapped.Info.ID = "EDIT-FOREIGN-WRAPPED"
	require.NoError(t, whatsapp.StoreMessageEvent(ctx, repo, wrapped))
	got, err = repo.GetMessageByIDAndDevice(deviceID, "MSG-1")
	require.NoError(t, err)
	assert.Equal(t, "hello", got.Content)
	authorized, ok = whatsapp.MessageEventAuthorized(deviceID, "EDIT-FOREIGN-WRAPPED")
	require.True(t, ok)
	require.False(t, authorized)

	var edits int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM message_edits WHERE original_message_id = ?`, "MSG-1").Scan(&edits))
	assert.Zero(t, edits)
}

func TestCreateMessageEditAllowsOwnAccountAcrossSenderStrings(t *testing.T) {
	db := openTestDB(t)
	repo := NewStorageRepository(db).(*SQLiteRepository)
	require.NoError(t, repo.InitializeSchema())
	deviceID := authzDevice(t)
	ctx := whatsapp.ContextWithDevice(context.Background(), whatsapp.NewDeviceInstance(deviceID, nil, nil))

	require.NoError(t, repo.StoreMessage(&domainChatStorage.Message{
		ID:        "MSG-OWN",
		ChatJID:   "628123456789@s.whatsapp.net",
		DeviceID:  deviceID,
		Sender:    "628000000000@s.whatsapp.net",
		Content:   "original",
		Timestamp: time.Date(2026, time.May, 16, 10, 0, 0, 0, time.UTC),
		IsFromMe:  true,
	}))

	edited := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Chat:     types.NewJID("628123456789", types.DefaultUserServer),
				Sender:   types.NewJID("628999999999", types.DefaultUserServer),
				IsFromMe: true,
			},
			ID:        "EDIT-OWN",
			Timestamp: time.Date(2026, time.May, 16, 10, 5, 0, 0, time.UTC),
		},
		Message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
			Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(),
			Key: &waCommon.MessageKey{
				ID:        editProtoString("MSG-OWN"),
				RemoteJID: editProtoString("628123456789@s.whatsapp.net"),
				FromMe:    editProtoBool(true),
			},
			EditedMessage: &waE2E.Message{Conversation: editProtoString("edited by us")},
		}},
	}
	require.NoError(t, whatsapp.StoreMessageEvent(ctx, repo, edited))

	got, err := repo.GetMessageByIDAndDevice(deviceID, "MSG-OWN")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "edited by us", got.Content)
	authorized, ok := whatsapp.MessageEventAuthorized(deviceID, "EDIT-OWN")
	require.True(t, ok)
	require.True(t, authorized)
}

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()

	db, err := sql.Open(sqlite.DriverName, ":memory:")
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA foreign_keys = ON`); err != nil {
		t.Fatalf("enable foreign keys: %v", err)
	}
	t.Cleanup(func() {
		_ = db.Close()
	})

	return db
}

func editProtoString(value string) *string {
	return &value
}

func editProtoBool(value bool) *bool {
	return &value
}
