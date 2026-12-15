package whatsapp

import (
	"context"
	"testing"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"
)

type nameContactsSpy struct {
	store.ContactStore
	contacts map[types.JID]types.ContactInfo
}

func (s nameContactsSpy) GetContact(_ context.Context, jid types.JID) (types.ContactInfo, error) {
	return s.contacts[jid], nil
}

func (s nameContactsSpy) GetAllContacts(_ context.Context) (map[types.JID]types.ContactInfo, error) {
	return s.contacts, nil
}

func historyNameTestDevice(t *testing.T, peer types.JID, contact types.ContactInfo) (*whatsmeow.Client, context.Context) {
	account := types.NewJID("15551230000", types.DefaultUserServer)
	contacts := nameContactsSpy{contacts: map[types.JID]types.ContactInfo{peer: contact}}
	client := &whatsmeow.Client{Store: &store.Device{ID: &account, Contacts: contacts}}
	return client, ContextWithDevice(t.Context(), NewDeviceInstance("sales", client, nil))
}

func TestConversationChatNamePrefersContactOverDisplayName(t *testing.T) {
	jid := types.NewJID("5491137991166", types.DefaultUserServer)
	spy := nameContactsSpy{contacts: map[types.JID]types.ContactInfo{
		jid: {Found: true, FullName: "Tuty Rivelli"},
	}}
	resolver := newChatDisplayNameResolver(spy, nil)

	// The owner's own push name arriving as a conversation DisplayName is the
	// case that leaves unrelated chats all named after the account owner.
	if got := resolver.PrivateChatName(context.Background(), jid, "", "Adrian"); got != "Tuty Rivelli" {
		t.Fatalf("owner push name won over the contact: got %q", got)
	}
	// An empty DisplayName is what leaves a bare phone number as the chat name.
	if got := resolver.PrivateChatName(context.Background(), jid, "", ""); got != "Tuty Rivelli" {
		t.Fatalf("empty display name did not fall back to the contact: got %q", got)
	}
}

func TestConversationChatNameKeepsDisplayNameWhenContactUnknown(t *testing.T) {
	jid := types.NewJID("5491100000000", types.DefaultUserServer)
	resolver := newChatDisplayNameResolver(nameContactsSpy{contacts: map[types.JID]types.ContactInfo{}}, nil)

	if got := resolver.PrivateChatName(context.Background(), jid, "", "Some Label"); got != "Some Label" {
		t.Fatalf("discarded the display name with no contact to replace it: got %q", got)
	}
}

func TestConversationChatNameWithoutResolver(t *testing.T) {
	jid := types.NewJID("5491100000000", types.DefaultUserServer)
	if got := (*ChatDisplayNameResolver)(nil).PrivateChatName(context.Background(), jid, "", "Some Label"); got != "Some Label" {
		t.Fatalf("nil resolver should be a no-op: got %q", got)
	}
}

func TestPushNameSyncKeepsSavedContactName(t *testing.T) {
	originalLog := log
	log = waLog.Noop
	t.Cleanup(func() { log = originalLog })
	peer := types.NewJID("15551230001", types.DefaultUserServer)
	client, ctx := historyNameTestDevice(t, peer, types.ContactInfo{FullName: "Jane Doe"})
	repo := &historyMessageBatchRepoSpy{existingChat: &domainChatStorage.Chat{JID: peer.String(), Name: "Jane Doe"}}
	data := &waHistorySync.HistorySync{Pushnames: []*waHistorySync.Pushname{{ID: proto.String(peer.String()), Pushname: proto.String("janed")}}}
	if err := processPushNames(ctx, data, repo, client); err != nil {
		t.Fatal(err)
	}
	if repo.existingChat.Name != "Jane Doe" {
		t.Fatalf("stored name after push-name sync = %q", repo.existingChat.Name)
	}
}

// historyChatNameRepoSpy models the repository's device-scoped name fallback.
type historyChatNameRepoSpy struct {
	*historyMessageBatchRepoSpy
	storedName string
	filled     chan string
}

func (r *historyChatNameRepoSpy) GetChatByDevice(_, jid string) (*domainChatStorage.Chat, error) {
	if r.existingChat != nil {
		return r.existingChat, nil
	}
	if r.storedName != "" {
		return &domainChatStorage.Chat{JID: jid, Name: r.storedName}, nil
	}
	return nil, nil
}

