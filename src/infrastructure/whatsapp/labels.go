package whatsapp

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waServerSync"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// labelAccount serializes an account's label writes and full label reads, so
// a full read never replaces a label written while it ran.
type labelAccount struct {
	mu          sync.Mutex
	eventMu     sync.Mutex  // serialize live events with snapshot replacement, never with network I/O
	changed     bool        // a live event arrived during the full read
	synced      atomic.Bool // a full read succeeded since startup or the last pairing
	connectRead atomic.Bool // the connect-time read was attempted
}

// labelAccounts maps a storage JID to its *labelAccount.
var labelAccounts sync.Map

func labelAccountFor(deviceID string) *labelAccount {
	state, _ := labelAccounts.LoadOrStore(deviceID, &labelAccount{})
	return state.(*labelAccount)
}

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
// and returns every label value by ID (deleted ones included) and the
// mutation time of each labeled chat by raw association JID. whatsmeow emits
// no events for a full sync.
func readLabels(ctx context.Context, proc *appstate.Processor, fetch patchFetcher) (map[string]*waSyncAction.SyncActionValue, map[[2]string]int64, error) {
	labels := make(map[string]*waSyncAction.SyncActionValue)
	chats := make(map[[2]string]int64) // {label ID, chat JID}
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
			applyLabelMutation(labels, chats, mutation)
		}
		if !patches.HasMorePatches {
			return labels, chats, nil
		}
	}
}

func applyLabelMutation(labels map[string]*waSyncAction.SyncActionValue, chats map[[2]string]int64, mutation appstate.Mutation) {
	set := mutation.Operation == waServerSync.SyncdMutation_SET
	switch index := mutation.Index; {
	case len(index) >= 2 && index[0] == appstate.IndexLabelEdit:
		value := mutation.Action
		if !set || value.GetLabelEditAction() == nil {
			// A removed label keeps its ID taken, like a deleted one.
			value = &waSyncAction.SyncActionValue{
				Timestamp:       proto.Int64(mutation.Action.GetTimestamp()),
				LabelEditAction: &waSyncAction.LabelEditAction{Deleted: proto.Bool(true)},
			}
		}
		labels[index[1]] = value
	case len(index) >= 3 && index[0] == appstate.IndexLabelAssociationChat:
		key := [2]string{index[1], index[2]}
		if set && mutation.Action.GetLabelAssociationAction().GetLabeled() {
			chats[key] = mutation.Action.GetTimestamp()
		} else {
			delete(chats, key)
		}
	}
}

// LabelRecord maps a WhatsApp label value to its stored row.
func LabelRecord(id string, action *waSyncAction.LabelEditAction, updatedAt int64) (domainChatStorage.Label, error) {
	raw, err := proto.Marshal(action)
	return domainChatStorage.Label{
		ID: id, Name: action.GetName(), Color: int(action.GetColor()), Type: action.GetType().String(),
		Deleted: action.GetDeleted(), Action: raw, UpdatedAt: updatedAt,
	}, err
}

// A chat saved before its phone mapping was known keeps its original LID.
func labelChatKeys(ctx context.Context, client *whatsmeow.Client, raw string) ([]string, error) {
	jid, err := types.ParseJID(raw)
	if err != nil {
		return []string{raw}, nil
	}
	jid = jid.ToNonAD()
	keys := []string{jid.String()}
	if client == nil || client.Store == nil || client.Store.LIDs == nil {
		return keys, nil
	}
	other, err := client.Store.GetAltJID(ctx, jid)
	if err != nil || other.IsEmpty() {
		return keys, err
	}
	return append(keys, other.ToNonAD().String()), nil
}

