package whatsapp

import (
	"context"
	"maps"
	"slices"
	"sync"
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

type joinRepoSpy struct {
	domainChatStorage.IChatStorageRepository
	fills []string
}

func (r *joinRepoSpy) FillGroupSubject(deviceID, jid, subject string) error {
	r.fills = append(r.fills, deviceID+"|"+jid+"|"+subject)
	return nil
}

func TestJoinedGroupWaitsForAGroupWrite(t *testing.T) {
	jid := types.NewJID("15550000995", types.DefaultUserServer)
	client := &whatsmeow.Client{Store: &store.Device{ID: &jid}}
	repo := &joinRepoSpy{}
	ctx := ContextWithDevice(context.Background(), NewDeviceInstance("join", client, repo))
	deviceID := groupNameCacheDeviceID(client)
	group := types.NewJID("120363000000009938", types.GroupServer)
	t.Cleanup(func() { invalidateCachedGroupName(deviceID, group.String()) })

	// A history write holds the group's lock while it stores a placeholder row.
	mu := groupNameCacheKey{deviceID, group.String()}.lock()
	mu.Lock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		recordJoinedGroupSubject(ctx, &events.JoinedGroup{GroupInfo: types.GroupInfo{JID: group, GroupName: types.GroupName{Name: "Quiet group"}}}, client)
	}()
	select {
	case <-done:
		mu.Unlock()
		t.Fatal("the join did not wait for the group's write")
	case <-time.After(50 * time.Millisecond):
	}
	if _, ok := getCachedGroupName(deviceID, group.String()); ok {
		mu.Unlock()
		t.Fatal("the join was cached while the write held the lock")
	}
	mu.Unlock()
	<-done
	if name, _ := getCachedGroupName(deviceID, group.String()); name != "Quiet group" {
		t.Fatalf("cached subject = %q", name)
	}
	if want := []string{deviceID + "|" + group.String() + "|Quiet group"}; !slices.Equal(repo.fills, want) {
		t.Fatalf("fills = %v, want %v (the row the write stored)", repo.fills, want)
	}
}

func TestJoinedGroupRecordsSubject(t *testing.T) {
	jid := types.NewJID("15550000996", types.DefaultUserServer)
	client := &whatsmeow.Client{Store: &store.Device{ID: &jid}}
	repo := &joinRepoSpy{}
	ctx := ContextWithDevice(context.Background(), NewDeviceInstance("join", client, repo))
	deviceID := groupNameCacheDeviceID(client)
	group := types.NewJID("120363000000009933", types.GroupServer)
	renamed := types.NewJID("120363000000009935", types.GroupServer)
	empty := types.NewJID("120363000000009934", types.GroupServer)
	blank := types.NewJID("120363000000009936", types.GroupServer)
	t.Cleanup(func() {
		for _, g := range []types.JID{group, renamed, empty, blank} {
			invalidateCachedGroupName(deviceID, g.String())
		}
	})
	join := func(g types.JID, subject string) {
		recordJoinedGroupSubject(ctx, &events.JoinedGroup{GroupInfo: types.GroupInfo{JID: g, GroupName: types.GroupName{Name: subject}}}, client)
	}

	join(group, "New group")
	if name, ok := getCachedGroupName(deviceID, group.String()); !ok || name != "New group" {
		t.Fatalf("cached subject = %q, %v", name, ok)
	}
	// A late join must not replace a newer name already known for the group.
	setCachedGroupName(deviceID, renamed.String(), "Renamed")
	join(renamed, "Original")
	if name, _ := getCachedGroupName(deviceID, renamed.String()); name != "Renamed" {
		t.Fatalf("late join replaced the rename: %q", name)
	}
	// A lookup that just found no subject does not hide the join's subject.
	setCachedGroupName(deviceID, blank.String(), "")
	join(blank, "Now named")
	if name, _ := getCachedGroupName(deviceID, blank.String()); name != "Now named" {
		t.Fatalf("join subject after an empty lookup = %q", name)
	}
	join(empty, "")
	if _, ok := getCachedGroupName(deviceID, empty.String()); ok {
		t.Fatal("an empty subject was cached")
	}
	// A running lookup is newer than the join: neither cache nor storage takes the join.
	pending := types.NewJID("120363000000009937", types.GroupServer)
	t.Cleanup(func() { invalidateCachedGroupName(deviceID, pending.String()) })
	groupNameCache.Store(groupNameCacheKey{deviceID, pending.String()}, groupNameCacheEntry{pending: &groupSubjectLookup{done: make(chan struct{})}})
	join(pending, "Stale")
	if entry, _ := groupNameCache.Load(groupNameCacheKey{deviceID, pending.String()}); entry.(groupNameCacheEntry).pending == nil {
		t.Fatal("join replaced a running lookup")
	}
	// Storage is filled only when the join's subject was taken.
	want := []string{
		deviceID + "|" + group.String() + "|New group",
		deviceID + "|" + blank.String() + "|Now named",
	}
	if !slices.Equal(repo.fills, want) {
		t.Fatalf("fills = %v, want %v", repo.fills, want)
	}
}

