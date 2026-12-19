package whatsapp

import (
	"context"
	"errors"
	"testing"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waServerSync"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"
)

// labelKeyStore holds one app state sync key.
type labelKeyStore struct {
	store.AppStateSyncKeyStore
	id  []byte
	key store.AppStateSyncKey
}

func (s labelKeyStore) GetAppStateSyncKey(_ context.Context, id []byte) (*store.AppStateSyncKey, error) {
	if string(id) != string(s.id) {
		return nil, nil
	}
	return &s.key, nil
}

// TestReadLabelsDecodesPatchesWithItsOwnHashState encodes a "regular" snapshot
// and a later patch like the server sends them and reads them back with MAC
// validation.
func TestReadLabelsDecodesPatchesWithItsOwnHashState(t *testing.T) {
	ctx := context.Background()
	keys := labelKeyStore{id: []byte("key-1"), key: store.AppStateSyncKey{Data: make([]byte, 32)}}
	pn := types.NewJID("628111", types.DefaultUserServer)
	lid := types.NewJID("123", types.HiddenUserServer)

	server := appstate.NewProcessor(&store.Device{AppState: labelReadStore{}, AppStateKeys: keys}, waLog.Noop)
	var serverState appstate.HashState
	encode := func(version uint64, mutations ...appstate.MutationInfo) *waServerSync.SyncdPatch {
		raw, err := server.EncodePatch(ctx, keys.id, serverState, appstate.PatchInfo{Type: appstate.WAPatchRegular, Mutations: mutations})
		require.NoError(t, err)
		patch := &waServerSync.SyncdPatch{}
		require.NoError(t, proto.Unmarshal(raw, patch))
		patch.Version = &waServerSync.SyncdVersion{Version: proto.Uint64(version)}
		// Keep the server's MACs so the next patch can replace these values.
		_, serverState, err = server.DecodePatches(ctx, &appstate.PatchList{Name: appstate.WAPatchRegular, Patches: []*waServerSync.SyncdPatch{patch}}, serverState, true)
		require.NoError(t, err)
		return patch
	}
	lead := &waSyncAction.LabelEditAction{Name: proto.String("Lead"), Color: proto.Int32(2), OrderIndex: proto.Int32(3), Type: waSyncAction.LabelEditAction_CUSTOM.Enum()}
	edit := func(id string, action *waSyncAction.LabelEditAction) appstate.MutationInfo {
		mutation := appstate.BuildLabelEdit(id, "", 0, false).Mutations[0]
		mutation.Value.LabelEditAction = action
		return mutation
	}
	first := encode(1,
		edit("1", lead),
		edit("3", &waSyncAction.LabelEditAction{Name: proto.String("Old"), Deleted: proto.Bool(true)}),
		appstate.BuildLabelChat(pn, "1", true).Mutations[0],
		appstate.BuildLabelChat(lid, "1", true).Mutations[0],
	)
	second := encode(2, appstate.BuildLabelChat(pn, "1", false).Mutations[0])

	// The server sends the first state as a snapshot of the same records.
	records := make([]*waServerSync.SyncdRecord, 0, len(first.Mutations))
	for _, mutation := range first.Mutations {
		records = append(records, mutation.Record)
	}
	full := &waServerSync.SyncdSnapshot{Version: first.Version, Records: records, Mac: first.SnapshotMAC, KeyID: first.KeyID}

	var calls [][2]any
	reader := appstate.NewProcessor(&store.Device{AppState: labelReadStore{}, AppStateKeys: keys}, waLog.Noop)
	labels, chats, err := readLabels(ctx, reader, func(_ context.Context, fromVersion uint64, snapshot bool) (*appstate.PatchList, error) {
		calls = append(calls, [2]any{fromVersion, snapshot})
		if snapshot {
			return &appstate.PatchList{Name: appstate.WAPatchRegular, Snapshot: full, HasMorePatches: true}, nil
		}
		return &appstate.PatchList{Name: appstate.WAPatchRegular, Patches: []*waServerSync.SyncdPatch{second}}, nil
	})
	require.NoError(t, err)
	require.Equal(t, [][2]any{{uint64(0), true}, {uint64(1), false}}, calls)
	require.Len(t, labels, 2)
	require.True(t, proto.Equal(lead, labels["1"].GetLabelEditAction()), "the whole action survives for later edits")
	require.True(t, labels["3"].GetLabelEditAction().GetDeleted(), "deleted labels still reserve their ID")
	require.Len(t, chats, 1)
	require.Positive(t, chats[[2]string{"1", lid.String()}], "the association keeps its mutation time")
}

