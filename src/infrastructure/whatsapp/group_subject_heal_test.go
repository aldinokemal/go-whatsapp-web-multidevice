package whatsapp

import (
	"context"
	"sync"
	"testing"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"
)

// WhatsApp sends a synced group's subject in Conversation.Name; DisplayName is empty.
func TestHistorySyncReadsGroupSubjectFromConversationName(t *testing.T) {
	originalLog := log
	log = waLog.Noop
	t.Cleanup(func() { log = originalLog })
	client, ctx := groupNameTestDevice(t, "15550000993")
	originalFetch := fetchGroupInfoFn
	fetchGroupInfoFn = func(context.Context, *whatsmeow.Client, types.JID) (*types.GroupInfo, error) {
		t.Error("synced subject should need no group lookup")
		return nil, nil
	}
	t.Cleanup(func() { fetchGroupInfoFn = originalFetch })

	jid := types.NewJID("120363000000009931", types.GroupServer)
	t.Cleanup(func() { invalidateCachedGroupName(groupNameCacheDeviceID(client), jid.String()) })
	repo := &historyChatNameRepoSpy{historyMessageBatchRepoSpy: &historyMessageBatchRepoSpy{}, filled: make(chan string, 1)}
	syncType := waHistorySync.HistorySync_INITIAL_BOOTSTRAP
	stamp := uint64(time.Now().Unix())
	data := &waHistorySync.HistorySync{SyncType: &syncType, Conversations: []*waHistorySync.Conversation{{
		ID: proto.String(jid.String()), Name: proto.String("  Synced subject "),
		Messages: []*waHistorySync.HistorySyncMsg{{Message: &waWeb.WebMessageInfo{
			Key:     &waCommon.MessageKey{ID: proto.String("message-1"), Participant: proto.String("15550000994@s.whatsapp.net")},
			Message: &waE2E.Message{Conversation: proto.String("hello")}, MessageTimestamp: &stamp,
		}}},
	}}}
	if err := processConversationMessages(ctx, data, repo, client); err != nil {
		t.Fatal(err)
	}
	if repo.lastStoredChat == nil || repo.lastStoredChat.Name != "Synced subject" {
		t.Fatalf("persisted chat = %+v, want the synced subject", repo.lastStoredChat)
	}
	if _, reserved := groupNameCache.Load(groupNameCacheKey{groupNameCacheDeviceID(client), jid.String()}); reserved {
		t.Fatal("unexpected lookup reservation")
	}
}

