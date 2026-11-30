package chatstorage

import (
	"testing"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLabelRoundTripAndIsolation(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	deviceA, deviceB := "device-a@s.whatsapp.net", "device-b@s.whatsapp.net"
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	require.NoError(t, repo.UpsertLabel(&domainChatStorage.Label{
		DeviceID: deviceA, ID: "5", Name: "Family", Color: 3, Type: "CUSTOM", OrderIndex: 1, Active: true, UpdatedAt: at,
	}))
	require.NoError(t, repo.UpsertLabel(&domainChatStorage.Label{DeviceID: deviceA, ID: "5", Name: "Family 2", Color: 4, Type: "CUSTOM", Active: true, UpdatedAt: at}))
	require.NoError(t, repo.UpsertLabel(&domainChatStorage.Label{DeviceID: deviceB, ID: "5", Name: "Other device", Active: true}))

	got, err := repo.GetLabel(deviceA, "5")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "Family 2", got.Name)
	assert.Equal(t, int32(4), got.Color)
	assert.Equal(t, "CUSTOM", got.Type)
	assert.True(t, got.Active)
	assert.True(t, got.UpdatedAt.Equal(at))

	missing, err := repo.GetLabel(deviceA, "404")
	require.NoError(t, err)
	assert.Nil(t, missing)

	labels, err := repo.GetLabels(deviceA)
	require.NoError(t, err)
	require.Len(t, labels, 1, "labels leaked across devices")

	_, err = repo.GetLabels("")
	require.Error(t, err)
}

func TestSetLabelChatAddsAndRemoves(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	device := "device-a@s.whatsapp.net"

	require.NoError(t, repo.SetLabelChat(device, "5", "628111@s.whatsapp.net", true, time.Time{}))
	require.NoError(t, repo.SetLabelChat(device, "5", "628111@s.whatsapp.net", true, time.Time{}))
	require.NoError(t, repo.SetLabelChat(device, "5", "628222@s.whatsapp.net", true, time.Time{}))
	require.NoError(t, repo.SetLabelChat("device-b@s.whatsapp.net", "5", "628333@s.whatsapp.net", true, time.Time{}))
	require.NoError(t, repo.SetLabelChat(device, "5", "628222@s.whatsapp.net", false, time.Time{}))

	chats, err := repo.GetLabelChats(device)
	require.NoError(t, err)
	require.Len(t, chats, 1)
	assert.Equal(t, "5", chats[0].LabelID)
	assert.Equal(t, "628111@s.whatsapp.net", chats[0].ChatJID)

	require.Error(t, repo.SetLabelChat(device, "", "628111@s.whatsapp.net", true, time.Time{}))
}

func TestReplaceLabelsKeepsOtherDevices(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	deviceA, deviceB := "device-a@s.whatsapp.net", "device-b@s.whatsapp.net"

	require.NoError(t, repo.UpsertLabel(&domainChatStorage.Label{DeviceID: deviceA, ID: "1", Name: "Stale", Active: true}))
	require.NoError(t, repo.SetLabelChat(deviceA, "1", "628111@s.whatsapp.net", true, time.Time{}))
	require.NoError(t, repo.UpsertLabel(&domainChatStorage.Label{DeviceID: deviceB, ID: "1", Name: "Kept", Active: true}))
	require.NoError(t, repo.SetLabelChat(deviceB, "1", "628999@s.whatsapp.net", true, time.Time{}))

	require.NoError(t, repo.ReplaceLabels(deviceA,
		[]*domainChatStorage.Label{{ID: "2", Name: "Fresh", Active: true}},
		[]*domainChatStorage.LabelChat{{LabelID: "2", ChatJID: "628222@s.whatsapp.net"}},
	))

	labels, err := repo.GetLabels(deviceA)
	require.NoError(t, err)
	require.Len(t, labels, 1)
	assert.Equal(t, "2", labels[0].ID)
	assert.Equal(t, deviceA, labels[0].DeviceID)
	chats, err := repo.GetLabelChats(deviceA)
	require.NoError(t, err)
	require.Len(t, chats, 1)
	assert.Equal(t, "628222@s.whatsapp.net", chats[0].ChatJID)

	other, err := repo.GetLabels(deviceB)
	require.NoError(t, err)
	require.Len(t, other, 1)
	assert.Equal(t, "Kept", other[0].Name)
	otherChats, err := repo.GetLabelChats(deviceB)
	require.NoError(t, err)
	require.Len(t, otherChats, 1)
}