func TestStoreLabelAppState(t *testing.T) {
	repo := eventTestStore(t)
	const account = "628999@s.whatsapp.net"
	ctx := ContextWithDevice(context.Background(), NewDeviceInstance(account, nil, nil).snapshotForEvent(nil, nil))
	apply := func(index []string, value *waSyncAction.SyncActionValue) {
		storeLabelAppState(ctx, &events.AppState{Index: index, SyncActionValue: value}, repo, nil)
	}
	labeled := func(v bool) *waSyncAction.SyncActionValue {
		return &waSyncAction.SyncActionValue{LabelAssociationAction: &waSyncAction.LabelAssociationAction{Labeled: proto.Bool(v)}}
	}
	chatLabels := func() map[string][]string {
		chats, err := repo.ListChatLabels(account, []string{"628111@s.whatsapp.net", "628222@s.whatsapp.net"})
		require.NoError(t, err)
		return chats
	}

	apply([]string{appstate.IndexLabelEdit, "4"}, &waSyncAction.SyncActionValue{LabelEditAction: &waSyncAction.LabelEditAction{
		Name: proto.String("Paid"), Color: proto.Int32(5), Type: waSyncAction.LabelEditAction_PREDEFINED.Enum(),
	}})
	labels, err := repo.ListLabels(account)
	require.NoError(t, err)
	require.Len(t, labels, 1)
	stored := &waSyncAction.LabelEditAction{}
	require.NoError(t, proto.Unmarshal(labels[0].Action, stored))
	require.Equal(t, "PREDEFINED", stored.GetType().String(), "the whole action is stored")
	labels[0].Action = nil
	require.Equal(t, []domainChatStorage.Label{{ID: "4", Name: "Paid", Color: 5, Type: "PREDEFINED"}}, labels)

	apply([]string{appstate.IndexLabelAssociationChat, "4", "628111:3@s.whatsapp.net"}, labeled(true))
	apply([]string{appstate.IndexLabelAssociationChat, "4", "628222@s.whatsapp.net"}, labeled(true))
	apply([]string{appstate.IndexLabelAssociationMessage, "4", "628222@s.whatsapp.net", "MSG", "0", "0"}, labeled(false))
	require.Equal(t, map[string][]string{"628111@s.whatsapp.net": {"4"}, "628222@s.whatsapp.net": {"4"}}, chatLabels(),
		"chats are stored without device suffix and message labels are ignored")

	apply([]string{appstate.IndexLabelAssociationChat, "4", "628222@s.whatsapp.net"}, labeled(false))
	require.Equal(t, map[string][]string{"628111@s.whatsapp.net": {"4"}}, chatLabels())

	refused := ContextWithDevice(context.Background(), NewDeviceInstance(account, nil, nil))
	storeLabelAppState(refused, &events.AppState{Index: []string{appstate.IndexLabelAssociationChat, "4", "628222@s.whatsapp.net"}, SyncActionValue: labeled(true)}, repo, nil)
	require.Equal(t, map[string][]string{"628111@s.whatsapp.net": {"4"}}, chatLabels(), "a slot that admits no writer drops the event")

	apply([]string{appstate.IndexLabelEdit, "4"}, &waSyncAction.SyncActionValue{LabelEditAction: &waSyncAction.LabelEditAction{Deleted: proto.Bool(true)}})
	labels, err = repo.ListLabels(account)
	require.NoError(t, err)
	require.Len(t, labels, 1)
	require.True(t, labels[0].Deleted, "a deleted label stays as a tombstone")
	require.Empty(t, chatLabels())
}

