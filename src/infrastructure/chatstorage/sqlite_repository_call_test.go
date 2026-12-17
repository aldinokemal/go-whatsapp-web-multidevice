package chatstorage

import (
	"slices"
	"testing"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/stretchr/testify/require"
)

func seedCallRecord(t *testing.T, repo *SQLiteRepository, deviceID, chatJID, messageID, metadata string, timestamp time.Time) {
	t.Helper()
	require.NoError(t, repo.StoreChat(&domainChatStorage.Chat{
		DeviceID:        deviceID,
		JID:             chatJID,
		Name:            chatJID,
		LastMessageTime: timestamp,
	}))
	require.NoError(t, repo.StoreMessage(&domainChatStorage.Message{
		ID:           messageID,
		ChatJID:      chatJID,
		DeviceID:     deviceID,
		Sender:       chatJID,
		Content:      "Incoming call",
		Timestamp:    timestamp,
		MediaType:    "call",
		CallMetadata: metadata,
	}))
}

func TestGetCallRecordsReturnsOnlyCallRowsForDeviceNewestFirst(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	deviceID := "device-a@s.whatsapp.net"
	otherDeviceID := "device-b@s.whatsapp.net"
	chatJID := "628123456789@s.whatsapp.net"
	base := time.Date(2026, time.August, 22, 9, 0, 0, 0, time.UTC)

	seedChatMessage(t, repo, deviceID, chatJID, "text-1", "hello", base)
	seedCallRecord(t, repo, deviceID, chatJID, "call:older", `{"call_id":"older","auto_rejected":false}`, base)
	seedCallRecord(t, repo, deviceID, chatJID, "call:newer", `{"call_id":"newer","auto_rejected":true}`, base.Add(time.Hour))
	seedCallRecord(t, repo, otherDeviceID, chatJID, "call:other-device", `{"call_id":"other"}`, base.Add(2*time.Hour))

	records, total, err := repo.GetCallRecords(&domainChatStorage.CallRecordFilter{
		DeviceID: deviceID,
		Limit:    25,
	})
	require.NoError(t, err)
	require.Equal(t, int64(2), total)
	require.Len(t, records, 2)
	require.Equal(t, "call:newer", records[0].ID)
	require.Equal(t, "call:older", records[1].ID)
	for _, record := range records {
		require.Equal(t, "call", record.MediaType)
		require.Equal(t, deviceID, record.DeviceID)
	}
	require.Equal(t, `{"call_id":"newer","auto_rejected":true}`, records[0].CallMetadata)
}

func TestGetCallRecordsRespectsLimitOffsetAndChatFilter(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	deviceID := "device-a@s.whatsapp.net"
	chatJID := "628123456789@s.whatsapp.net"
	otherChatJID := "628987654321@s.whatsapp.net"
	base := time.Date(2026, time.August, 22, 9, 0, 0, 0, time.UTC)

	seedCallRecord(t, repo, deviceID, chatJID, "call:1", "", base)
	seedCallRecord(t, repo, deviceID, chatJID, "call:2", "", base.Add(time.Hour))
	seedCallRecord(t, repo, deviceID, chatJID, "call:3", "", base.Add(2*time.Hour))
	seedCallRecord(t, repo, deviceID, otherChatJID, "call:4", "", base.Add(3*time.Hour))

	page, total, err := repo.GetCallRecords(&domainChatStorage.CallRecordFilter{
		DeviceID: deviceID,
		Limit:    2,
		Offset:   1,
	})
	require.NoError(t, err)
	require.Equal(t, int64(4), total)
	require.Len(t, page, 2)
	require.Equal(t, "call:3", page[0].ID)
	require.Equal(t, "call:2", page[1].ID)

	filtered, filteredTotal, err := repo.GetCallRecords(&domainChatStorage.CallRecordFilter{
		DeviceID: deviceID,
		ChatJIDs: []string{otherChatJID},
		Limit:    25,
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), filteredTotal)
	require.Len(t, filtered, 1)
	require.Equal(t, "call:4", filtered[0].ID)
}

