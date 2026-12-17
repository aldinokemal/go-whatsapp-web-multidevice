package whatsapp

import (
	"context"
	"maps"
	"slices"
	"sync"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waServerSync"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// labelSyncedAccounts holds the accounts whose labels were read since startup.
var labelSyncedAccounts sync.Map

// labelReadStore keeps the hash state of a label read in memory, so reading
// never touches the session's own app state version or MACs.
type labelReadStore map[string][]byte

func (labelReadStore) PutAppStateVersion(context.Context, string, uint64, [128]byte) error {
	return nil
}

func (labelReadStore) GetAppStateVersion(context.Context, string) (uint64, [128]byte, error) {
	return 0, [128]byte{}, nil
}

func (labelReadStore) DeleteAppStateVersion(context.Context, string) error { return nil }

func (s labelReadStore) PutAppStateMutationMACs(_ context.Context, _ string, _ uint64, macs []store.AppStateMutationMAC) error {
	for _, mac := range macs {
		s[string(mac.IndexMAC)] = mac.ValueMAC
	}
	return nil
}

func (s labelReadStore) DeleteAppStateMutationMACs(_ context.Context, _ string, indexMACs [][]byte) error {
	for _, mac := range indexMACs {
		delete(s, string(mac))
	}
	return nil
}

func (s labelReadStore) GetAppStateMutationMAC(_ context.Context, _ string, indexMAC []byte) ([]byte, error) {
	return s[string(indexMAC)], nil
}

type patchFetcher func(ctx context.Context, fromVersion uint64, snapshot bool) (*appstate.PatchList, error)

// readLabels decodes the "regular" app state collection, which holds labels,
// and returns every label by ID (deleted ones included) and the labeled chats
// by raw association JID. whatsmeow emits no events for a full sync.
func readLabels(ctx context.Context, proc *appstate.Processor, fetch patchFetcher) (map[string]*waSyncAction.LabelEditAction, map[[2]string]bool, error) {
	labels := make(map[string]*waSyncAction.LabelEditAction)
	chats := make(map[[2]string]bool) // {label ID, chat JID}
	var state appstate.HashState
	for snapshot := true; ; snapshot = false {
		patches, err := fetch(ctx, state.Version, snapshot)
		if err != nil {
			return nil, nil, err
		}
		var mutations []appstate.Mutation
		mutations, state, err = proc.DecodePatches(ctx, patches, state, true)
		if err != nil {
			return nil, nil, err
		}
		for _, mutation := range mutations {
			set := mutation.Operation == waServerSync.SyncdMutation_SET
			switch index := mutation.Index; {
			case len(index) >= 2 && index[0] == appstate.IndexLabelEdit:
				// A removed label keeps its ID taken, like a deleted one.
				action := &waSyncAction.LabelEditAction{Deleted: proto.Bool(true)}
				if set && mutation.Action.GetLabelEditAction() != nil {
					action = mutation.Action.GetLabelEditAction()
				}
				labels[index[1]] = action
			case len(index) >= 3 && index[0] == appstate.IndexLabelAssociationChat:
				key := [2]string{index[1], index[2]}
				if set && mutation.Action.GetLabelAssociationAction().GetLabeled() {
					chats[key] = true
				} else {
					delete(chats, key)
				}
			}
		}
		if !patches.HasMorePatches {
			return labels, chats, nil
		}
	}
}

func labelRecord(id string, action *waSyncAction.LabelEditAction) domainChatStorage.Label {
	return domainChatStorage.Label{ID: id, Name: action.GetName(), Color: int(action.GetColor()), Type: action.GetType().String()}
}

// SyncLabels reads the account's labels and chat associations from WhatsApp,
// replaces the stored copy, and returns every label action by ID, deleted
// ones included.
func SyncLabels(ctx context.Context, client *whatsmeow.Client, repo domainChatStorage.LabelStore) (map[string]*waSyncAction.LabelEditAction, error) {
	deviceID := StorageDeviceID(ctx, client)
	if deviceID == "" || client == nil || client.Store == nil {
		return nil, domainChatStorage.ErrMissingDeviceContext
	}
	proc := appstate.NewProcessor(&store.Device{AppState: labelReadStore{}, AppStateKeys: client.Store.AppStateKeys}, client.Log)
	internals := client.DangerousInternals()
	labels, chats, err := readLabels(ctx, proc, func(ctx context.Context, fromVersion uint64, snapshot bool) (*appstate.PatchList, error) {
		return internals.FetchAppStatePatches(ctx, appstate.WAPatchRegular, fromVersion, snapshot)
	})
	if err != nil {
		return nil, err
	}
	records, associations := labelRows(ctx, client, labels, chats)
	// shortcut: a live label event stored while this read is in flight can be
	// overwritten by the older snapshot until the next read; add versioning if that shows up.
	return labels, repo.ReplaceLabels(deviceID, records, associations)
}

// labelRows maps a label read to storage rows, leaving out deleted labels and
// their chats. A phone and a LID association can name the same stored chat.
func labelRows(ctx context.Context, client *whatsmeow.Client, labels map[string]*waSyncAction.LabelEditAction, chats map[[2]string]bool) ([]domainChatStorage.Label, []domainChatStorage.ChatLabel) {
	records := make([]domainChatStorage.Label, 0, len(labels))
	for id, action := range labels {
		if !action.GetDeleted() {
			records = append(records, labelRecord(id, action))
		}
	}
	labeled := make(map[domainChatStorage.ChatLabel]bool, len(chats))
	for key := range chats {
		if action := labels[key[0]]; action != nil && !action.GetDeleted() {
			labeled[domainChatStorage.ChatLabel{ChatJID: labelChatJID(ctx, client, key[1]), LabelID: key[0]}] = true
		}
	}
	return records, slices.Collect(maps.Keys(labeled))
}

// scheduleLabelSync reads the labels in the background. After a full sync of
// the collection it always reads; on connect it reads once per account, since
// sessions synced before GOWA stored labels never emitted them.
func scheduleLabelSync(ctx context.Context, client *whatsmeow.Client, repo domainChatStorage.LabelStore, afterFullSync bool) {
	account := StorageDeviceID(ctx, client)
	if account == "" || repo == nil || client == nil || client.Store == nil || client.Store.AppState == nil {
		return
	}
	if !afterFullSync {
		if _, done := labelSyncedAccounts.Load(account); done {
			return
		}
		// Before its first full sync the session lacks the keys; AppStateSyncComplete reads the labels then.
		if version, _, err := client.Store.AppState.GetAppStateVersion(ctx, string(appstate.WAPatchRegular)); err != nil || version == 0 {
			return
		}
	}
	incomingMessageTasks.Go(func() {
		syncCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		if _, err := SyncLabels(syncCtx, client, repo); err != nil {
			logrus.WithError(err).WithField("device_id", account).Warn("[LABELS] Failed to read labels from WhatsApp")
			return
		}
		labelSyncedAccounts.Store(account, struct{}{})
	})
}

// storeLabelAppState applies a live label edit or chat association to storage.
func storeLabelAppState(ctx context.Context, evt *events.AppState, repo domainChatStorage.LabelStore, client *whatsmeow.Client) {
	if repo == nil || !isLabelAppState(evt) || evt.SyncActionValue == nil {
		return
	}
	deviceID := StorageDeviceID(ctx, client)
	if deviceID == "" {
		return
	}
	var err error
	switch index := evt.Index; {
	case index[0] == appstate.IndexLabelEdit && len(index) >= 2 && evt.LabelEditAction != nil:
		if evt.LabelEditAction.GetDeleted() {
			err = repo.DeleteLabel(deviceID, index[1])
		} else {
			err = repo.UpsertLabel(deviceID, labelRecord(index[1], evt.LabelEditAction))
		}
	case index[0] == appstate.IndexLabelAssociationChat && len(index) >= 3 && evt.LabelAssociationAction != nil:
		err = repo.SetChatLabel(deviceID, labelChatJID(ctx, client, index[2]), index[1], evt.LabelAssociationAction.GetLabeled())
	}
	if err != nil {
		logrus.WithError(err).WithField("device_id", deviceID).Warn("[LABELS] Failed to store a label change")
	}
}