// labelRows maps a label read to storage rows. Deleted labels stay as
// tombstones without chats. A phone and a LID association can name the same
// stored chat.
func labelRows(ctx context.Context, client *whatsmeow.Client, labels map[string]*waSyncAction.SyncActionValue, chats map[[2]string]int64) ([]domainChatStorage.Label, []domainChatStorage.ChatLabel, error) {
	records := make([]domainChatStorage.Label, 0, len(labels))
	for id, value := range labels {
		record, err := LabelRecord(id, value.GetLabelEditAction(), value.GetTimestamp())
		if err != nil {
			return nil, nil, err
		}
		records = append(records, record)
	}
	rows := make([]domainChatStorage.ChatLabel, 0, len(chats))
	for key, updatedAt := range chats {
		if value := labels[key[0]]; value == nil || value.GetLabelEditAction().GetDeleted() {
			continue
		}
		keys, err := labelChatKeys(ctx, client, key[1])
		if err != nil {
			return nil, nil, err
		}
		for _, jid := range keys {
			rows = append(rows, domainChatStorage.ChatLabel{ChatJID: jid, LabelID: key[0], UpdatedAt: updatedAt})
		}
	}
	return records, rows, nil
}

// readLabelRows reads every label and chat association from WhatsApp.
var readLabelRows = func(ctx context.Context, client *whatsmeow.Client) ([]domainChatStorage.Label, []domainChatStorage.ChatLabel, error) {
	proc := appstate.NewProcessor(&store.Device{AppState: labelReadStore{}, AppStateKeys: client.Store.AppStateKeys}, client.Log)
	internals := client.DangerousInternals()
	labels, chats, err := readLabels(ctx, proc, func(ctx context.Context, fromVersion uint64, snapshot bool) (*appstate.PatchList, error) {
		return internals.FetchAppStatePatches(ctx, appstate.WAPatchRegular, fromVersion, snapshot)
	})
	if err != nil {
		return nil, nil, err
	}
	return labelRows(ctx, client, labels, chats)
}

// fetchLabelChanges applies new "regular" patches through whatsmeow's own sync,
// lock and backoff. whatsmeow dispatches their events synchronously to
// handleClientEvent, so storage is current when it returns.
var fetchLabelChanges = func(ctx context.Context, client *whatsmeow.Client) error {
	return client.FetchAppState(ctx, appstate.WAPatchRegular, false, false)
}

// syncLocked retries once if a live change overtakes the snapshot. The caller
// holds mu, which live events cannot take: FetchAppState dispatches them inline.
func (state *labelAccount) syncLocked(ctx context.Context, client *whatsmeow.Client, repo domainChatStorage.LabelStore, deviceID string) error {
	for range 2 {
		state.eventMu.Lock()
		state.changed = false
		state.synced.Store(true)
		state.eventMu.Unlock()

		labels, chats, err := readLabelRows(ctx, client)
		state.eventMu.Lock()
		if err == nil && (state.changed || !state.synced.Load()) {
			state.eventMu.Unlock()
			continue
		}
		if err == nil {
			err = repo.ReplaceLabels(deviceID, labels, chats)
		}
		state.eventMu.Unlock()
		if err != nil {
			state.synced.Store(false)
		}
		return err
	}
	state.synced.Store(false)
	return errors.New("labels kept changing during the full read")
}

// LockLabels holds the account's label lock and makes sure its stored labels
// are complete: a full read the first time since startup. With refresh it
// then fetches newer changes, which label edits need for IDs and current
// values. Call unlock when done.
func LockLabels(ctx context.Context, client *whatsmeow.Client, repo domainChatStorage.LabelStore, refresh bool) (unlock func(), err error) {
	deviceID := StorageDeviceID(ctx, client)
	if deviceID == "" || client == nil || repo == nil {
		return nil, domainChatStorage.ErrMissingDeviceContext
	}
	state := labelAccountFor(deviceID)
	state.mu.Lock()
	if state.synced.Load() && refresh {
		err = fetchLabelChanges(ctx, client)
	}
	if err == nil && !state.synced.Load() {
		err = state.syncLocked(ctx, client, repo, deviceID)
	}
	if err != nil {
		// whatsmeow persists each patch before dispatching the whole fetch.
		// A failed later page can leave the session ahead of our labels.
		state.synced.Store(false)
		state.mu.Unlock()
		return nil, err
	}
	return state.mu.Unlock, nil
}

