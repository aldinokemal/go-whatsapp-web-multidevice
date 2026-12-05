package usecase

import (
	"context"
	"testing"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

type stubChatSettingsStore struct {
	store.ChatSettingsStore
	settings map[types.JID]types.LocalChatSettings
}

func (s stubChatSettingsStore) GetChatSettings(_ context.Context, chat types.JID) (types.LocalChatSettings, error) {
	return s.settings[chat], nil
}

type stubLIDStore struct {
	store.LIDStore
	pnToLID map[types.JID]types.JID
}

func (s stubLIDStore) GetLIDForPN(_ context.Context, pn types.JID) (types.JID, error) {
	return s.pnToLID[pn], nil
}

func TestResolveChatArchivedReadsDirectAndLIDSettings(t *testing.T) {
	directJID := types.NewJID("0", types.DefaultUserServer)
	pnJID := types.NewJID("5491100000013", types.DefaultUserServer)
	lidJID := types.NewJID("10000000000013", types.HiddenUserServer)

	client := &whatsmeow.Client{
		Store: &store.Device{
			ChatSettings: stubChatSettingsStore{settings: map[types.JID]types.LocalChatSettings{
				directJID: {Found: true, Archived: true},
				lidJID:    {Found: true, Archived: true},
			}},
			LIDs: stubLIDStore{pnToLID: map[types.JID]types.JID{pnJID: lidJID}},
		},
	}

	if !resolveChatArchived(context.Background(), client, &domainChatStorage.Chat{JID: directJID.String(), Archived: false}) {
		t.Fatal("expected direct JID archived setting to be true")
	}
	if !resolveChatArchived(context.Background(), client, &domainChatStorage.Chat{JID: pnJID.String(), Archived: false}) {
		t.Fatal("expected PN archived setting mapped via LID to be true")
	}
	if resolveChatArchived(context.Background(), client, &domainChatStorage.Chat{JID: "5491100000001@s.whatsapp.net", Archived: false}) {
		t.Fatal("expected unknown chat to fall back to stored Archived=false")
	}
	if !resolveChatArchived(context.Background(), nil, &domainChatStorage.Chat{JID: "5491100000001@s.whatsapp.net", Archived: true}) {
		t.Fatal("expected nil client to fall back to stored Archived=true")
	}
}
