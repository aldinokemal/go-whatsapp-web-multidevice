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
	// groupHealAfterFunc arms pass timers; tests replace it to run passes by hand.
	groupHealAfterFunc = time.AfterFunc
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
	// generation changes whenever nameless entries are invalidated, so a pass
	// that started earlier cannot restore them.
	generation uint64
	// lookupCursor is the last group looked up individually by a pass that hit
	// groupHealLookupLimit; the next pass continues after it.
	lookupCursor string
}

type healOutcome int

const (
	healDone     healOutcome = iota
	healDeferred             // progress made, more groups left for the next pass
	healFailed               // an error; retried up to groupHealMaxFailures times
)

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
		state.generation++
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
		state.generation++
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
	state.timer = groupHealAfterFunc(delay, state.run)
}

func (state *groupHealState) run() {
	state.mu.Lock()
	state.timer = nil
	state.lastRun = time.Now()
	client, repo := state.client, state.repo
	generation, cursor := state.generation, state.lookupCursor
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

	outcome, nextCursor := state.pass(client, repo, skip, cursor)

	state.mu.Lock()
	defer state.mu.Unlock()
	state.lookupCursor = nextCursor
	if state.generation == generation {
		for jid := range skip {
			state.nameless[jid] = struct{}{}
		}
	}
	switch outcome {
	case healDone:
		state.failures = 0
	case healDeferred:
		state.failures = 0
		state.armLocked(0) // continue after groupHealMinInterval
	case healFailed:
		if state.failures++; state.failures < groupHealMaxFailures {
			state.armLocked(0) // retry after groupHealMinInterval
		}
	}
}

// pass fills placeholders and adds groups without a subject to skip. Missing
// groups are looked up in order after cursor; it returns where to continue.
func (state *groupHealState) pass(client *whatsmeow.Client, repo domainChatStorage.IChatStorageRepository, skip map[string]struct{}, cursor string) (healOutcome, string) {
	deviceID := state.deviceID
	placeholders, err := repo.(domainChatStorage.PlaceholderGroupLister).ListPlaceholderGroupChats(deviceID)
	if err != nil {
		logrus.Warnf("Failed to list unnamed group chats: %v", err)
		return healFailed, cursor
	}
	pending := make(map[string]struct{}, len(placeholders))
	for _, jid := range placeholders {
		if _, nameless := skip[jid]; !nameless {
			pending[jid] = struct{}{}
		}
	}
	if len(pending) == 0 {
		return healDone, ""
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
		return healFailed, cursor
	}

	failed, filled := false, 0
	fill := func(jid, subject string) {
		if strings.TrimSpace(subject) == "" {
			skip[jid] = struct{}{}
			return
		}
		// Only a placeholder is replaced, so a rename written meanwhile wins.
		if err := repo.FillGroupSubject(deviceID, jid, strings.TrimSpace(subject)); err != nil {
			logrus.Warnf("Failed to fill group subject for %s: %v", jid, err)
			failed = true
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
	// Start after the cursor, so groups that keep failing cannot use up every pass.
	start, _ := slices.BinarySearch(missing, cursor)
	if start < len(missing) && missing[start] == cursor {
		start++
	}
	missing = append(missing[start:], missing[:start]...)
	deferred, nextCursor := false, ""
	for i, jid := range missing {
		if i == groupHealLookupLimit {
			deferred, nextCursor = true, missing[i-1]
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
			failed = true
		case info == nil:
			skip[jid] = struct{}{}
		default:
			fill(jid, info.Name)
		}
	}
	if filled > 0 {
		logrus.Infof("Named %d group chats from the joined-groups list", filled)
	}
	switch {
	case failed:
		return healFailed, nextCursor
	case deferred:
		return healDeferred, nextCursor
	}
	return healDone, ""
}