func TestGetCallRecordsMatchesLIDAndResolvedPhoneRows(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	deviceID := "device-a@s.whatsapp.net"
	lidJID := "111@lid"
	phoneJID := "628123@s.whatsapp.net"
	base := time.Date(2026, time.August, 22, 9, 0, 0, 0, time.UTC)

	// Stored before the LID mapping was known, then after it resolved.
	seedCallRecord(t, repo, deviceID, lidJID, "call:pre-resolution", "", base)
	seedCallRecord(t, repo, deviceID, phoneJID, "call:post-resolution", "", base.Add(time.Hour))
	seedCallRecord(t, repo, deviceID, "628777@s.whatsapp.net", "call:other-chat", "", base.Add(2*time.Hour))

	records, total, err := repo.GetCallRecords(&domainChatStorage.CallRecordFilter{
		DeviceID: deviceID,
		ChatJIDs: []string{lidJID, phoneJID},
		Limit:    1,
	})
	require.NoError(t, err)
	require.Equal(t, int64(2), total)
	require.Len(t, records, 1)
	require.Equal(t, "call:post-resolution", records[0].ID)

	records, _, err = repo.GetCallRecords(&domainChatStorage.CallRecordFilter{
		DeviceID: deviceID,
		ChatJIDs: []string{lidJID, phoneJID},
		Limit:    1,
		Offset:   1,
	})
	require.NoError(t, err)
	require.Len(t, records, 1)
	require.Equal(t, "call:pre-resolution", records[0].ID)
}

func TestGetCallRecordsPaginatesDeterministicallyWithEqualTimestamps(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	deviceID := "device-a@s.whatsapp.net"
	chatJID := "628123456789@s.whatsapp.net"
	same := time.Date(2026, time.August, 22, 9, 0, 0, 0, time.UTC)

	seedCallRecord(t, repo, deviceID, chatJID, "call:1", "", same)
	seedCallRecord(t, repo, deviceID, chatJID, "call:2", "", same)
	seedCallRecord(t, repo, deviceID, chatJID, "call:3", "", same)
	seedCallRecord(t, repo, deviceID, chatJID, "call:4", "", same)
	seedCallRecord(t, repo, deviceID, chatJID, "call:5", "", same)

	page1, total, err := repo.GetCallRecords(&domainChatStorage.CallRecordFilter{
		DeviceID: deviceID,
		Limit:    3,
		Offset:   0,
	})
	require.NoError(t, err)
	require.Equal(t, int64(5), total)
	require.Len(t, page1, 3)

	page2, total, err := repo.GetCallRecords(&domainChatStorage.CallRecordFilter{
		DeviceID: deviceID,
		Limit:    3,
		Offset:   3,
	})
	require.NoError(t, err)
	require.Equal(t, int64(5), total)
	require.Len(t, page2, 2)

	var ids []string
	for _, record := range slices.Concat(page1, page2) {
		ids = append(ids, record.ID)
	}
	require.Equal(t, []string{"call:5", "call:4", "call:3", "call:2", "call:1"}, ids)
}

func TestGetCallRecordsRequiresDeviceID(t *testing.T) {
	repo := newTestSQLiteRepository(t)

	_, _, err := repo.GetCallRecords(&domainChatStorage.CallRecordFilter{Limit: 25})
	require.Error(t, err)

	_, _, err = repo.GetCallRecords(nil)
	require.Error(t, err)
}

func TestGetCallRecordsBreaksSameIDTieByChat(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	now := time.Date(2026, time.December, 8, 10, 0, 0, 0, time.UTC)
	for _, chat := range []string{"chat-b", "chat-a"} {
		seedCallRecord(t, repo, "device", chat, "same-call", "", now)
	}
	for i, chat := range []string{"chat-a", "chat-b"} {
		page, total, err := repo.GetCallRecords(&domainChatStorage.CallRecordFilter{DeviceID: "device", Limit: 1, Offset: i})
		require.NoError(t, err)
		require.EqualValues(t, 2, total)
		require.Len(t, page, 1)
		require.Equal(t, chat, page[0].ChatJID)
	}
}