func TestLabelRowsKeepTombstonesAndMergeChatSpellings(t *testing.T) {
	labels := map[string]*waSyncAction.SyncActionValue{
		"1": {Timestamp: proto.Int64(10), LabelEditAction: &waSyncAction.LabelEditAction{Name: proto.String("Lead"), Color: proto.Int32(2)}},
		"3": {Timestamp: proto.Int64(11), LabelEditAction: &waSyncAction.LabelEditAction{Name: proto.String("Old"), Deleted: proto.Bool(true)}},
	}
	chats := map[[2]string]int64{
		{"1", "628111:4@s.whatsapp.net"}: 20,
		{"1", "628111@s.whatsapp.net"}:   20,
		{"3", "628222@s.whatsapp.net"}:   21,
		{"9", "628333@s.whatsapp.net"}:   22,
	}
	records, associations, err := labelRows(context.Background(), nil, labels, chats)
	require.NoError(t, err)
	for i := range records {
		records[i].Action = nil
	}
	require.ElementsMatch(t, []domainChatStorage.Label{
		{ID: "1", Name: "Lead", Color: 2, Type: "NONE", UpdatedAt: 10},
		{ID: "3", Name: "Old", Type: "NONE", Deleted: true, UpdatedAt: 11},
	}, records)
	want := domainChatStorage.ChatLabel{ChatJID: "628111@s.whatsapp.net", LabelID: "1", UpdatedAt: 20}
	require.Equal(t, []domainChatStorage.ChatLabel{want, want}, associations, "both spellings name the stored chat")
}

func TestApplyLabelMutationHandlesRemove(t *testing.T) {
	labels := map[string]*waSyncAction.SyncActionValue{}
	chats := map[[2]string]int64{}
	set := func(index ...string) appstate.Mutation {
		return appstate.Mutation{Operation: waServerSync.SyncdMutation_SET, Index: index, Action: &waSyncAction.SyncActionValue{
			LabelEditAction:        &waSyncAction.LabelEditAction{Name: proto.String("Lead")},
			LabelAssociationAction: &waSyncAction.LabelAssociationAction{Labeled: proto.Bool(true)},
		}}
	}
	remove := func(index ...string) appstate.Mutation {
		return appstate.Mutation{Operation: waServerSync.SyncdMutation_REMOVE, Index: index}
	}
	for _, mutation := range []appstate.Mutation{
		set(appstate.IndexLabelEdit, "1"), set(appstate.IndexLabelEdit, "2"),
		set(appstate.IndexLabelAssociationChat, "1", "628111@s.whatsapp.net"), set(appstate.IndexLabelAssociationChat, "1", "628222@s.whatsapp.net"),
		remove(appstate.IndexLabelEdit, "2"), remove(appstate.IndexLabelAssociationChat, "1", "628222@s.whatsapp.net"),
	} {
		applyLabelMutation(labels, chats, mutation)
	}
	require.Equal(t, "Lead", labels["1"].GetLabelEditAction().GetName())
	require.True(t, labels["2"].GetLabelEditAction().GetDeleted(), "a removed label keeps its ID taken")
	require.Equal(t, map[[2]string]int64{{"1", "628111@s.whatsapp.net"}: 0}, chats)
}

