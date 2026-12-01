package chatstorage

import (
	"testing"
	"time"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/stretchr/testify/require"
)

func TestHistoryBatchPreservesEditedCaption(t *testing.T) {
	repo := NewStorageRepository(openTestDB(t))
	require.NoError(t, repo.InitializeSchema())
	edited := domain.Message{DeviceID: "account-a", ChatJID: "15550000111@s.whatsapp.net", ID: "photo",
		Content: "edited", MediaType: "image", Sender: "sender", Timestamp: time.Unix(1700000000, 0)}
	other := edited
	other.DeviceID = "account-b"
	require.NoError(t, repo.StoreMessage(&edited))
	require.NoError(t, repo.StoreMessage(&other))
	require.NoError(t, repo.StoreMessageEdit(&domain.MessageEdit{
		DeviceID: edited.DeviceID, ChatJID: edited.ChatJID, OriginalMessageID: edited.ID,
		EditEventID: "edit", Editor: edited.Sender, NewContent: "edited", EditedAt: edited.Timestamp.Add(time.Minute),
	}))
	edited.Content, other.Content = "history caption", "second account caption"
	require.NoError(t, repo.StoreMessagesBatch([]*domain.Message{&edited, &other}))
	got, err := repo.GetMessageByIDChatAndDevice(edited.DeviceID, edited.ChatJID, edited.ID)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, "edited", got.Content)
	got, err = repo.GetMessageByIDChatAndDevice(other.DeviceID, other.ChatJID, other.ID)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, "second account caption", got.Content)
}