func (r *historyChatNameRepoSpy) FillGroupSubject(deviceID, jid, subject string) error {
	r.filled <- deviceID + "|" + jid + "|" + subject
	return nil
}

func TestHistorySyncPrivateChatNamePriority(t *testing.T) {
	originalLog := log
	log = waLog.Noop
	t.Cleanup(func() { log = originalLog })
	peer := types.NewJID("15551230001", types.DefaultUserServer)
	data := historySyncWithContextMessage(waHistorySync.HistorySync_RECENT, peer.String(), &waE2E.Message{Conversation: proto.String("hello")})
	data.Conversations[0].Name = proto.String("Not a private chat label")
	data.Conversations[0].DisplayName = proto.String("Account Owner")
	for _, tc := range []struct {
		name, stored string
		contact      types.ContactInfo
		want         string
	}{
		{"stored push name before business name", "Bob WA", types.ContactInfo{BusinessName: "Bob Shop"}, "Bob WA"},
		{"saved contact before stored push name", "Bob WA", types.ContactInfo{FullName: "Bob Smith"}, "Bob Smith"},
		{"business name before conversation label", "", types.ContactInfo{BusinessName: "Bob Shop"}, "Bob Shop"},
		{"conversation label as last resort", "", types.ContactInfo{}, "Account Owner"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, ctx := historyNameTestDevice(t, peer, tc.contact)
			repo := &historyChatNameRepoSpy{historyMessageBatchRepoSpy: &historyMessageBatchRepoSpy{}, storedName: tc.stored}
			if err := processConversationMessages(ctx, data, repo, client); err != nil {
				t.Fatal(err)
			}
			if repo.lastStoredChat == nil || repo.lastStoredChat.Name != tc.want {
				t.Fatalf("persisted chat = %+v, want name %q", repo.lastStoredChat, tc.want)
			}
		})
	}
}

