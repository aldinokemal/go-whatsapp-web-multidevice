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
	require.True(t, proto.Equal(lead, labels["1"]), "the whole action survives for later edits")
	require.True(t, labels["3"].GetDeleted(), "deleted labels still reserve their ID")
	require.Equal(t, map[[2]string]bool{{"1", lid.String()}: true}, chats)
}

func TestStoreLabelAppState(t *testing.T) {
	repo := eventTestStore(t)
	const account = "628999@s.whatsapp.net"
	ctx := ContextWithDevice(context.Background(), NewDeviceInstance(account, nil, nil))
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

	apply([]string{appstate.IndexLabelEdit, "4"}, &waSyncAction.SyncActionValue{LabelEditAction: &waSyncAction.LabelEditAction{Deleted: proto.Bool(true)}})
	labels, err = repo.ListLabels(account)
	require.NoError(t, err)
	require.Len(t, labels, 1)
	require.True(t, labels[0].Deleted, "a deleted label stays as a tombstone")
	require.Empty(t, chatLabels())
}

func TestLabelRowsKeepTombstonesAndMergeChatSpellings(t *testing.T) {
	labels := map[string]*waSyncAction.LabelEditAction{
		"1": {Name: proto.String("Lead"), Color: proto.Int32(2)},
		"3": {Name: proto.String("Old"), Deleted: proto.Bool(true)},
	}
	chats := map[[2]string]bool{
		{"1", "628111:4@s.whatsapp.net"}: true,
		{"1", "628111@s.whatsapp.net"}:   true,
		{"3", "628222@s.whatsapp.net"}:   true,
		{"9", "628333@s.whatsapp.net"}:   true,
	}
	records, associations, err := labelRows(context.Background(), nil, labels, chats)
	require.NoError(t, err)
	for i := range records {
		records[i].Action = nil
	}
	require.ElementsMatch(t, []domainChatStorage.Label{
		{ID: "1", Name: "Lead", Color: 2, Type: "NONE"},
		{ID: "3", Name: "Old", Type: "NONE", Deleted: true},
	}, records)
	require.Equal(t, []domainChatStorage.ChatLabel{{ChatJID: "628111@s.whatsapp.net", LabelID: "1"}}, associations)
}

func TestApplyLabelMutationHandlesRemove(t *testing.T) {
	labels := map[string]*waSyncAction.LabelEditAction{}
	chats := map[[2]string]bool{}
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
	require.Equal(t, "Lead", labels["1"].GetName())
	require.True(t, labels["2"].GetDeleted(), "a removed label keeps its ID taken")
	require.Equal(t, map[[2]string]bool{{"1", "628111@s.whatsapp.net"}: true}, chats)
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

	resetLabelSync(types.NewADJID("628777", 0, 3))
	unlock, err = LockLabels(ctx, client, repo, true)
	require.NoError(t, err)
	unlock()
	require.Equal(t, 2, *reads, "a new pairing reads every label again")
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
	ctx := ContextWithDevice(context.Background(), NewDeviceInstance(account, nil, nil))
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
