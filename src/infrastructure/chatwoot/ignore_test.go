package chatwoot

import (
	"context"
	"errors"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

type ignoreFilterRepo struct {
	chatwootSyncChatRepo
	filters []*domainChatStorage.MessageFilter
}

func (r *ignoreFilterRepo) GetMessages(filter *domainChatStorage.MessageFilter) ([]*domainChatStorage.Message, error) {
	r.filters = append(r.filters, filter)
	return nil, nil
}

type failingLIDs struct{ store.LIDStore }

func (failingLIDs) GetLIDForPN(context.Context, types.JID) (types.JID, error) {
	return types.JID{}, errors.New("database is locked")
}

func (failingLIDs) GetPNForLID(context.Context, types.JID) (types.JID, error) {
	return types.JID{}, errors.New("database is locked")
}

// The global and device lists reach the message query, each contact under both
// of its addresses, and an ignored chat is not read at all.
func TestSyncHistoryIgnoresDeviceListSenders(t *testing.T) {
	previous := config.ChatwootIgnoreJids
	t.Cleanup(func() { config.ChatwootIgnoreJids = previous })
	config.ChatwootIgnoreJids = []string{"999@lid"}

	pn, lid := types.NewJID("628111", types.DefaultUserServer), types.NewJID("111", types.HiddenUserServer)
	client := whatsmeow.NewClient(&store.Device{LIDs: syncTestLIDs{pnToLID: map[types.JID]types.JID{pn: lid}}}, nil)
	repo := &ignoreFilterRepo{chatwootSyncChatRepo: chatwootSyncChatRepo{chats: []*domainChatStorage.Chat{{JID: "120@g.us"}, {JID: "121@g.us"}}}}
	opts := SyncOptions{DaysLimit: 1, IncludeGroups: true, MaxMessagesPerChat: 5, IgnoreJids: []string{pn.String(), "121@g.us"}}

	_, err := NewSyncService(&Client{}, repo).SyncHistory(t.Context(), "dev", client, opts)
	require.NoError(t, err)
	require.Len(t, repo.filters, 1)
	require.Equal(t, "120@g.us", repo.filters[0].ChatJID)
	require.Equal(t, []string{"999@lid", pn.String(), lid.String(), "121@g.us"}, repo.filters[0].IgnoreSenders)

	// What a failed lookup would have hidden must not be imported.
	client.Store.LIDs = failingLIDs{}
	_, err = NewSyncService(&Client{}, repo).SyncHistory(t.Context(), "dev", client, opts)
	require.ErrorContains(t, err, "database is locked")
	require.Len(t, repo.filters, 1)
}