func TestHistorySyncPersistsGroupSubjectInChatName(t *testing.T) {
	originalLog := log
	log = waLog.Noop
	t.Cleanup(func() { log = originalLog })
	client, ctx := groupNameTestDevice(t, "15550000991")
	originalFetch := fetchGroupInfoFn
	requests := make(chan types.JID, 1)
	var releaseFetch chan struct{}
	fetchGroupInfoFn = func(_ context.Context, gotClient *whatsmeow.Client, jid types.JID) (*types.GroupInfo, error) {
		if gotClient != client {
			t.Error("group info fetched from the wrong device")
		}
		requests <- jid
		select {
		case <-releaseFetch:
		case <-time.After(2 * time.Second):
			t.Error("group lookup blocked history storage")
		}
		return &types.GroupInfo{JID: jid, GroupName: types.GroupName{Name: "Fetched subject"}}, nil
	}
	t.Cleanup(func() { fetchGroupInfoFn = originalFetch })

	for _, tc := range []struct {
		name, id, subject, displayName, storedName, want string
		fetches                                          int
		syncType                                         waHistorySync.HistorySync_HistorySyncType
	}{
		{"initial sync uses name alone", "101", " Family ", "", "", "Family", 0, waHistorySync.HistorySync_INITIAL_BOOTSTRAP},
		{"name beats display name", "102", "Family", "Other", "Group 102", "Family", 0, waHistorySync.HistorySync_RECENT},
		{"display name replaces placeholder", "120363000000009901", " ", "History subject", "", "History subject", 0, waHistorySync.HistorySync_RECENT},
		{"display name replaces saved placeholder", "120363000000009905", "", "History subject", "Group 120363000000009905", "History subject", 0, waHistorySync.HistorySync_ON_DEMAND},
		{"stored name survives on demand", "120363000000009902", "Old subject", "History subject", "Saved subject", "Saved subject", 0, waHistorySync.HistorySync_ON_DEMAND},
		{"missing display name fetches subject", "120363000000009903", "", "", "", "Group 120363000000009903", 1, waHistorySync.HistorySync_RECENT},
		{"numeric fallback retries", "120363000000009906", "", "120363000000009906", "", "Group 120363000000009906", 1, waHistorySync.HistorySync_RECENT},
		{"JID fallback retries", "120363000000009907", "", "120363000000009907@g.us", "", "Group 120363000000009907", 1, waHistorySync.HistorySync_RECENT},
		{"history heals saved raw ID", "120363000000009908", "120363000000009908", "History subject", "120363000000009908@g.us", "History subject", 0, waHistorySync.HistorySync_RECENT},
		{"stored name needs no fetch", "120363000000009904", "", "", "Saved subject", "Saved subject", 0, waHistorySync.HistorySync_RECENT},
	} {
		t.Run(tc.name, func(t *testing.T) {
			releaseFetch = make(chan struct{})
			jid := types.NewJID(tc.id, types.GroupServer)
			repo := &historyChatNameRepoSpy{historyMessageBatchRepoSpy: &historyMessageBatchRepoSpy{}, storedName: tc.storedName, filled: make(chan string, 1)}
			t.Cleanup(func() { invalidateCachedGroupName(groupNameCacheDeviceID(client), jid.String()) })
			if tc.syncType == waHistorySync.HistorySync_ON_DEMAND {
				repo.existingChat = &domainChatStorage.Chat{DeviceID: client.Store.ID.ToNonAD().String(), JID: jid.String(), Name: tc.storedName, LastMessageTime: time.Now().Add(time.Hour), Archived: true}
			}
			stamp := uint64(time.Now().Unix())
			data := &waHistorySync.HistorySync{SyncType: &tc.syncType, Conversations: []*waHistorySync.Conversation{{
				ID: proto.String(jid.String()), Name: proto.String(tc.subject), DisplayName: proto.String(tc.displayName),
				Messages: []*waHistorySync.HistorySyncMsg{{Message: &waWeb.WebMessageInfo{
					Key:     &waCommon.MessageKey{ID: proto.String("message-1"), Participant: proto.String("15550000992@s.whatsapp.net")},
					Message: &waE2E.Message{Conversation: proto.String("hello")}, MessageTimestamp: &stamp,
				}}},
			}}}
			if err := processConversationMessages(ctx, data, repo, client); err != nil {
				t.Fatal(err)
			}
			if repo.lastStoredChat == nil || repo.lastStoredChat.Name != tc.want {
				t.Fatalf("persisted chat = %+v, want name %q", repo.lastStoredChat, tc.want)
			}
			if tc.fetches == 1 {
				select {
				case fetched := <-requests:
					if fetched != jid {
						t.Fatalf("requested %s, want %s", fetched, jid)
					}
				case <-time.After(time.Second):
					t.Fatal("missing lookup after storing placeholder")
				}
				close(releaseFetch)
				select {
				case filled := <-repo.filled:
					if want := groupNameCacheDeviceID(client) + "|" + jid.String() + "|Fetched subject"; filled != want {
						t.Fatalf("filled %q, want %q", filled, want)
					}
				case <-time.After(time.Second):
					t.Fatal("subject not filled after fetch")
				}
			} else {
				if _, reserved := groupNameCache.Load(groupNameCacheKey{groupNameCacheDeviceID(client), jid.String()}); reserved {
					t.Fatal("unexpected lookup reservation")
				}
			}
			if tc.syncType == waHistorySync.HistorySync_ON_DEMAND && (!repo.lastStoredChat.Archived || !repo.lastStoredChat.LastMessageTime.Equal(repo.existingChat.LastMessageTime)) {
				t.Fatalf("on-demand chat metadata changed: %+v", repo.lastStoredChat)
			}
		})
	}
}

// Private contact resolution must leave group and newsletter labels alone.
func TestConversationChatNameKeepsDisplayNameForGroupAndNewsletter(t *testing.T) {
	resolver := newChatDisplayNameResolver(nameContactsSpy{contacts: map[types.JID]types.ContactInfo{}}, nil)

	for _, tc := range []struct {
		name        string
		jid         types.JID
		displayName string
	}{
		{"group", types.NewJID("120363012345678901", types.GroupServer), "Family Group"},
		{"newsletter", types.NewJID("120363111111111111", types.NewsletterServer), "Tech Channel"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := resolver.PrivateChatName(context.Background(), tc.jid, "", tc.displayName)
			if got != tc.displayName {
				t.Fatalf("expected %q to be kept for %s, got %q", tc.displayName, tc.jid, got)
			}
		})
	}
}