func TestDeviceCleanupRemovesLabels(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	deviceA, deviceB := "device-a@s.whatsapp.net", "device-b@s.whatsapp.net"
	for _, device := range []string{deviceA, deviceB} {
		require.NoError(t, repo.UpsertLabel(&domainChatStorage.Label{DeviceID: device, ID: "1", Name: "Paid", Active: true}))
		require.NoError(t, repo.SetLabelChat(device, "1", "628111@s.whatsapp.net", true, time.Time{}))
	}

	require.NoError(t, repo.DeleteDeviceData(deviceA))
	labels, err := repo.GetLabels(deviceA)
	require.NoError(t, err)
	assert.Empty(t, labels)
	chats, err := repo.GetLabelChats(deviceA)
	require.NoError(t, err)
	assert.Empty(t, chats)
	labels, err = repo.GetLabels(deviceB)
	require.NoError(t, err)
	assert.Len(t, labels, 1)

	require.NoError(t, repo.TruncateAllChats())
	labels, err = repo.GetLabels(deviceB)
	require.NoError(t, err)
	assert.Empty(t, labels)
	chats, err = repo.GetLabelChats(deviceB)
	require.NoError(t, err)
	assert.Empty(t, chats)
}

func TestDeletingLabelDropsItsChats(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	device := "device-a@s.whatsapp.net"
	require.NoError(t, repo.UpsertLabel(&domainChatStorage.Label{DeviceID: device, ID: "1", Name: "Paid", Active: true}))
	require.NoError(t, repo.UpsertLabel(&domainChatStorage.Label{DeviceID: device, ID: "2", Name: "Lead", Active: true}))
	require.NoError(t, repo.SetLabelChat(device, "1", "628111@s.whatsapp.net", true, time.Time{}))
	require.NoError(t, repo.SetLabelChat(device, "2", "628222@s.whatsapp.net", true, time.Time{}))

	require.NoError(t, repo.UpsertLabel(&domainChatStorage.Label{DeviceID: device, ID: "1", Name: "Paid", Deleted: true}))

	got, err := repo.GetLabel(device, "1")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.True(t, got.Deleted)
	chats, err := repo.GetLabelChats(device)
	require.NoError(t, err)
	require.Len(t, chats, 1, "a reused label ID must not inherit old chats")
	assert.Equal(t, "2", chats[0].LabelID)
}

func TestLabelWritesKeepTheNewestState(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	device := "device-a@s.whatsapp.net"
	older := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	newer := older.Add(time.Second)

	// Echo B (newer) is applied before echo A (older).
	require.NoError(t, repo.UpsertLabel(&domainChatStorage.Label{DeviceID: device, ID: "7", Name: "Renamed", Color: 5, Active: true, UpdatedAt: newer}))
	require.NoError(t, repo.UpsertLabel(&domainChatStorage.Label{DeviceID: device, ID: "7", Name: "Old", Color: 1, Active: true, UpdatedAt: older}))
	got, err := repo.GetLabel(device, "7")
	require.NoError(t, err)
	assert.Equal(t, "Renamed", got.Name)
	assert.Equal(t, int32(5), got.Color)

	// The same write again (the echo of an API edit) is applied.
	require.NoError(t, repo.UpsertLabel(&domainChatStorage.Label{DeviceID: device, ID: "7", Name: "Echo", Color: 5, Active: true, UpdatedAt: newer}))
	got, err = repo.GetLabel(device, "7")
	require.NoError(t, err)
	assert.Equal(t, "Echo", got.Name)

	// A removal followed by a delayed older add keeps the chat out.
	chat := "628111@s.whatsapp.net"
	require.NoError(t, repo.SetLabelChat(device, "7", chat, false, newer))
	require.NoError(t, repo.SetLabelChat(device, "7", chat, true, older))
	chats, err := repo.GetLabelChats(device)
	require.NoError(t, err)
	assert.Empty(t, chats)

	// A newer add after the removal brings it back.
	require.NoError(t, repo.SetLabelChat(device, "7", chat, true, newer.Add(time.Second)))
	chats, err = repo.GetLabelChats(device)
	require.NoError(t, err)
	require.Len(t, chats, 1)
	assert.Equal(t, chat, chats[0].ChatJID)
}

