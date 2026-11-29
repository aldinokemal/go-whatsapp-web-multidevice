package whatsapp

import (
	"context"
	"errors"
	"fmt"
	"sync"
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
)

// LabelFromAction builds the stored state of a label from a label_edit
// mutation. A label without an is_active flag counts as active.
func LabelFromAction(deviceID, labelID string, action *waSyncAction.LabelEditAction, updatedAt time.Time) *domainChatStorage.Label {
	label := &domainChatStorage.Label{
		DeviceID:   deviceID,
		ID:         labelID,
		Name:       action.GetName(),
		Color:      action.GetColor(),
		OrderIndex: action.GetOrderIndex(),
		Active:     true,
		Deleted:    action.GetDeleted(),
		UpdatedAt:  updatedAt,
	}
	if action.Type != nil {
		label.Type = action.GetType().String()
	}
	if action.IsActive != nil {
		label.Active = action.GetIsActive()
	}
	return label
}

// labelChatJIDs returns the chat JID a label link is stored under (the phone
// JID when a LID resolves) and, when it differs, the JID as WhatsApp sent it.
func labelChatJIDs(ctx context.Context, raw string, client *whatsmeow.Client) (stored, sent string, ok bool) {
	jid, err := types.ParseJID(raw)
	if err != nil || jid.IsEmpty() {
		return "", "", false
	}
	chat := jid.ToNonAD()
	sent = chat.String()
	if chat.Server == types.HiddenUserServer && client != nil {
		chat = NormalizeJIDFromLID(ctx, chat, client).ToNonAD()
	}
	return chat.String(), sent, true
}

func appStateTime(evt *events.AppState) time.Time {
	if ts := evt.GetTimestamp(); ts > 0 {
		return time.UnixMilli(ts).UTC()
	}
	return time.Now().UTC()
}

var labelLocks sync.Map // storage device ID -> *sync.Mutex