func TestHistoryConversationLabel(t *testing.T) {
	group := types.NewJID("120363000000009932", types.GroupServer)
	private := types.NewJID("15550000995", types.DefaultUserServer)
	for _, tc := range []struct {
		name string
		jid  types.JID
		conv *waHistorySync.Conversation
		want string
	}{
		{"group subject", group, &waHistorySync.Conversation{Name: proto.String("Subject"), DisplayName: proto.String("Label")}, "Subject"},
		{"group without subject keeps display name", group, &waHistorySync.Conversation{Name: proto.String(" "), DisplayName: proto.String("Label")}, "Label"},
		{"private chat ignores Name", private, &waHistorySync.Conversation{Name: proto.String("Subject"), DisplayName: proto.String("Label")}, "Label"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := historyConversationLabel(tc.conv, tc.jid); got != tc.want {
				t.Fatalf("label = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestJoinedGroupRecordsSubject(t *testing.T) {
	client, ctx := groupNameTestDevice(t, "15550000996")
	jid := types.NewJID("120363000000009933", types.GroupServer)
	deviceID := groupNameCacheDeviceID(client)
	t.Cleanup(func() { invalidateCachedGroupName(deviceID, jid.String()) })

	recordJoinedGroupSubject(ctx, &events.JoinedGroup{GroupInfo: types.GroupInfo{JID: jid, GroupName: types.GroupName{Name: "New group"}}}, client)
	if name, ok := getCachedGroupName(deviceID, jid.String()); !ok || name != "New group" {
		t.Fatalf("cached subject = %q, %v", name, ok)
	}

	other := types.NewJID("120363000000009934", types.GroupServer)
	recordJoinedGroupSubject(ctx, &events.JoinedGroup{GroupInfo: types.GroupInfo{JID: other}}, client)
	if _, ok := getCachedGroupName(deviceID, other.String()); ok {
		t.Fatal("an empty subject was cached")
	}
}

type healRepoSpy struct {
	domainChatStorage.IChatStorageRepository
	mu           sync.Mutex
	placeholders []string
	filled       map[string]string
	lists        int
}

func (r *healRepoSpy) ListPlaceholderGroupChats(string) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lists++
	var out []string
	for _, jid := range r.placeholders {
		if _, done := r.filled[jid]; !done {
			out = append(out, jid)
		}
	}
	return out, nil
}

func (r *healRepoSpy) FillGroupSubject(_, jid, subject string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.filled[jid] = subject
	return nil
}

func (r *healRepoSpy) listCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lists
}

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestGroupSubjectHealFillsPlaceholdersFromJoinedGroups(t *testing.T) {
	originalDelay, originalInterval, originalJoined := groupHealDelay, groupHealMinInterval, getJoinedGroupsFn
	groupHealDelay, groupHealMinInterval = 10*time.Millisecond, 0
	client, _ := groupNameTestDevice(t, "15550000997")
	deviceID := groupNameCacheDeviceID(client)
	var mu sync.Mutex
	requests := 0
	getJoinedGroupsFn = func(_ context.Context, got *whatsmeow.Client) ([]*types.GroupInfo, error) {
		if got != client {
			t.Error("joined groups requested from the wrong device")
		}
		mu.Lock()
		requests++
		mu.Unlock()
		return []*types.GroupInfo{
			{JID: types.NewJID("101", types.GroupServer), GroupName: types.GroupName{Name: "Book club"}},
			{JID: types.NewJID("102", types.GroupServer)}, // no subject set
			{JID: types.NewJID("104", types.GroupServer), GroupName: types.GroupName{Name: "Already named"}},
		}, nil
	}
	t.Cleanup(func() {
		groupHealDelay, groupHealMinInterval, getJoinedGroupsFn = originalDelay, originalInterval, originalJoined
		groupHeals.Delete(deviceID)
	})
	repo := &healRepoSpy{placeholders: []string{"101@g.us", "102@g.us", "103@g.us"}, filled: map[string]string{}}

	// A burst of triggers costs one request.
	for range 5 {
		scheduleGroupSubjectHeal(client, repo, "")
	}
	waitFor(t, "first pass", func() bool { return repo.listCount() == 1 && !healScheduled(deviceID) })
	mu.Lock()
	if requests != 1 {
		t.Fatalf("joined-groups requests = %d, want 1", requests)
	}
	mu.Unlock()
	repo.mu.Lock()
	if want := map[string]string{"101@g.us": "Book club"}; len(repo.filled) != 1 || repo.filled["101@g.us"] != want["101@g.us"] {
		t.Fatalf("filled = %v, want %v", repo.filled, want)
	}
	repo.mu.Unlock()

	// A group without a subject, and one the account left, never trigger again.
	for _, jid := range []string{"102@g.us", "103@g.us"} {
		scheduleGroupSubjectHeal(client, repo, jid)
		if healScheduled(deviceID) {
			t.Fatalf("%s scheduled another pass", jid)
		}
	}
	// A reconnect re-checks the database but skips the request when only those remain.
	scheduleGroupSubjectHeal(client, repo, "")
	waitFor(t, "second pass", func() bool { return repo.listCount() == 2 && !healScheduled(deviceID) })
	mu.Lock()
	defer mu.Unlock()
	if requests != 1 {
		t.Fatalf("joined-groups requests = %d, want 1", requests)
	}
}

func TestGroupSubjectHealRespectsMinInterval(t *testing.T) {
	originalDelay, originalInterval, originalJoined := groupHealDelay, groupHealMinInterval, getJoinedGroupsFn
	groupHealDelay, groupHealMinInterval = time.Millisecond, time.Hour
	client, _ := groupNameTestDevice(t, "15550000998")
	deviceID := groupNameCacheDeviceID(client)
	getJoinedGroupsFn = func(context.Context, *whatsmeow.Client) ([]*types.GroupInfo, error) { return nil, nil }
	t.Cleanup(func() {
		groupHealDelay, groupHealMinInterval, getJoinedGroupsFn = originalDelay, originalInterval, originalJoined
		groupHeals.Delete(deviceID)
	})
	repo := &healRepoSpy{placeholders: []string{"201@g.us"}, filled: map[string]string{}}

	scheduleGroupSubjectHeal(client, repo, "")
	waitFor(t, "first pass", func() bool { return repo.listCount() == 1 && !healScheduled(deviceID) })
	scheduleGroupSubjectHeal(client, repo, "")
	time.Sleep(50 * time.Millisecond)
	if got := repo.listCount(); got != 1 || !healScheduled(deviceID) {
		t.Fatalf("second pass ran inside the minimum interval (lists=%d)", got)
	}
}

func TestGroupSubjectHealNeedsALister(t *testing.T) {
	client, _ := groupNameTestDevice(t, "15550000999")
	scheduleGroupSubjectHeal(client, &historyMessageBatchRepoSpy{}, "")
	scheduleGroupSubjectHeal(client, nil, "")
	if _, ok := groupHeals.Load(groupNameCacheDeviceID(client)); ok {
		t.Fatal("scheduled without a repository that lists placeholders")
	}
}

func healScheduled(deviceID string) bool {
	value, ok := groupHeals.Load(deviceID)
	if !ok {
		return false
	}
	state := value.(*groupHealState)
	state.mu.Lock()
	defer state.mu.Unlock()
	return state.scheduled
}