func TestSetLabelChatDropsAddsOlderThanTheLabelDeletion(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	device := "device-a@s.whatsapp.net"
	deletedAt := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	require.NoError(t, repo.UpsertLabel(&domainChatStorage.Label{DeviceID: device, ID: "8", Name: "Gone", Deleted: true, UpdatedAt: deletedAt}))
	require.NoError(t, repo.SetLabelChat(device, "8", "628111@s.whatsapp.net", true, deletedAt.Add(-time.Second)))
	require.NoError(t, repo.SetLabelChat(device, "8", "628222@s.whatsapp.net", true, deletedAt))

	chats, err := repo.GetLabelChats(device)
	require.NoError(t, err)
	assert.Empty(t, chats)
}

func TestReplaceLabelsSkipsChatsOfDeletedLabels(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	device := "device-a@s.whatsapp.net"
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	require.NoError(t, repo.ReplaceLabels(device,
		[]*domainChatStorage.Label{
			{ID: "1", Name: "Kept", Active: true, UpdatedAt: at},
			{ID: "2", Name: "Gone", Deleted: true, UpdatedAt: at},
		},
		[]*domainChatStorage.LabelChat{
			{LabelID: "1", ChatJID: "628111@s.whatsapp.net", UpdatedAt: at},
			{LabelID: "2", ChatJID: "628222@s.whatsapp.net", UpdatedAt: at},
		},
	))

	chats, err := repo.GetLabelChats(device)
	require.NoError(t, err)
	require.Len(t, chats, 1)
	assert.Equal(t, "1", chats[0].LabelID)
}

func TestReplaceLabelsKeepsRemovalOrdering(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	device := "device-a@s.whatsapp.net"
	chat := "628111@s.whatsapp.net"
	added := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	removedAt := added.Add(time.Second)

	// Remove, then resync with a snapshot that carries the removal.
	require.NoError(t, repo.SetLabelChat(device, "1", chat, false, removedAt))
	require.NoError(t, repo.ReplaceLabels(device,
		[]*domainChatStorage.Label{{ID: "1", Name: "Leads", Active: true, UpdatedAt: added}},
		[]*domainChatStorage.LabelChat{{LabelID: "1", ChatJID: chat, UpdatedAt: removedAt, Removed: true}},
	))

	// The delayed echo of the older add arrives after the resync.
	require.NoError(t, repo.SetLabelChat(device, "1", chat, true, added))
	chats, err := repo.GetLabelChats(device)
	require.NoError(t, err)
	assert.Empty(t, chats)
}

func TestReplaceLabelsKeepsStoredRemovals(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	device := "device-a@s.whatsapp.net"
	chat := "628111@s.whatsapp.net"
	added := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	// Remove, then resync with a snapshot that omits the removal.
	require.NoError(t, repo.SetLabelChat(device, "1", chat, false, added.Add(time.Second)))
	require.NoError(t, repo.ReplaceLabels(device,
		[]*domainChatStorage.Label{{ID: "1", Name: "Leads", Active: true, UpdatedAt: added}},
		nil,
	))

	// The delayed echo of the older add arrives after the resync.
	require.NoError(t, repo.SetLabelChat(device, "1", chat, true, added))
	chats, err := repo.GetLabelChats(device)
	require.NoError(t, err)
	assert.Empty(t, chats)
}