// LockLabels serializes the label writes of one device: app state events, API
// edits and a resync. It returns the unlock function.
func LockLabels(deviceID string) func() {
	value, _ := labelLocks.LoadOrStore(deviceID, &sync.Mutex{})
	mu := value.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// storeLabelAppState keeps chat storage in step with a label_edit or
// label_jid mutation, including the echo of the patches this device sends.
// An app state value replaces the previous one for its index, so the label
// row is written whole.
func storeLabelAppState(ctx context.Context, evt *events.AppState, deviceID string, client *whatsmeow.Client, repo domainChatStorage.IChatStorageRepository) error {
	if repo == nil || deviceID == "" || evt == nil || evt.SyncActionValue == nil || len(evt.Index) < 2 {
		return nil
	}
	defer LockLabels(deviceID)()
	switch evt.Index[0] {
	case appstate.IndexLabelEdit:
		if evt.LabelEditAction == nil {
			return nil
		}
		return repo.UpsertLabel(LabelFromAction(deviceID, evt.Index[1], evt.LabelEditAction, appStateTime(evt)))
	case appstate.IndexLabelAssociationChat:
		if len(evt.Index) < 3 || evt.LabelAssociationAction == nil {
			return nil
		}
		stored, sent, ok := labelChatJIDs(ctx, evt.Index[2], client)
		if !ok {
			return nil
		}
		return StoreLabelChat(repo, deviceID, evt.Index[1], stored, sent, evt.LabelAssociationAction.GetLabeled(), appStateTime(evt))
	}
	return nil
}

// StoreLabelChat records a chat added to or removed from a label under the
// stored JID. A row saved under the LID before it resolved is dropped, so one
// chat is never listed twice. The caller holds LockLabels.
func StoreLabelChat(repo domainChatStorage.IChatStorageRepository, deviceID, labelID, stored, sent string, labeled bool, at time.Time) error {
	if err := repo.SetLabelChat(deviceID, labelID, stored, labeled, at); err != nil {
		return err
	}
	if sent != "" && sent != stored {
		return repo.SetLabelChat(deviceID, labelID, sent, false, at)
	}
	return nil
}

// labelStateFromEvents collects the labels and label links of a full app
// state sync. Later mutations of the same index win.
func labelStateFromEvents(ctx context.Context, client *whatsmeow.Client, deviceID string, evts []any) ([]*domainChatStorage.Label, []*domainChatStorage.LabelChat) {
	labels := map[string]*domainChatStorage.Label{}
	var labelOrder []string
	type link struct{ labelID, chatJID string }
	links := map[link]*domainChatStorage.LabelChat{}
	var linkOrder []link

	for _, raw := range evts {
		evt, ok := raw.(*events.AppState)
		if !ok || evt.SyncActionValue == nil || len(evt.Index) < 2 {
			continue
		}
		switch evt.Index[0] {
		case appstate.IndexLabelEdit:
			if evt.LabelEditAction == nil {
				continue
			}
			if _, seen := labels[evt.Index[1]]; !seen {
				labelOrder = append(labelOrder, evt.Index[1])
			}
			labels[evt.Index[1]] = LabelFromAction(deviceID, evt.Index[1], evt.LabelEditAction, appStateTime(evt))
		case appstate.IndexLabelAssociationChat:
			if len(evt.Index) < 3 || evt.LabelAssociationAction == nil {
				continue
			}
			stored, _, ok := labelChatJIDs(ctx, evt.Index[2], client)
			if !ok {
				continue
			}
			key := link{labelID: evt.Index[1], chatJID: stored}
			if !evt.LabelAssociationAction.GetLabeled() {
				delete(links, key)
				continue
			}
			if _, seen := links[key]; !seen {
				linkOrder = append(linkOrder, key)
			}
			links[key] = &domainChatStorage.LabelChat{DeviceID: deviceID, LabelID: key.labelID, ChatJID: key.chatJID, UpdatedAt: appStateTime(evt)}
		}
	}

	outLabels := make([]*domainChatStorage.Label, 0, len(labelOrder))
	for _, id := range labelOrder {
		outLabels = append(outLabels, labels[id])
	}
	outLinks := make([]*domainChatStorage.LabelChat, 0, len(links))
	for _, key := range linkOrder {
		if chat, ok := links[key]; ok {
			outLinks = append(outLinks, chat)
			delete(links, key) // a link removed and added again is listed once
		}
	}
	return outLabels, outLinks
}

// ResyncLabels reads a snapshot of the "regular" app state collection, where
// labels and their chats live, and replaces the stored copy of the device with
// what it holds. Labels created before this device was paired only arrive this
// way. The device's label lock is held from the fetch to the replacement, so
// an app state event or API edit that lands meanwhile is applied after it.
//
// The snapshot is decoded apart from the client's own app state (see
// fetchAppStateSnapshot), so the client's settings and sync state are left
// alone and a resync does not send label webhooks.
func ResyncLabels(ctx context.Context, client *whatsmeow.Client, deviceID string, repo domainChatStorage.IChatStorageRepository) error {
	if client == nil || client.Store == nil {
		return fmt.Errorf("whatsapp client is not initialized")
	}
	if repo == nil || deviceID == "" {
		return fmt.Errorf("device identification required")
	}
	defer LockLabels(deviceID)()

	evts, err := fetchAppStateSnapshot(ctx, client, appstate.WAPatchRegular)
	if err != nil {
		return fmt.Errorf("failed to sync labels: %w", err)
	}

	labels, chats := labelStateFromEvents(ctx, client, deviceID, evts)
	if err := repo.ReplaceLabels(deviceID, labels, chats); err != nil {
		return fmt.Errorf("failed to store labels: %w", err)
	}
	logrus.Debugf("[LABEL] Snapshot for %s stored %d labels and %d label chats", deviceID, len(labels), len(chats))
	return nil
}

// fetchAppStateSnapshot downloads the current snapshot of an app state
// collection, with the patches that follow it, and returns its values as
// AppState events without dispatching them. whatsmeow only returns the values
// of a full sync while the client-wide EmitAppStateEventsOnFullSync flag is
// set, and a full sync also resets the client's stored version of the
// collection. Here the patches are decoded by a separate processor whose
// version and MACs live in memory, so the client's flag, its stored app state
// and its own syncs are not touched. Only the app state keys are read from the
// device store.
func fetchAppStateSnapshot(ctx context.Context, client *whatsmeow.Client, name appstate.WAPatchName) ([]any, error) {
	device := *client.Store
	device.AppState = newMemoryAppStateStore()
	proc := appstate.NewProcessor(&device, client.Log.Sub("LabelSync"))
	internals := client.DangerousInternals()

	var evts []any
	var state appstate.HashState
	wantSnapshot := true
	for {
		patches, err := internals.FetchAppStatePatches(ctx, name, state.Version, wantSnapshot)
		if err != nil {
			return nil, fmt.Errorf("failed to fetch app state %s: %w", name, err)
		}
		wantSnapshot = false
		mutations, newState, err := proc.DecodePatches(ctx, patches, state, true)
		if err != nil {
			if errors.Is(err, appstate.ErrKeyNotFound) {
				go internals.RequestMissingAppStateKeys(context.WithoutCancel(ctx), patches)
			}
			return nil, fmt.Errorf("failed to decode app state %s: %w", name, err)
		}
		state = newState
		for _, mutation := range mutations {
			if mutation.Operation == waServerSync.SyncdMutation_SET {
				evts = append(evts, &events.AppState{Index: mutation.Index, SyncActionValue: mutation.Action})
			}
		}
		if !patches.HasMorePatches {
			return evts, nil
		}
	}
}

// memoryAppStateStore keeps the version, hash and mutation MACs of one
// decoding run in memory. It backs fetchAppStateSnapshot, so decoding a
// snapshot does not overwrite the client's stored app state.
type memoryAppStateStore struct {
	mu      sync.Mutex
	version map[string]uint64
	hash    map[string][128]byte
	macs    map[string][]byte
}

func newMemoryAppStateStore() *memoryAppStateStore {
	return &memoryAppStateStore{version: map[string]uint64{}, hash: map[string][128]byte{}, macs: map[string][]byte{}}
}

func (s *memoryAppStateStore) PutAppStateVersion(_ context.Context, name string, version uint64, hash [128]byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.version[name], s.hash[name] = version, hash
	return nil
}

func (s *memoryAppStateStore) GetAppStateVersion(_ context.Context, name string) (uint64, [128]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.version[name], s.hash[name], nil
}

func (s *memoryAppStateStore) DeleteAppStateVersion(_ context.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.version, name)
	delete(s.hash, name)
	return nil
}

func (s *memoryAppStateStore) PutAppStateMutationMACs(_ context.Context, name string, _ uint64, mutations []store.AppStateMutationMAC) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, mutation := range mutations {
		s.macs[name+"\x00"+string(mutation.IndexMAC)] = mutation.ValueMAC
	}
	return nil
}

func (s *memoryAppStateStore) DeleteAppStateMutationMACs(_ context.Context, name string, indexMACs [][]byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, indexMAC := range indexMACs {
		delete(s.macs, name+"\x00"+string(indexMAC))
	}
	return nil
}

func (s *memoryAppStateStore) GetAppStateMutationMAC(_ context.Context, name string, indexMAC []byte) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.macs[name+"\x00"+string(indexMAC)], nil
}