type healRepoSpy struct {
	domainChatStorage.IChatStorageRepository
	mu           sync.Mutex
	placeholders []string
	filled       map[string]string
}

func (r *healRepoSpy) ListPlaceholderGroupChats(string) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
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

func (r *healRepoSpy) filledCopy() map[string]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return maps.Clone(r.filled)
}

// setupGroupHeal makes passes immediate and observable, and restores every
// global and stops any pending timer when the test ends.
func setupGroupHeal(t *testing.T, user string) (*whatsmeow.Client, string, chan struct{}) {
	t.Helper()
	jid := types.NewJID(user, types.DefaultUserServer)
	client := &whatsmeow.Client{Store: &store.Device{ID: &jid}}
	deviceID := groupNameCacheDeviceID(client)
	saved := []func(){}
	save := func(restore func()) { saved = append(saved, restore) }
	delay, interval, failures, limit := groupHealDelay, groupHealMinInterval, groupHealMaxFailures, groupHealLookupLimit
	joined, ready, hook, fetch, afterFunc := getJoinedGroupsFn, groupHealClientReady, groupHealPassDone, fetchGroupInfoFn, groupHealAfterFunc
	save(func() {
		groupHealDelay, groupHealMinInterval, groupHealMaxFailures, groupHealLookupLimit = delay, interval, failures, limit
		getJoinedGroupsFn, groupHealClientReady, groupHealPassDone, fetchGroupInfoFn = joined, ready, hook, fetch
		groupHealAfterFunc = afterFunc
	})
	groupHealDelay, groupHealMinInterval = time.Millisecond, 0
	groupHealClientReady = func(*whatsmeow.Client) bool { return true }
	done := make(chan struct{}, 32)
	groupHealPassDone = func(id string) {
		if id == deviceID {
			done <- struct{}{}
		}
	}
	fetchGroupInfoFn = func(context.Context, *whatsmeow.Client, types.JID) (*types.GroupInfo, error) {
		t.Error("unexpected per-group lookup")
		return nil, whatsmeow.ErrNotInGroup
	}
	t.Cleanup(func() {
		if value, ok := groupHeals.Load(deviceID); ok {
			state := value.(*groupHealState)
			state.mu.Lock()
			if state.timer != nil && !state.timer.Stop() {
				t.Error("a heal pass was still running at cleanup")
			}
			state.timer = nil
			state.mu.Unlock()
			groupHeals.Delete(deviceID)
		}
		for _, restore := range saved {
			restore()
		}
	})
	return client, deviceID, done
}

func waitPass(t *testing.T, done chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("heal pass did not finish")
	}
}

func noPass(t *testing.T, done chan struct{}) {
	t.Helper()
	select {
	case <-done:
		t.Fatal("unexpected heal pass")
	case <-time.After(50 * time.Millisecond):
	}
}

type joinedGroupsStub struct {
	mu       sync.Mutex
	requests int
	clients  []*whatsmeow.Client
	answer   func(call int) ([]*types.GroupInfo, error)
}

func (s *joinedGroupsStub) install() {
	getJoinedGroupsFn = func(_ context.Context, client *whatsmeow.Client) ([]*types.GroupInfo, error) {
		s.mu.Lock()
		s.requests++
		call := s.requests
		s.clients = append(s.clients, client)
		s.mu.Unlock()
		return s.answer(call)
	}
}

