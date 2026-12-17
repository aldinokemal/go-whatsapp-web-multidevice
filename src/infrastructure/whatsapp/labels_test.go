package whatsapp

import (
	"context"
	"testing"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/stretchr/testify/require"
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

// TestReadLabelsDecodesPatchesWithItsOwnHashState encodes two "regular"
// patches like the server sends them and reads them back with MAC validation.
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

	var calls [][2]any
	reader := appstate.NewProcessor(&store.Device{AppState: labelReadStore{}, AppStateKeys: keys}, waLog.Noop)
	labels, chats, err := readLabels(ctx, reader, func(_ context.Context, fromVersion uint64, snapshot bool) (*appstate.PatchList, error) {
		calls = append(calls, [2]any{fromVersion, snapshot})
		if snapshot {
			return &appstate.PatchList{Name: appstate.WAPatchRegular, Patches: []*waServerSync.SyncdPatch{first}, HasMorePatches: true}, nil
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
	require.Empty(t, labels)
	require.Empty(t, chatLabels())
}

func TestLabelRowsSkipDeletedLabelsAndMergeChatSpellings(t *testing.T) {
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
	records, associations := labelRows(context.Background(), nil, labels, chats)
	require.Equal(t, []domainChatStorage.Label{{ID: "1", Name: "Lead", Color: 2, Type: "NONE"}}, records)
	require.Equal(t, []domainChatStorage.ChatLabel{{ChatJID: "628111@s.whatsapp.net", LabelID: "1"}}, associations)
}
