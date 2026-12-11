package whatsapp

import (
	"context"
	"errors"
	"slices"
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
	// groupHealMinInterval spaces passes, including retries, per device.
	groupHealMinInterval = 5 * time.Minute
	groupHealTimeout     = 30 * time.Second
	// groupHealMaxFailures stops retrying until the next trigger.
	groupHealMaxFailures = 3
	// groupHealLookupLimit bounds per-group lookups for groups missing from the
	// joined-groups list, which WhatsApp caps at 500 groups.
	groupHealLookupLimit = 10

	groupHeals        sync.Map // device JID -> *groupHealState
	getJoinedGroupsFn = func(ctx context.Context, client *whatsmeow.Client) ([]*types.GroupInfo, error) {
		return client.GetJoinedGroups(ctx)
	}
	groupHealClientReady = func(client *whatsmeow.Client) bool {
		return client.IsConnected() && client.IsLoggedIn()
	}
	// groupHealPassDone is a test hook called after every pass.
	groupHealPassDone func(deviceID string)
)

type groupHealState struct {
	deviceID string
	mu       sync.Mutex
	// The latest client and repository that asked; a pass always uses these.
	client   *whatsmeow.Client
	repo     domainChatStorage.IChatStorageRepository
	timer    *time.Timer
	lastRun  time.Time
	failures int
	// WhatsApp reports no subject for these groups, or the account has left them.
	// They do not trigger passes until the next connection clears the set.
	nameless map[string]struct{}
}

// scheduleGroupSubjectHeal queues one heal pass for the client's account.
// groupJID, when set, is the placeholder that prompted it; an empty groupJID
// is a new connection, which also re-checks groups that had no subject.
func scheduleGroupSubjectHeal(client *whatsmeow.Client, repo domainChatStorage.IChatStorageRepository, groupJID string) {
	deviceID := groupNameCacheDeviceID(client)
	if _, ok := repo.(domainChatStorage.PlaceholderGroupLister); deviceID == "" || !ok {
		return
	}
	value, _ := groupHeals.LoadOrStore(deviceID, &groupHealState{deviceID: deviceID, nameless: map[string]struct{}{}})
	state := value.(*groupHealState)

	state.mu.Lock()
	defer state.mu.Unlock()
	state.client, state.repo = client, repo
	if groupJID == "" {
		clear(state.nameless)
		state.failures = 0
	} else if _, skip := state.nameless[groupJID]; skip {
		return
	}
	state.armLocked(groupHealDelay)
}

// forgetNamelessGroup makes a group eligible again, for example after a rejoin.
func forgetNamelessGroup(deviceID, groupJID string) {
	if value, ok := groupHeals.Load(deviceID); ok {
		state := value.(*groupHealState)
		state.mu.Lock()
		delete(state.nameless, groupJID)
		state.mu.Unlock()
	}
}

func (state *groupHealState) armLocked(delay time.Duration) {
	if state.timer != nil {
		return
	}
	if next := time.Until(state.lastRun.Add(groupHealMinInterval)); next > delay {
		delay = next
	}
	state.timer = time.AfterFunc(delay, state.run)
}

func (state *groupHealState) run() {
	state.mu.Lock()
	state.timer = nil
	state.lastRun = time.Now()
	client, repo := state.client, state.repo
	skip := make(map[string]struct{}, len(state.nameless))
	for jid := range state.nameless {
		skip[jid] = struct{}{}
	}
	state.mu.Unlock()
	if groupHealPassDone != nil {
		defer groupHealPassDone(state.deviceID)
	}

	if groupNameCacheDeviceID(client) != state.deviceID {
		// The account logged out or the slot re-paired; a new login schedules its own pass.
		state.mu.Lock()
		if state.timer == nil {
			groupHeals.CompareAndDelete(state.deviceID, state)
		}
		state.mu.Unlock()
		return
	}
	if !groupHealClientReady(client) {
		return // the next Connected event schedules a pass
	}

	complete := state.pass(client, repo, skip)

	state.mu.Lock()
	defer state.mu.Unlock()
	for jid := range skip {
		state.nameless[jid] = struct{}{}
	}
	if complete {
		state.failures = 0
		return
	}
	if state.failures++; state.failures < groupHealMaxFailures {
		state.armLocked(0) // retry after groupHealMinInterval
	}
}

// pass fills placeholders and adds groups without a subject to skip. It reports
// false when work is left that a later pass should retry.
func (state *groupHealState) pass(client *whatsmeow.Client, repo domainChatStorage.IChatStorageRepository, skip map[string]struct{}) bool {
	deviceID := state.deviceID
	placeholders, err := repo.(domainChatStorage.PlaceholderGroupLister).ListPlaceholderGroupChats(deviceID)
	if err != nil {
		logrus.Warnf("Failed to list unnamed group chats: %v", err)
		return false
	}
	pending := make(map[string]struct{}, len(placeholders))
	for _, jid := range placeholders {
		if _, nameless := skip[jid]; !nameless {
			pending[jid] = struct{}{}
		}
	}
	if len(pending) == 0 {
		return true
	}

	// Space requests, not passes: the database query above may have taken a while.
	state.mu.Lock()
	state.lastRun = time.Now()
	state.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), groupHealTimeout)
	groups, err := getJoinedGroupsFn(ctx, client)
	cancel()
	if err != nil {
		logrus.Warnf("Failed to list joined groups to name %d group chats: %v", len(pending), err)
		return false
	}

	complete, filled := true, 0
	fill := func(jid, subject string) {
		if strings.TrimSpace(subject) == "" {
			skip[jid] = struct{}{}
			return
		}
		// Only a placeholder is replaced, so a rename written meanwhile wins.
		if err := repo.FillGroupSubject(deviceID, jid, strings.TrimSpace(subject)); err != nil {
			logrus.Warnf("Failed to fill group subject for %s: %v", jid, err)
			complete = false
			return
		}
		filled++
	}
	for _, group := range groups {
		if group == nil {
			continue
		}
		jid := group.JID.ToNonAD().String()
		if _, wanted := pending[jid]; wanted {
			delete(pending, jid)
			fill(jid, group.Name)
		}
	}

	// The joined-groups list holds at most 500 groups, so a missing group may
	// still be joined. Ask about a bounded number per pass.
	missing := make([]string, 0, len(pending))
	for jid := range pending {
		missing = append(missing, jid)
	}
	slices.Sort(missing)
	for i, jid := range missing {
		if i == groupHealLookupLimit {
			complete = false
			break
		}
		parsed, err := types.ParseJID(jid)
		if err != nil {
			skip[jid] = struct{}{}
			continue
		}
		groupSubjectFetchSlots <- struct{}{}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		info, err := fetchGroupInfoFn(ctx, client, parsed)
		cancel()
		<-groupSubjectFetchSlots
		switch {
		case errors.Is(err, whatsmeow.ErrNotInGroup) || errors.Is(err, whatsmeow.ErrGroupNotFound):
			skip[jid] = struct{}{} // left or deleted: the subject can no longer be read
		case err != nil:
			logrus.Warnf("Failed to resolve group subject for %s: %v", jid, err)
			complete = false
		case info == nil:
			skip[jid] = struct{}{}
		default:
			fill(jid, info.Name)
		}
	}
	if filled > 0 {
		logrus.Infof("Named %d group chats from the joined-groups list", filled)
	}
	return complete
}