func (s *joinedGroupsStub) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests
}

func group(id, subject string) *types.GroupInfo {
	return &types.GroupInfo{JID: types.NewJID(id, types.GroupServer), GroupName: types.GroupName{Name: subject}}
}

func TestGroupSubjectHealFillsPlaceholdersFromJoinedGroups(t *testing.T) {
	client, _, done := setupGroupHeal(t, "15550000997")
	stub := &joinedGroupsStub{answer: func(int) ([]*types.GroupInfo, error) {
		// 103 and 105 are missing, as when the list is cut at 500 groups.
		return []*types.GroupInfo{group("101", "Book club"), group("102", ""), group("104", "Already named")}, nil
	}}
	stub.install()
	var lookups sync.Map
	fetchGroupInfoFn = func(_ context.Context, _ *whatsmeow.Client, jid types.JID) (*types.GroupInfo, error) {
		n, _ := lookups.LoadOrStore(jid.User, new(int))
		*n.(*int)++
		if jid.User == "103" {
			return nil, whatsmeow.ErrNotInGroup // the account left
		}
		return group(jid.User, "Big account group"), nil
	}
	repo := &healRepoSpy{placeholders: []string{"101@g.us", "102@g.us", "103@g.us", "105@g.us"}, filled: map[string]string{}}

	// A burst of triggers arms one timer. The test holds its callback until every
	// trigger has queued, then runs the pass itself.
	var armed []func()
	groupHealAfterFunc = func(_ time.Duration, run func()) *time.Timer {
		armed = append(armed, run)
		return time.NewTimer(time.Hour) // a pending timer that never runs anything
	}
	for range 5 {
		scheduleGroupSubjectHeal(client, repo, "")
	}
	if len(armed) != 1 {
		t.Fatalf("armed %d timers for a burst, want 1", len(armed))
	}
	groupHealAfterFunc = time.AfterFunc
	armed[0]()
	waitPass(t, done)
	noPass(t, done)
	if stub.count() != 1 {
		t.Fatalf("joined-groups requests = %d, want 1", stub.count())
	}
	if got, want := repo.filledCopy(), map[string]string{"101@g.us": "Book club", "105@g.us": "Big account group"}; !maps.Equal(got, want) {
		t.Fatalf("filled = %v, want %v", got, want)
	}

	// A group without a subject, and one the account left, do not trigger again.
	for _, jid := range []string{"102@g.us", "103@g.us"} {
		scheduleGroupSubjectHeal(client, repo, jid)
	}
	noPass(t, done)

	// A new connection re-checks them, since a subject may have been set since.
	scheduleGroupSubjectHeal(client, repo, "")
	waitPass(t, done)
	if stub.count() != 2 {
		t.Fatalf("joined-groups requests = %d, want 2", stub.count())
	}
	if n, _ := lookups.Load("103"); *n.(*int) != 2 {
		t.Fatalf("lookups for the left group = %d, want 2", *n.(*int))
	}
}

func TestGroupSubjectHealRetriesFailedPasses(t *testing.T) {
	client, _, done := setupGroupHeal(t, "15550000990")
	stub := &joinedGroupsStub{answer: func(call int) ([]*types.GroupInfo, error) {
		if call == 1 {
			return nil, context.DeadlineExceeded
		}
		return []*types.GroupInfo{group("301", "Retried")}, nil
	}}
	stub.install()
	repo := &healRepoSpy{placeholders: []string{"301@g.us"}, filled: map[string]string{}}

	scheduleGroupSubjectHeal(client, repo, "")
	waitPass(t, done)
	waitPass(t, done)
	if got := repo.filledCopy()["301@g.us"]; got != "Retried" || stub.count() != 2 {
		t.Fatalf("after retry: filled %q, requests %d", got, stub.count())
	}

	// Retries stop after groupHealMaxFailures until the next trigger.
	stub.answer = func(int) ([]*types.GroupInfo, error) { return nil, context.DeadlineExceeded }
	repo.placeholders = append(repo.placeholders, "302@g.us")
	scheduleGroupSubjectHeal(client, repo, "")
	for range groupHealMaxFailures {
		waitPass(t, done)
	}
	noPass(t, done)
	if stub.count() != 2+groupHealMaxFailures {
		t.Fatalf("requests = %d, want %d", stub.count(), 2+groupHealMaxFailures)
	}
}