func TestLabelChatAliases(t *testing.T) {
	const account = "628999@s.whatsapp.net"
	pn := types.NewJID("628111", types.DefaultUserServer)
	lid := types.NewJID("123", types.HiddenUserServer)
	client := &whatsmeow.Client{Store: &store.Device{LIDs: &chatDisplayNameLIDStore{pn: pn, lid: lid}}}
	ctx := ContextWithDevice(t.Context(), NewDeviceInstance(account, nil, nil).snapshotForEvent(nil, nil))
	repo := eventTestStore(t)
	labels := map[string]*waSyncAction.SyncActionValue{"1": {LabelEditAction: &waSyncAction.LabelEditAction{}}}
	records, rows, err := labelRows(ctx, client, labels, map[[2]string]int64{{"1", pn.String()}: 1})
	require.NoError(t, err)
	require.NoError(t, repo.ReplaceLabels(account, records, rows))
	keys := []string{pn.String(), lid.String()}
	got, err := repo.ListChatLabels(account, keys)
	require.NoError(t, err)
	require.Equal(t, map[string][]string{pn.String(): {"1"}, lid.String(): {"1"}}, got)

	// A second association is independent. Removing one keeps the surviving
	// spelling visible even if its timestamp is older than the removal.
	apply := func(jid types.JID, at int64, labeled bool) {
		storeLabelAppState(ctx, &events.AppState{
			Index:           []string{appstate.IndexLabelAssociationChat, "1", jid.String()},
			SyncActionValue: &waSyncAction.SyncActionValue{Timestamp: proto.Int64(at), LabelAssociationAction: &waSyncAction.LabelAssociationAction{Labeled: proto.Bool(labeled)}},
		}, repo, client)
	}
	apply(lid, 40, true)
	apply(pn, 50, false)
	surviving, err := repo.ListChatLabels(account, keys)
	require.NoError(t, err)
	require.Equal(t, got, surviving)
	apply(lid, 60, false)
	apply(pn, 30, true) // delayed before the PN removal
	got, err = repo.ListChatLabels(account, keys)
	require.NoError(t, err)
	require.Empty(t, got)

	// A failed lookup is not an absent mapping. Never replace both keys
	// with an incomplete snapshot.
	client.Store.LIDs = &store.NoopStore{Error: context.DeadlineExceeded}
	_, _, err = labelRows(ctx, client, labels, map[[2]string]int64{{"1", pn.String()}: 1})
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

// TestStoreLabelAppStateIgnoresOlderEvents covers whatsmeow dispatching app
// state events in goroutines: an earlier edit's event can arrive after a later one.
func TestStoreLabelAppStateIgnoresOlderEvents(t *testing.T) {
	repo := eventTestStore(t)
	const account, chat = "628999@s.whatsapp.net", "628111@s.whatsapp.net"
	ctx := ContextWithDevice(context.Background(), NewDeviceInstance(account, nil, nil).snapshotForEvent(nil, nil))
	apply := func(at int64, index []string, value *waSyncAction.SyncActionValue) {
		value.Timestamp = proto.Int64(at)
		storeLabelAppState(ctx, &events.AppState{Index: index, SyncActionValue: value}, repo, nil)
	}
	named := func(name string) *waSyncAction.SyncActionValue {
		return &waSyncAction.SyncActionValue{LabelEditAction: &waSyncAction.LabelEditAction{Name: proto.String(name)}}
	}
	labeled := func(v bool) *waSyncAction.SyncActionValue {
		return &waSyncAction.SyncActionValue{LabelAssociationAction: &waSyncAction.LabelAssociationAction{Labeled: proto.Bool(v)}}
	}

	apply(20, []string{appstate.IndexLabelEdit, "1"}, named("Hot"))
	apply(10, []string{appstate.IndexLabelEdit, "1"}, named("Lead"))
	apply(30, []string{appstate.IndexLabelAssociationChat, "1", chat}, labeled(false))
	apply(25, []string{appstate.IndexLabelAssociationChat, "1", chat}, labeled(true))

	labels, err := repo.ListLabels(account)
	require.NoError(t, err)
	require.Len(t, labels, 1)
	require.Equal(t, "Hot", labels[0].Name, "the older rename arrived last and is ignored")
	chats, err := repo.ListChatLabels(account, []string{chat})
	require.NoError(t, err)
	require.Empty(t, chats, "an older add cannot undo a newer removal")
}

// labelTestHooks replaces the WhatsApp reads for one test and fails it when a
// read or fetch runs without the account's label lock.
func labelTestHooks(t *testing.T, account string, readErr error) (reads, fetches *int) {
	t.Helper()
	reads, fetches = new(int), new(int)
	read, fetch := readLabelRows, fetchLabelChanges
	t.Cleanup(func() {
		readLabelRows, fetchLabelChanges = read, fetch
		labelAccounts.Delete(account)
	})
	locked := func() {
		if labelAccountFor(account).mu.TryLock() {
			labelAccountFor(account).mu.Unlock()
			t.Error("WhatsApp was read without the account's label lock")
		}
	}
	readLabelRows = func(context.Context, *whatsmeow.Client) ([]domainChatStorage.Label, []domainChatStorage.ChatLabel, error) {
		locked()
		*reads++
		return []domainChatStorage.Label{{ID: "1", Name: "Lead", Type: "NONE", Action: []byte{}}}, nil, readErr
	}
	fetchLabelChanges = func(context.Context, *whatsmeow.Client) error {
		locked()
		*fetches++
		return nil
	}
	return reads, fetches
}

func TestLockLabelsReadsFullyOnceThenFetchesChanges(t *testing.T) {
	const account = "628777@s.whatsapp.net"
	repo := eventTestStore(t)
	ctx := ContextWithDevice(context.Background(), NewDeviceInstance(account, nil, nil))
	client := &whatsmeow.Client{}
	reads, fetches := labelTestHooks(t, account, errors.New("offline"))

	_, err := LockLabels(ctx, client, repo, true)
	require.ErrorContains(t, err, "offline")
	require.True(t, labelAccountFor(account).mu.TryLock(), "a failed read releases the lock")
	labelAccountFor(account).mu.Unlock()

	reads, fetches = labelTestHooks(t, account, nil)
	for range 2 {
		unlock, err := LockLabels(ctx, client, repo, true)
		require.NoError(t, err)
		unlock()
	}
	require.Equal(t, 1, *reads, "only the first write reads every label")
	require.Equal(t, 1, *fetches, "later writes fetch only the changes")
	labels, err := repo.ListLabels(account)
	require.NoError(t, err)
	require.Len(t, labels, 1)

	unlock, err := LockLabels(ctx, client, repo, false)
	require.NoError(t, err)
	unlock()
	require.Equal(t, 1, *fetches, "labeling a chat needs no fetch")

	MarkLabelsStale("628777@s.whatsapp.net")
	unlock, err = LockLabels(ctx, client, repo, true)
	require.NoError(t, err)
	unlock()
	require.Equal(t, 2, *reads, "a new pairing reads every label again")

	// A fetched change that fails to store is gone from whatsmeow's queue.
	fetchLabelChanges = func(context.Context, *whatsmeow.Client) error {
		*fetches++
		MarkLabelsStale(account)
		return nil
	}
	unlock, err = LockLabels(ctx, client, repo, true)
	require.NoError(t, err)
	unlock()
	require.Equal(t, 3, *reads, "a failed store makes the same write read every label")

	// A store that fails while a full read runs makes the write read again.
	read := readLabelRows
	failOnce := true
	readLabelRows = func(ctx context.Context, client *whatsmeow.Client) ([]domainChatStorage.Label, []domainChatStorage.ChatLabel, error) {
		if failOnce {
			failOnce = false
			MarkLabelsStale(account)
		}
		return read(ctx, client)
	}
	MarkLabelsStale(account)
	unlock, err = LockLabels(ctx, client, repo, true)
	require.NoError(t, err)
	unlock()
	require.Equal(t, 5, *reads, "the read that missed a failed store is repeated")

	// A later page failed after whatsmeow advanced its cursor without dispatching events.
	fetchLabelChanges = func(context.Context, *whatsmeow.Client) error { return errors.New("page 2") }
	_, err = LockLabels(ctx, client, repo, true)
	require.ErrorContains(t, err, "page 2")
	unlock, err = LockLabels(ctx, client, repo, true)
	require.NoError(t, err)
	unlock()
	require.Equal(t, 6, *reads, "the retry must read all labels before allocating an ID")
}

func TestLabelSyncKeepsLiveChanges(t *testing.T) {
	const account, chat = "628333@s.whatsapp.net", "628444@s.whatsapp.net"
	repo := eventTestStore(t)
	ctx := ContextWithDevice(t.Context(), NewDeviceInstance(account, nil, nil).snapshotForEvent(nil, nil))
	labelTestHooks(t, account, nil)
	reads := 0
	readLabelRows = func(context.Context, *whatsmeow.Client) ([]domainChatStorage.Label, []domainChatStorage.ChatLabel, error) {
		reads++
		// A live edit arrives after each snapshot, including the retry.
		for _, patch := range []appstate.PatchInfo{
			appstate.BuildLabelEdit("2", "Paid", 1, false),
			appstate.BuildLabelChat(types.NewJID("628444", types.DefaultUserServer), "2", true),
		} {
			m := patch.Mutations[0]
			storeLabelAppState(ctx, &events.AppState{Index: m.Index, SyncActionValue: m.Value}, repo, nil)
		}
		return nil, nil, nil
	}
	client := &whatsmeow.Client{Store: &store.Device{AppState: labelVersionStore{version: 7}}}
	scheduleLabelSync(ctx, client, repo, true)
	incomingMessageTasks.Wait()
	got, err := repo.ListChatLabels(account, []string{chat})
	require.NoError(t, err)
	require.Equal(t, []string{"2"}, got[chat])
	require.Equal(t, 2, reads)
	require.False(t, labelAccountFor(account).synced.Load(), "next write must refresh before using an incomplete catalog")
}

// labelVersionStore reports the session's "regular" app state version.
type labelVersionStore struct {
	store.AppStateStore
	version uint64
}

func (s labelVersionStore) GetAppStateVersion(context.Context, string) (uint64, [128]byte, error) {
	return s.version, [128]byte{}, nil
}

func TestScheduleLabelSync(t *testing.T) {
	const account = "628888@s.whatsapp.net"
	repo := eventTestStore(t)
	ctx := ContextWithDevice(context.Background(), NewDeviceInstance(account, nil, nil).snapshotForEvent(nil, nil))
	reads, _ := labelTestHooks(t, account, errors.New("offline"))
	schedule := func(version uint64, afterFullSync bool) {
		client := &whatsmeow.Client{Store: &store.Device{AppState: labelVersionStore{version: version}}}
		scheduleLabelSync(ctx, client, repo, afterFullSync)
		incomingMessageTasks.Wait()
	}

	schedule(0, false)
	require.Zero(t, *reads, "a session before its first full sync waits for AppStateSyncComplete")
	schedule(7, false)
	require.Equal(t, 1, *reads)
	schedule(7, false)
	require.Equal(t, 1, *reads, "a failed connect-time read is not repeated on reconnect")
	schedule(7, true)
	require.Equal(t, 2, *reads, "a full sync always reads")
}

// A purge drains the slot's admitted writers before it deletes the account, so
// the background read must stay admitted until ReplaceLabels has written.
func TestScheduleLabelSyncHoldsTheSlotUntilItWrites(t *testing.T) {
	const account = "628777@s.whatsapp.net"
	slot := NewDeviceInstance(account, nil, nil)
	ctx := ContextWithDevice(context.Background(), slot.snapshotForEvent(nil, nil))
	reading, finish := make(chan struct{}), make(chan struct{})
	original := readLabelRows
	readLabelRows = func(context.Context, *whatsmeow.Client) ([]domainChatStorage.Label, []domainChatStorage.ChatLabel, error) {
		close(reading)
		<-finish
		return nil, nil, nil
	}
	t.Cleanup(func() {
		readLabelRows = original
		labelAccounts.Delete(account)
	})
	pending := func() int {
		slot.mu.Lock()
		defer slot.mu.Unlock()
		return len(slot.pendingSends)
	}

	client := &whatsmeow.Client{Store: &store.Device{AppState: labelVersionStore{version: 7}}}
	scheduleLabelSync(ctx, client, eventTestStore(t), true)
	<-reading
	require.Equal(t, 1, pending(), "the read is an admitted writer")
	close(finish)
	incomingMessageTasks.Wait()
	require.Zero(t, pending(), "the read releases the slot after writing")
}