// MarkLabelsStale makes the account's next label write read every label first:
// after a new pairing (its labels may have been purged) or when storing a
// change failed after whatsmeow consumed it.
func MarkLabelsStale(deviceID string) {
	labelAccountFor(deviceID).synced.Store(false)
}

// scheduleLabelSync reads the labels in the background. After a full sync of
// the collection it always reads. On connect it tries once per account since
// startup, even if that read fails: sessions synced before GOWA stored labels
// never emitted them, and a failed read is retried by the next write.
func scheduleLabelSync(ctx context.Context, client *whatsmeow.Client, repo domainChatStorage.LabelStore, afterFullSync bool) {
	account := StorageDeviceID(ctx, client)
	if account == "" || repo == nil || client == nil || client.Store == nil || client.Store.AppState == nil {
		return
	}
	state := labelAccountFor(account)
	if !afterFullSync {
		// Before its first full sync the session lacks the keys; AppStateSyncComplete reads the labels then.
		version, _, err := client.Store.AppState.GetAppStateVersion(ctx, string(appstate.WAPatchRegular))
		if err != nil || version == 0 || !state.connectRead.CompareAndSwap(false, true) {
			return
		}
	}
	// Admit the read as a writer of the slot, so a purge waits for it instead
	// of finishing before ReplaceLabels writes the account's labels back.
	device, _ := DeviceFromContext(ctx)
	release, ok := device.BeginSend()
	if !ok {
		return
	}
	incomingMessageTasks.Go(func() {
		defer release()
		syncCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		state.mu.Lock()
		defer state.mu.Unlock()
		if err := state.syncLocked(syncCtx, client, repo, account); err != nil {
			logrus.WithError(err).WithField("device_id", account).Warn("[LABELS] Failed to read labels from WhatsApp")
		}
	})
}

// storeLabelAppState applies a live label edit or chat association to storage.
// whatsmeow emits events.AppState only for SET mutations, so a REMOVE reaches
// storage at the next full read.
func storeLabelAppState(ctx context.Context, evt *events.AppState, repo domainChatStorage.LabelStore, client *whatsmeow.Client) {
	if repo == nil || !isLabelAppState(evt) || evt.SyncActionValue == nil {
		return
	}
	deviceID := StorageDeviceID(ctx, client)
	if deviceID == "" {
		return
	}
	// Admitted like the background read, so a purge waits for this write.
	device, _ := DeviceFromContext(ctx)
	release, ok := device.BeginSend()
	if !ok {
		return
	}
	defer release()
	state := labelAccountFor(deviceID)
	state.eventMu.Lock()
	defer state.eventMu.Unlock()
	state.changed = true
	var err error
	switch index := evt.Index; {
	case index[0] == appstate.IndexLabelEdit && len(index) >= 2 && evt.LabelEditAction != nil:
		var record domainChatStorage.Label
		if record, err = LabelRecord(index[1], evt.LabelEditAction, evt.SyncActionValue.GetTimestamp()); err == nil {
			err = repo.UpsertLabel(deviceID, record)
		}
	case index[0] == appstate.IndexLabelAssociationChat && len(index) >= 3 && evt.LabelAssociationAction != nil:
		// Keep the original key on lookup failure, but require a fresh read.
		// shortcut: removing one spelling also clears the other, though WhatsApp
		// may still hold it, until the next full read. Removal patches clear
		// both; reconcile through a full read if one-spelling removals appear.
		var keys []string
		keys, err = labelChatKeys(ctx, client, index[2])
		for _, jid := range keys {
			if writeErr := repo.SetChatLabel(deviceID, jid, index[1], evt.LabelAssociationAction.GetLabeled(), evt.SyncActionValue.GetTimestamp()); writeErr != nil {
				err = writeErr
				break
			}
		}
	}
	if err != nil {
		MarkLabelsStale(deviceID)
		logrus.WithError(err).WithField("device_id", deviceID).Warn("[LABELS] Failed to store a label change")
	}
}