func TestGroupSubjectHealBoundsMissingGroupLookups(t *testing.T) {
	client, _, done := setupGroupHeal(t, "15550000989")
	groupHealLookupLimit = 1
	stub := &joinedGroupsStub{answer: func(int) ([]*types.GroupInfo, error) { return nil, nil }}
	stub.install()
	var mu sync.Mutex
	var asked []string
	fetchGroupInfoFn = func(_ context.Context, _ *whatsmeow.Client, jid types.JID) (*types.GroupInfo, error) {
		mu.Lock()
		asked = append(asked, jid.User)
		mu.Unlock()
		return group(jid.User, "Subject "+jid.User), nil
	}
	repo := &healRepoSpy{placeholders: []string{"401@g.us", "402@g.us"}, filled: map[string]string{}}

	scheduleGroupSubjectHeal(client, repo, "")
	waitPass(t, done) // asks about one group, then queues another pass
	waitPass(t, done)
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(asked, []string{"401", "402"}) || len(repo.filledCopy()) != 2 {
		t.Fatalf("asked %v, filled %v", asked, repo.filledCopy())
	}
}

func TestGroupSubjectHealUsesLatestClient(t *testing.T) {
	first, _, done := setupGroupHeal(t, "15550000988")
	second := &whatsmeow.Client{Store: &store.Device{ID: first.Store.ID}}
	groupHealDelay = 50 * time.Millisecond
	stub := &joinedGroupsStub{answer: func(int) ([]*types.GroupInfo, error) { return []*types.GroupInfo{group("501", "")}, nil }}
	stub.install()
	repo := &healRepoSpy{placeholders: []string{"501@g.us"}, filled: map[string]string{}}

	scheduleGroupSubjectHeal(first, repo, "")
	scheduleGroupSubjectHeal(second, repo, "501@g.us")
	waitPass(t, done)
	stub.mu.Lock()
	defer stub.mu.Unlock()
	if len(stub.clients) != 1 || stub.clients[0] != second {
		t.Fatal("the pass did not use the latest client for the account")
	}
}

func TestGroupSubjectHealRespectsMinInterval(t *testing.T) {
	client, _, done := setupGroupHeal(t, "15550000998")
	groupHealMinInterval = time.Hour
	stub := &joinedGroupsStub{answer: func(int) ([]*types.GroupInfo, error) { return []*types.GroupInfo{group("201", "")}, nil }}
	stub.install()
	repo := &healRepoSpy{placeholders: []string{"201@g.us"}, filled: map[string]string{}}

	scheduleGroupSubjectHeal(client, repo, "")
	waitPass(t, done)
	scheduleGroupSubjectHeal(client, repo, "")
	noPass(t, done) // queued for an hour later; cleanup stops the timer
	if stub.count() != 1 {
		t.Fatalf("requests = %d, want 1", stub.count())
	}
}

func TestGroupSubjectHealSkipsDisconnectedAndRepairedDevices(t *testing.T) {
	client, deviceID, done := setupGroupHeal(t, "15550000987")
	stub := &joinedGroupsStub{answer: func(int) ([]*types.GroupInfo, error) { return nil, nil }}
	stub.install()
	repo := &healRepoSpy{placeholders: []string{"601@g.us"}, filled: map[string]string{}}

	groupHealClientReady = func(*whatsmeow.Client) bool { return false }
	scheduleGroupSubjectHeal(client, repo, "")
	waitPass(t, done)
	noPass(t, done)

	// The slot re-paired as another account: the pass drops this account's state.
	groupHealClientReady = func(*whatsmeow.Client) bool { return true }
	groupHealDelay = 50 * time.Millisecond
	scheduleGroupSubjectHeal(client, repo, "")
	other := types.NewJID("15550000986", types.DefaultUserServer)
	value, _ := groupHeals.Load(deviceID)
	state := value.(*groupHealState)
	state.mu.Lock()
	state.client = &whatsmeow.Client{Store: &store.Device{ID: &other}}
	state.mu.Unlock()
	waitPass(t, done)
	if stub.count() != 0 {
		t.Fatalf("requests = %d, want 0", stub.count())
	}
	if _, ok := groupHeals.Load(deviceID); ok {
		t.Fatal("state kept for an account the slot no longer holds")
	}
}

