package whatsapp

import (
	"context"
	"strings"
	"sync"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

// Group chats can keep a "Group <id>" name when the per-group lookup is skipped:
// at most a few run at once, and the rest wait for that group's next message.
// A quiet group may never send one. The heal pass fills every placeholder on a
// device from a single joined-groups request instead of one request per group.

var (
	// groupHealDelay lets a history import or a burst of offline messages settle first.
	groupHealDelay = 20 * time.Second
	// groupHealMinInterval bounds joined-groups requests per device.
	groupHealMinInterval = 5 * time.Minute
	groupHealTimeout     = 30 * time.Second

	groupHeals        sync.Map // device JID -> *groupHealState
	getJoinedGroupsFn = func(ctx context.Context, client *whatsmeow.Client) ([]*types.GroupInfo, error) {
		return client.GetJoinedGroups(ctx)
	}
)

type groupHealState struct {
	mu        sync.Mutex
	scheduled bool
	lastRun   time.Time
	// WhatsApp lists these groups without a subject (the app shows member names).
	// Their placeholders stay, and they never trigger another request.
	nameless map[string]struct{}
}

// scheduleGroupSubjectHeal queues one heal pass for the client's account.
// groupJID, when set, is the placeholder that prompted it.
func scheduleGroupSubjectHeal(client *whatsmeow.Client, repo domainChatStorage.IChatStorageRepository, groupJID string) {
	deviceID := groupNameCacheDeviceID(client)
	lister, ok := repo.(domainChatStorage.PlaceholderGroupLister)
	if deviceID == "" || !ok {
		return
	}
	value, _ := groupHeals.LoadOrStore(deviceID, &groupHealState{nameless: map[string]struct{}{}})
	state := value.(*groupHealState)

	state.mu.Lock()
	defer state.mu.Unlock()
	if _, nameless := state.nameless[groupJID]; (groupJID != "" && nameless) || state.scheduled {
		return
	}
	delay := groupHealDelay
	if next := time.Until(state.lastRun.Add(groupHealMinInterval)); next > delay {
		delay = next
	}
	state.scheduled = true
	time.AfterFunc(delay, func() { state.run(client, lister, repo, deviceID) })
}

func (state *groupHealState) run(client *whatsmeow.Client, lister domainChatStorage.PlaceholderGroupLister, repo domainChatStorage.IChatStorageRepository, deviceID string) {
	state.mu.Lock()
	state.scheduled = false
	state.lastRun = time.Now()
	nameless := make(map[string]struct{}, len(state.nameless))
	for jid := range state.nameless {
		nameless[jid] = struct{}{}
	}
	state.mu.Unlock()

	// The slot may have logged out or re-paired as another account since.
	if groupNameCacheDeviceID(client) != deviceID {
		return
	}
	placeholders, err := lister.ListPlaceholderGroupChats(deviceID)
	if err != nil {
		logrus.Warnf("Failed to list unnamed group chats: %v", err)
		return
	}
	pending := make(map[string]struct{}, len(placeholders))
	for _, jid := range placeholders {
		if _, skip := nameless[jid]; !skip {
			pending[jid] = struct{}{}
		}
	}
	if len(pending) == 0 {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), groupHealTimeout)
	groups, err := getJoinedGroupsFn(ctx, client)
	cancel()
	if err != nil {
		logrus.Warnf("Failed to list joined groups to name %d group chats: %v", len(pending), err)
		return
	}

	filled := 0
	for _, group := range groups {
		if group == nil {
			continue
		}
		jid := group.JID.ToNonAD().String()
		if _, wanted := pending[jid]; !wanted {
			continue
		}
		delete(pending, jid)
		subject := strings.TrimSpace(group.Name)
		if subject == "" {
			nameless[jid] = struct{}{}
			continue
		}
		// Only a placeholder is replaced, so a rename written meanwhile wins.
		if err := repo.FillGroupSubject(deviceID, jid, subject); err != nil {
			logrus.Warnf("Failed to fill group subject for %s: %v", jid, err)
			continue
		}
		filled++
	}
	// Groups the account has left are not listed. Their names cannot be read
	// any more, so they are not asked about again either.
	for jid := range pending {
		nameless[jid] = struct{}{}
	}

	state.mu.Lock()
	for jid := range nameless {
		state.nameless[jid] = struct{}{}
	}
	state.mu.Unlock()
	if filled > 0 {
		logrus.Infof("Named %d group chats from the joined-groups list", filled)
	}
}