func TestGroupSubjectHealNeedsALister(t *testing.T) {
	client, deviceID, _ := setupGroupHeal(t, "15550000999")
	scheduleGroupSubjectHeal(client, &historyMessageBatchRepoSpy{}, "")
	scheduleGroupSubjectHeal(client, nil, "")
	if _, ok := groupHeals.Load(deviceID); ok {
		t.Fatal("scheduled without a repository that lists placeholders")
	}
}

func TestGroupSubjectHealDoesNotRestoreInvalidatedSkips(t *testing.T) {
	client, deviceID, done := setupGroupHeal(t, "15550000985")
	release := make(chan struct{})
	stub := &joinedGroupsStub{answer: func(int) ([]*types.GroupInfo, error) {
		<-release
		return []*types.GroupInfo{group("801", "")}, nil
	}}
	stub.install()
	repo := &healRepoSpy{placeholders: []string{"801@g.us"}, filled: map[string]string{}}

	scheduleGroupSubjectHeal(client, repo, "")
	for stub.count() == 0 {
		time.Sleep(time.Millisecond)
	}
	// A new connection arrives while the pass waits for WhatsApp.
	groupHealDelay = time.Hour
	scheduleGroupSubjectHeal(client, repo, "")
	close(release)
	waitPass(t, done)

	value, _ := groupHeals.Load(deviceID)
	state := value.(*groupHealState)
	state.mu.Lock()
	defer state.mu.Unlock()
	if _, skipped := state.nameless["801@g.us"]; skipped {
		t.Fatal("an older pass restored a skip the new connection cleared")
	}
}

func TestGroupSubjectHealContinuesDeferredWork(t *testing.T) {
	client, _, done := setupGroupHeal(t, "15550000984")
	groupHealLookupLimit, groupHealMaxFailures = 1, 1
	stub := &joinedGroupsStub{answer: func(int) ([]*types.GroupInfo, error) { return nil, nil }}
	stub.install()
	fetchGroupInfoFn = func(_ context.Context, _ *whatsmeow.Client, jid types.JID) (*types.GroupInfo, error) {
		return group(jid.User, "Subject "+jid.User), nil
	}
	repo := &healRepoSpy{placeholders: []string{"901@g.us", "902@g.us", "903@g.us"}, filled: map[string]string{}}

	// Each pass looks up one group; finishing early is not a failure.
	scheduleGroupSubjectHeal(client, repo, "")
	for range 3 {
		waitPass(t, done)
	}
	if got := len(repo.filledCopy()); got != 3 {
		t.Fatalf("filled %d groups, want 3", got)
	}
}

func TestGroupSubjectHealRotatesPastFailingLookups(t *testing.T) {
	client, _, done := setupGroupHeal(t, "15550000983")
	groupHealLookupLimit = 1
	stub := &joinedGroupsStub{answer: func(int) ([]*types.GroupInfo, error) { return nil, nil }}
	stub.install()
	fetchGroupInfoFn = func(_ context.Context, _ *whatsmeow.Client, jid types.JID) (*types.GroupInfo, error) {
		if jid.User == "951" {
			return nil, context.DeadlineExceeded
		}
		return group(jid.User, "Reachable"), nil
	}
	repo := &healRepoSpy{placeholders: []string{"951@g.us", "952@g.us"}, filled: map[string]string{}}

	scheduleGroupSubjectHeal(client, repo, "")
	waitPass(t, done) // 951 fails
	waitPass(t, done) // the retry starts after it
	if got := repo.filledCopy()["952@g.us"]; got != "Reachable" {
		t.Fatalf("group after a failing one was not looked up: %v", repo.filledCopy())
	}
	// 951 keeps failing until the retry budget runs out; let those passes finish.
	for {
		select {
		case <-done:
			continue
		case <-time.After(100 * time.Millisecond):
		}
		break
	}
}
