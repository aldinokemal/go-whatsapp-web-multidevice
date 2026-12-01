package chatstorage

import (
	"fmt"
	"testing"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/stretchr/testify/require"
)

func TestSQLiteRepositoryStoresAndLooksUpChatwootMessageLinks(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	now := time.Date(2026, time.June, 6, 10, 0, 0, 0, time.UTC)

	link := &domainChatStorage.ChatwootMessageLink{
		DeviceID:                     "device-a@s.whatsapp.net",
		WhatsAppMessageID:            "wa-1",
		WhatsAppChatJID:              "628123456789@s.whatsapp.net",
		ChatwootMessageID:            101,
		ChatwootConversationID:       202,
		ChatwootInboxID:              303,
		ChatwootContactInboxSourceID: "628123456789@s.whatsapp.net",
		SourceID:                     "WAID:wa-1",
		Direction:                    "incoming",
		IsRead:                       false,
		CreatedAt:                    now,
		UpdatedAt:                    now,
	}

	if err := repo.UpsertChatwootMessageLink(link); err != nil {
		t.Fatalf("upsert link: %v", err)
	}

	byWA, err := repo.GetChatwootMessageLinkByWhatsAppID(link.DeviceID, link.WhatsAppMessageID)
	if err != nil {
		t.Fatalf("lookup by whatsapp id: %v", err)
	}
	if byWA == nil {
		t.Fatal("expected link by whatsapp id")
	}
	if byWA.ChatwootMessageID != 101 || byWA.ChatwootConversationID != 202 || byWA.SourceID != "WAID:wa-1" {
		t.Fatalf("unexpected link by whatsapp id: %+v", byWA)
	}

	byCW, err := repo.ListChatwootMessageLinksByChatwootID(link.DeviceID, link.ChatwootMessageID)
	if err != nil {
		t.Fatalf("lookup by chatwoot id: %v", err)
	}
	if len(byCW) != 1 {
		t.Fatalf("links by chatwoot id = %d, want 1", len(byCW))
	}
	if byCW[0].WhatsAppMessageID != "wa-1" || byCW[0].WhatsAppChatJID != link.WhatsAppChatJID {
		t.Fatalf("unexpected link by chatwoot id: %+v", byCW[0])
	}

	link.ChatwootConversationID = 404
	link.IsRead = true
	if err := repo.UpsertChatwootMessageLink(link); err != nil {
		t.Fatalf("update link: %v", err)
	}

	updated, err := repo.GetChatwootMessageLinkByWhatsAppID(link.DeviceID, link.WhatsAppMessageID)
	if err != nil {
		t.Fatalf("lookup updated link: %v", err)
	}
	if updated.ChatwootConversationID != 404 || !updated.IsRead {
		t.Fatalf("expected updated link, got %+v", updated)
	}
}

func TestSQLiteRepositoryListsEveryLinkOfAChatwootMessage(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	t0 := time.Date(2026, time.October, 21, 12, 0, 0, 0, time.UTC)
	// Written out of order: the list follows created_at.
	for _, l := range []struct {
		device, id string
		message    int
		created    time.Time
	}{
		{"dev", "wa-3", 90, t0.Add(2 * time.Second)},
		{"dev", "wa-1", 90, t0},
		{"dev", "wa-2", 90, t0.Add(time.Second)},
		{"other", "wa-9", 90, t0},
		{"dev", "wa-8", 91, t0},
	} {
		if err := repo.UpsertChatwootMessageLink(&domainChatStorage.ChatwootMessageLink{DeviceID: l.device, WhatsAppMessageID: l.id,
			WhatsAppChatJID: "5500900000001@s.whatsapp.net", ChatwootMessageID: l.message, Direction: "outgoing", CreatedAt: l.created}); err != nil {
			t.Fatalf("upsert %s: %v", l.id, err)
		}
	}
	links, err := repo.ListChatwootMessageLinksByChatwootID("dev", 90)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	ids := []string{}
	for _, link := range links {
		ids = append(ids, link.WhatsAppMessageID)
	}
	if fmt.Sprint(ids) != "[wa-1 wa-2 wa-3]" {
		t.Fatalf("links = %v, want [wa-1 wa-2 wa-3]", ids)
	}
}

func TestSQLiteRepositoryChatwootMessageLinksAreDeviceScoped(t *testing.T) {
	repo := newTestSQLiteRepository(t)

	if err := repo.UpsertChatwootMessageLink(&domainChatStorage.ChatwootMessageLink{
		DeviceID:          "device-a@s.whatsapp.net",
		WhatsAppMessageID: "same-wa-id",
		WhatsAppChatJID:   "628111111111@s.whatsapp.net",
		ChatwootMessageID: 10,
		SourceID:          "WAID:same-wa-id",
		Direction:         "incoming",
	}); err != nil {
		t.Fatalf("upsert device A link: %v", err)
	}
	if err := repo.UpsertChatwootMessageLink(&domainChatStorage.ChatwootMessageLink{
		DeviceID:          "device-b@s.whatsapp.net",
		WhatsAppMessageID: "same-wa-id",
		WhatsAppChatJID:   "628222222222@s.whatsapp.net",
		ChatwootMessageID: 20,
		SourceID:          "WAID:same-wa-id",
		Direction:         "incoming",
	}); err != nil {
		t.Fatalf("upsert device B link: %v", err)
	}

	linkA, err := repo.GetChatwootMessageLinkByWhatsAppID("device-a@s.whatsapp.net", "same-wa-id")
	if err != nil {
		t.Fatalf("lookup device A: %v", err)
	}
	linkB, err := repo.GetChatwootMessageLinkByWhatsAppID("device-b@s.whatsapp.net", "same-wa-id")
	if err != nil {
		t.Fatalf("lookup device B: %v", err)
	}

	if linkA.ChatwootMessageID != 10 {
		t.Fatalf("device A chatwoot id = %d, want 10", linkA.ChatwootMessageID)
	}
	if linkB.ChatwootMessageID != 20 {
		t.Fatalf("device B chatwoot id = %d, want 20", linkB.ChatwootMessageID)
	}

	if err := repo.DeleteDeviceData("device-a@s.whatsapp.net"); err != nil {
		t.Fatalf("delete device A data: %v", err)
	}
	linkA, err = repo.GetChatwootMessageLinkByWhatsAppID("device-a@s.whatsapp.net", "same-wa-id")
	if err != nil {
		t.Fatalf("lookup deleted device A: %v", err)
	}
	if linkA != nil {
		t.Fatalf("expected device A link to be deleted, got %+v", linkA)
	}

	linkB, err = repo.GetChatwootMessageLinkByWhatsAppID("device-b@s.whatsapp.net", "same-wa-id")
	if err != nil {
		t.Fatalf("lookup remaining device B: %v", err)
	}
	if linkB == nil || linkB.ChatwootMessageID != 20 {
		t.Fatalf("expected device B link to remain, got %+v", linkB)
	}
}

func TestSQLiteRepositoryGetsLatestUnreadIncomingChatwootMessageLinkByChat(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	deviceID := "device-a@s.whatsapp.net"
	chatJID := "628123456789@s.whatsapp.net"

	links := []*domainChatStorage.ChatwootMessageLink{
		{
			DeviceID:          deviceID,
			WhatsAppMessageID: "old-unread",
			WhatsAppChatJID:   chatJID,
			ChatwootMessageID: 11,
			Direction:         "incoming",
			IsRead:            false,
			UpdatedAt:         time.Date(2026, time.June, 6, 9, 0, 0, 0, time.UTC),
		},
		{
			DeviceID:          deviceID,
			WhatsAppMessageID: "latest-unread",
			WhatsAppChatJID:   chatJID,
			ChatwootMessageID: 12,
			Direction:         "incoming",
			IsRead:            false,
			UpdatedAt:         time.Date(2026, time.June, 6, 10, 0, 0, 0, time.UTC),
		},
		{
			DeviceID:          deviceID,
			WhatsAppMessageID: "outgoing",
			WhatsAppChatJID:   chatJID,
			ChatwootMessageID: 13,
			Direction:         "outgoing",
			IsRead:            false,
			UpdatedAt:         time.Date(2026, time.June, 6, 11, 0, 0, 0, time.UTC),
		},
		{
			DeviceID:          deviceID,
			WhatsAppMessageID: "read",
			WhatsAppChatJID:   chatJID,
			ChatwootMessageID: 14,
			Direction:         "incoming",
			IsRead:            true,
			UpdatedAt:         time.Date(2026, time.June, 6, 12, 0, 0, 0, time.UTC),
		},
	}
	for _, link := range links {
		if err := repo.UpsertChatwootMessageLink(link); err != nil {
			t.Fatalf("upsert %s: %v", link.WhatsAppMessageID, err)
		}
	}

	link, err := repo.GetLatestUnreadChatwootMessageLinkByChat(deviceID, chatJID)
	if err != nil {
		t.Fatalf("lookup latest unread: %v", err)
	}
	if link == nil || link.WhatsAppMessageID != "latest-unread" {
		t.Fatalf("latest unread = %+v, want latest-unread", link)
	}

	link.IsRead = true
	if err := repo.UpsertChatwootMessageLink(link); err != nil {
		t.Fatalf("mark latest read: %v", err)
	}
	next, err := repo.GetLatestUnreadChatwootMessageLinkByChat(deviceID, chatJID)
	if err != nil {
		t.Fatalf("lookup next unread: %v", err)
	}
	if next == nil || next.WhatsAppMessageID != "old-unread" {
		t.Fatalf("next unread = %+v, want old-unread", next)
	}
}

func TestSQLiteRepositoryGetsLatestChatwootMessageLinkByConversation(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	conversationID := 202

	links := []*domainChatStorage.ChatwootMessageLink{
		{
			DeviceID:               "device-a@s.whatsapp.net",
			WhatsAppMessageID:      "old",
			WhatsAppChatJID:        "628111111111@s.whatsapp.net",
			ChatwootMessageID:      11,
			ChatwootConversationID: conversationID,
			UpdatedAt:              time.Date(2026, time.June, 6, 9, 0, 0, 0, time.UTC),
		},
		{
			DeviceID:               "device-b@s.whatsapp.net",
			WhatsAppMessageID:      "latest",
			WhatsAppChatJID:        "628222222222@s.whatsapp.net",
			ChatwootMessageID:      12,
			ChatwootConversationID: conversationID,
			UpdatedAt:              time.Date(2026, time.June, 6, 10, 0, 0, 0, time.UTC),
		},
		{
			DeviceID:               "device-c@s.whatsapp.net",
			WhatsAppMessageID:      "other-conversation",
			WhatsAppChatJID:        "628333333333@s.whatsapp.net",
			ChatwootMessageID:      13,
			ChatwootConversationID: 303,
			UpdatedAt:              time.Date(2026, time.June, 6, 11, 0, 0, 0, time.UTC),
		},
	}
	for _, link := range links {
		if err := repo.UpsertChatwootMessageLink(link); err != nil {
			t.Fatalf("upsert %s: %v", link.WhatsAppMessageID, err)
		}
	}

	link, err := repo.GetLatestChatwootMessageLinkByConversation(conversationID, 0, true, 0)
	if err != nil {
		t.Fatalf("lookup latest conversation link: %v", err)
	}
	if link == nil || link.WhatsAppMessageID != "latest" || link.DeviceID != "device-b@s.whatsapp.net" {
		t.Fatalf("latest conversation link = %+v, want device-b/latest", link)
	}
}

func TestSQLiteRepositoryConversationLookupExcludesLegacyZeroInPerDeviceMode(t *testing.T) {
	repo := newTestSQLiteRepository(t)

	// A pre-migration legacy link (account id 0) for conversation 9. Chatwoot
	// numbers conversations per account, so account 7 can also have a conversation
	// 9 — the legacy row must not be allowed to satisfy that account's reply.
	legacy := &domainChatStorage.ChatwootMessageLink{
		DeviceID:               "legacy-dev",
		WhatsAppMessageID:      "legacy-1",
		WhatsAppChatJID:        "628000000000@s.whatsapp.net",
		ChatwootConversationID: 9,
		ChatwootAccountID:      0,
		Direction:              "incoming",
	}
	if err := repo.UpsertChatwootMessageLink(legacy); err != nil {
		t.Fatalf("upsert legacy link: %v", err)
	}

	// Per-device mode: account 7 webhook must NOT match the account-0 legacy row.
	got, err := repo.GetLatestChatwootMessageLinkByConversation(9, 7, false, 0)
	if err != nil {
		t.Fatalf("scoped lookup: %v", err)
	}
	if got != nil {
		t.Fatalf("per-device lookup must not match legacy account-0 link, got %+v", got)
	}

	// Legacy mode: the account-0 wildcard still resolves the historical link.
	got, err = repo.GetLatestChatwootMessageLinkByConversation(9, 7, true, 0)
	if err != nil {
		t.Fatalf("legacy lookup: %v", err)
	}
	if got == nil || got.DeviceID != "legacy-dev" {
		t.Fatalf("legacy-mode lookup should match account-0 link, got %+v", got)
	}
}

func TestSQLiteRepositoryBackfillChatwootMessageLinkAccount(t *testing.T) {
	repo := newTestSQLiteRepository(t)

	legacyLink := &domainChatStorage.ChatwootMessageLink{
		DeviceID:               "legacy-dev",
		WhatsAppMessageID:      "legacy-1",
		WhatsAppChatJID:        "628000000000@s.whatsapp.net",
		ChatwootConversationID: 9,
		ChatwootAccountID:      0,
		Direction:              "incoming",
	}
	scopedLink := &domainChatStorage.ChatwootMessageLink{
		DeviceID:               "scoped-dev",
		WhatsAppMessageID:      "scoped-1",
		WhatsAppChatJID:        "628111111111@s.whatsapp.net",
		ChatwootConversationID: 10,
		ChatwootAccountID:      7,
		Direction:              "incoming",
	}
	for _, l := range []*domainChatStorage.ChatwootMessageLink{legacyLink, scopedLink} {
		if err := repo.UpsertChatwootMessageLink(l); err != nil {
			t.Fatalf("upsert %s: %v", l.WhatsAppMessageID, err)
		}
	}

	n, err := repo.BackfillChatwootMessageLinkAccount(5)
	if err != nil {
		t.Fatalf("backfill: %v", err)
	}
	if n != 1 {
		t.Fatalf("backfill rows affected = %d, want 1 (only the account-0 row)", n)
	}

	got, err := repo.GetChatwootMessageLinkByWhatsAppID("legacy-dev", "legacy-1")
	if err != nil || got == nil {
		t.Fatalf("get legacy link: %v (%v)", err, got)
	}
	if got.ChatwootAccountID != 5 {
		t.Fatalf("legacy link account id = %d, want 5 after backfill", got.ChatwootAccountID)
	}

	got, err = repo.GetChatwootMessageLinkByWhatsAppID("scoped-dev", "scoped-1")
	if err != nil || got == nil {
		t.Fatalf("get scoped link: %v (%v)", err, got)
	}
	if got.ChatwootAccountID != 7 {
		t.Fatalf("non-zero link account id = %d, want untouched 7", got.ChatwootAccountID)
	}

	// Idempotent: a second run finds nothing left at 0.
	n, err = repo.BackfillChatwootMessageLinkAccount(5)
	if err != nil {
		t.Fatalf("second backfill: %v", err)
	}
	if n != 0 {
		t.Fatalf("second backfill rows affected = %d, want 0", n)
	}
}

func TestSQLiteRepositoryChatwootForwardQueueLifecycle(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	now := time.Date(2026, time.June, 6, 10, 0, 0, 0, time.UTC)

	err := repo.EnqueueChatwootForwardEvent(&domainChatStorage.ChatwootForwardEvent{
		DeviceID:          "device-a@s.whatsapp.net",
		EventName:         "message",
		WhatsAppMessageID: "wa-queue-1",
		PayloadJSON:       `{"payload":{"id":"wa-queue-1"}}`,
		LastError:         "chatwoot down",
		NextAttemptAt:     now,
	})
	if err != nil {
		t.Fatalf("enqueue retry: %v", err)
	}

	early, err := repo.ClaimNextChatwootForwardEvent(now.Add(-time.Second), now)
	require.NoError(t, err)
	require.Nil(t, early, "a job is not claimed before it is due")

	firstLease := now.Add(30 * time.Second)
	claimed, err := repo.ClaimNextChatwootForwardEvent(now, firstLease)
	require.NoError(t, err)
	require.NotNil(t, claimed)
	require.Equal(t, "device-a@s.whatsapp.net", claimed.DeviceID)
	require.Equal(t, "wa-queue-1", claimed.WhatsAppMessageID)
	require.Zero(t, claimed.Attempts)
	other, err := repo.ClaimNextChatwootForwardEvent(now, firstLease)
	require.NoError(t, err)
	require.Nil(t, other, "a second worker cannot take an active delivery")

	// Simulate a crash. A replacement worker reclaims the job after expiry.
	// The original worker cannot delete or postpone the replacement's claim.
	secondLease := firstLease.Add(time.Minute)
	other, err = repo.ClaimNextChatwootForwardEvent(firstLease, secondLease)
	require.NoError(t, err)
	require.Equal(t, claimed.ID, other.ID)
	require.Equal(t, 1, other.Attempts, "the interrupted delivery may already exist in Chatwoot")
	require.Error(t, repo.MarkChatwootForwardEventDone(claimed.ID, firstLease))
	require.Error(t, repo.MarkChatwootForwardEventFailed(claimed.ID, firstLease, "stale failure", now))

	nextAttempt := now.Add(2 * time.Minute)
	if err := repo.MarkChatwootForwardEventFailed(other.ID, secondLease, "still down", nextAttempt); err != nil {
		t.Fatalf("mark retry failed: %v", err)
	}

	early, err = repo.ClaimNextChatwootForwardEvent(nextAttempt.Add(-time.Second), nextAttempt)
	require.NoError(t, err)
	require.Nil(t, early, "a failed job waits for its backoff")

	// A job that has not failed yet goes before a backed-off retry, even one due earlier.
	require.NoError(t, repo.EnqueueChatwootForwardEvent(&domainChatStorage.ChatwootForwardEvent{
		DeviceID: "device-a@s.whatsapp.net", EventName: "message", WhatsAppMessageID: "wa-queue-2",
		PayloadJSON: `{"payload":{"id":"wa-queue-2"}}`, NextAttemptAt: nextAttempt.Add(time.Second),
	}))
	freshLease := nextAttempt.Add(time.Minute)
	fresh, err := repo.ClaimNextChatwootForwardEvent(nextAttempt.Add(time.Second), freshLease)
	require.NoError(t, err)
	require.Equal(t, "wa-queue-2", fresh.WhatsAppMessageID)
	require.NoError(t, repo.MarkChatwootForwardEventDone(fresh.ID, freshLease))

	finalLease := nextAttempt.Add(2 * time.Minute)
	claimed, err = repo.ClaimNextChatwootForwardEvent(nextAttempt.Add(time.Second), finalLease)
	require.NoError(t, err)
	require.Equal(t, "wa-queue-1", claimed.WhatsAppMessageID)
	require.Equal(t, 2, claimed.Attempts)
	require.Equal(t, "still down", claimed.LastError)
	if err := repo.MarkChatwootForwardEventDone(claimed.ID, finalLease); err != nil {
		t.Fatalf("mark retry done: %v", err)
	}
	early, err = repo.ClaimNextChatwootForwardEvent(nextAttempt.Add(time.Hour), nextAttempt.Add(2*time.Hour))
	require.NoError(t, err)
	require.Nil(t, early, "a completed job is removed")

	// Enqueue checks the lease against the real clock.
	active := &domainChatStorage.ChatwootForwardEvent{
		DeviceID: "device-a@s.whatsapp.net", EventName: "message", WhatsAppMessageID: "wa-queue-3",
		PayloadJSON: `{"payload":{"id":"wa-queue-3"}}`, NextAttemptAt: now,
	}
	require.NoError(t, repo.EnqueueChatwootForwardEvent(active))
	claimed, err = repo.ClaimNextChatwootForwardEvent(now, time.Now().Add(time.Hour))
	require.NoError(t, err)
	require.Equal(t, "wa-queue-3", claimed.WhatsAppMessageID)
	active.PayloadJSON = `{"payload":{"id":"wa-queue-3","body":"replacement"}}`
	require.ErrorIs(t, repo.EnqueueChatwootForwardEvent(active), domainChatStorage.ErrChatwootForwardEventExists)
}

func TestChatwootForwardQueueKeepsRESTMirrorOnCollision(t *testing.T) {
	const live = `{"payload":{"id":"wa-1"}}`
	const rest = `{"rest_send_slot":"support","payload":{"id":"wa-1","document":{"path":"first.pdf"}}}`
	const duplicate = `{"rest_send_slot":"support","payload":{"id":"wa-1","document":{"path":"second.pdf"}}}`
	for _, tc := range []struct {
		name         string
		first, later string
		leased       bool
		reject       bool
		wantAttempts int
	}{
		{"REST then companion", rest, live, false, true, 0},
		{"duplicate REST upload", rest, duplicate, false, true, 0},
		{"companion retry then REST", live, rest, false, false, 1},
		{"interrupted companion then REST", live, rest, true, false, 1},
		{"interrupted REST then companion", rest, live, true, true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := newTestSQLiteRepository(t)
			due := time.Now().UTC().Add(-2 * time.Hour)
			oldLease := due.Add(time.Minute)
			initial := domainChatStorage.ChatwootForwardEvent{DeviceID: "account", EventName: "message", WhatsAppMessageID: "wa-1", PayloadJSON: tc.first, NextAttemptAt: due}
			require.NoError(t, repo.EnqueueChatwootForwardEvent(&initial))
			if tc.leased {
				claimed, err := repo.ClaimNextChatwootForwardEvent(due, oldLease)
				require.NoError(t, err)
				require.NotNil(t, claimed)
			}

			later := initial
			later.PayloadJSON = tc.later
			err := repo.EnqueueChatwootForwardEvent(&later)
			if tc.reject {
				require.ErrorIs(t, err, domainChatStorage.ErrChatwootForwardEventExists, "the caller must release its own unused REST upload")
			} else {
				require.NoError(t, err)
			}
			now := time.Now().UTC()
			claimed, err := repo.ClaimNextChatwootForwardEvent(now, now.Add(time.Minute))
			require.NoError(t, err)
			require.NotNil(t, claimed)
			require.Equal(t, rest, claimed.PayloadJSON)
			require.Equal(t, tc.wantAttempts, claimed.Attempts)
			if tc.leased {
				require.Error(t, repo.MarkChatwootForwardEventDone(claimed.ID, oldLease))
			}
		})
	}
}

// replyLink is a link in the synthetic reply scope: Chatwoot message 41 of
// conversation 7 (account 3, inbox 5, config 11), sent by device-a to peer-a.
func replyLink(waMessageID string, createdAt time.Time) *domainChatStorage.ChatwootMessageLink {
	return &domainChatStorage.ChatwootMessageLink{
		DeviceID: "device-a@s.whatsapp.net", WhatsAppMessageID: waMessageID, WhatsAppChatJID: "peer-a@s.whatsapp.net",
		ChatwootMessageID: 41, ChatwootConversationID: 7, ChatwootAccountID: 3, ChatwootInboxID: 5, ChatwootConfigID: 11,
		Direction: "outgoing", CreatedAt: createdAt,
	}
}

func replyLinkFilter() domainChatStorage.ChatwootReplyLinkFilter {
	return domainChatStorage.ChatwootReplyLinkFilter{
		DeviceID: "device-a@s.whatsapp.net", ChatwootMessageID: 41, ChatwootConversationID: 7,
		ChatwootAccountID: 3, ChatwootInboxID: 5, ChatwootConfigID: 11,
	}
}

// storeReplyLinks returns a fresh repository holding links.
func storeReplyLinks(t *testing.T, links ...*domainChatStorage.ChatwootMessageLink) *SQLiteRepository {
	t.Helper()
	repo := newTestSQLiteRepository(t)
	for _, link := range links {
		if err := repo.UpsertChatwootMessageLink(link); err != nil {
			t.Fatalf("upsert %s: %v", link.WhatsAppMessageID, err)
		}
	}
	return repo
}

// findReplyLink returns the WhatsApp id of the link found for filter, or "".
func findReplyLink(t *testing.T, repo *SQLiteRepository, filter domainChatStorage.ChatwootReplyLinkFilter) string {
	t.Helper()
	link, err := repo.GetChatwootMessageLinkForReply(filter)
	if err != nil {
		t.Fatalf("GetChatwootMessageLinkForReply: %v", err)
	}
	if link == nil {
		return ""
	}
	return link.WhatsAppMessageID
}

// The scope is applied before LIMIT 1. A link that differs in one field is
// older and sorts first, so it would be returned if that field were left out
// of the query; on its own it is never returned.
func TestSQLiteRepositoryReplyLinkLookupScopesBeforeLimit(t *testing.T) {
	base := time.Date(2026, time.October, 1, 9, 0, 0, 0, time.UTC)
	cases := map[string]func(*domainChatStorage.ChatwootMessageLink){
		"device":       func(l *domainChatStorage.ChatwootMessageLink) { l.DeviceID = "device-b@s.whatsapp.net" },
		"message":      func(l *domainChatStorage.ChatwootMessageLink) { l.ChatwootMessageID = 40 },
		"conversation": func(l *domainChatStorage.ChatwootMessageLink) { l.ChatwootConversationID = 8 },
		"account":      func(l *domainChatStorage.ChatwootMessageLink) { l.ChatwootAccountID = 4 },
		"inbox":        func(l *domainChatStorage.ChatwootMessageLink) { l.ChatwootInboxID = 6 },
		"config":       func(l *domainChatStorage.ChatwootMessageLink) { l.ChatwootConfigID = 0 },
	}
	for field, differ := range cases {
		t.Run(field, func(t *testing.T) {
			other := replyLink("WA-A-OTHER", base)
			differ(other)
			repo := storeReplyLinks(t, other)
			if got := findReplyLink(t, repo, replyLinkFilter()); got != "" {
				t.Fatalf("only a link of another %s: got %q, want none", field, got)
			}
			if err := repo.UpsertChatwootMessageLink(replyLink("WA-B-MATCH", base.Add(time.Minute))); err != nil {
				t.Fatalf("upsert WA-B-MATCH: %v", err)
			}
			if got := findReplyLink(t, repo, replyLinkFilter()); got != "WA-B-MATCH" {
				t.Fatalf("next to a link of another %s: got %q, want WA-B-MATCH", field, got)
			}
		})
	}
}

// Account 0 (legacy) rows match only when the caller allows them and the
// config is 0. Config 0 is an equality, never a wildcard, and the exact
// account comes before an older legacy row.
func TestSQLiteRepositoryReplyLinkLookupLegacyAccountZero(t *testing.T) {
	base := time.Date(2026, time.October, 1, 9, 0, 0, 0, time.UTC)
	link := func(waMessageID string, accountID int, configID int64, minute int) *domainChatStorage.ChatwootMessageLink {
		l := replyLink(waMessageID, base.Add(time.Duration(minute)*time.Minute))
		l.ChatwootAccountID, l.ChatwootConfigID = accountID, configID
		return l
	}
	filter := func(accountID int, configID int64, allowLegacy bool) domainChatStorage.ChatwootReplyLinkFilter {
		f := replyLinkFilter()
		f.ChatwootAccountID, f.ChatwootConfigID, f.AllowLegacyAccountZero = accountID, configID, allowLegacy
		return f
	}
	cases := []struct {
		name   string
		filter domainChatStorage.ChatwootReplyLinkFilter
		links  []*domainChatStorage.ChatwootMessageLink
		want   string
	}{
		{"legacy row allowed", filter(3, 0, true), []*domainChatStorage.ChatwootMessageLink{link("WA-LEGACY", 0, 0, 0)}, "WA-LEGACY"},
		{"legacy row not allowed", filter(3, 0, false), []*domainChatStorage.ChatwootMessageLink{link("WA-LEGACY", 0, 0, 0)}, ""},
		{"account 0 under a config", filter(3, 11, true), []*domainChatStorage.ChatwootMessageLink{link("WA-LEGACY", 0, 11, 0)}, ""},
		{"legacy row of another account", filter(3, 0, true), []*domainChatStorage.ChatwootMessageLink{link("WA-OTHER", 4, 0, 0)}, ""},
		{"config 0 is not a wildcard", filter(3, 0, true), []*domainChatStorage.ChatwootMessageLink{link("WA-CURRENT", 3, 11, 0)}, ""},
		{"no account", filter(0, 0, false), []*domainChatStorage.ChatwootMessageLink{link("WA-LEGACY", 0, 0, 0)}, ""},
		{"exact account before an older legacy row", filter(3, 0, true),
			[]*domainChatStorage.ChatwootMessageLink{link("WA-A-LEGACY", 0, 0, 0), link("WA-B-EXACT", 3, 0, 1)}, "WA-B-EXACT"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := findReplyLink(t, storeReplyLinks(t, tc.links...), tc.filter); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// A message sent with several attachments has one link per file; the lookup
// returns the first one delivered, whatever the insertion order.
func TestSQLiteRepositoryReplyLinkLookupPicksTheFirstFile(t *testing.T) {
	base := time.Date(2026, time.October, 1, 9, 0, 0, 0, time.UTC)
	first, second := replyLink("WA-Z-FIRST", base), replyLink("WA-A-SECOND", base.Add(time.Second))
	if got := findReplyLink(t, storeReplyLinks(t, first, second), replyLinkFilter()); got != "WA-Z-FIRST" {
		t.Fatalf("first stored first: got %q, want WA-Z-FIRST", got)
	}
	if got := findReplyLink(t, storeReplyLinks(t, second, first), replyLinkFilter()); got != "WA-Z-FIRST" {
		t.Fatalf("first stored last: got %q, want WA-Z-FIRST", got)
	}
	if got := findReplyLink(t, storeReplyLinks(t, replyLink("WA-B", base), replyLink("WA-A", base)), replyLinkFilter()); got != "WA-A" {
		t.Fatalf("same created_at: got %q, want the lowest WhatsApp id WA-A", got)
	}
}

func TestSQLiteRepositoryGetsLatestDeliveredChatwootReplyByChat(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	scope := domainChatStorage.ChatwootMessageLink{
		DeviceID: "device-a", WhatsAppChatJID: "550012345678@s.whatsapp.net",
		ChatwootConfigID: 3, ChatwootAccountID: 4, ChatwootInboxID: 5,
		ChatwootMessageID: 6, ChatwootConversationID: 7, Direction: "outgoing", IsRead: true,
		CreatedAt: time.Date(2026, time.June, 6, 10, 0, 0, 0, time.UTC),
	}
	for _, tc := range []struct {
		name   string
		change func(*domainChatStorage.ChatwootMessageLink)
	}{
		{"incoming", func(link *domainChatStorage.ChatwootMessageLink) { link.Direction = "incoming" }},
		{"another device", func(link *domainChatStorage.ChatwootMessageLink) { link.DeviceID = "device-b" }},
		{"another chat", func(link *domainChatStorage.ChatwootMessageLink) {
			link.WhatsAppChatJID = "5500912345678@s.whatsapp.net"
		}},
		{"another config", func(link *domainChatStorage.ChatwootMessageLink) { link.ChatwootConfigID++ }},
		{"legacy config", func(link *domainChatStorage.ChatwootMessageLink) { link.ChatwootConfigID = 0 }},
		{"another account", func(link *domainChatStorage.ChatwootMessageLink) { link.ChatwootAccountID++ }},
		{"another inbox", func(link *domainChatStorage.ChatwootMessageLink) { link.ChatwootInboxID++ }},
		{"live mirror", func(link *domainChatStorage.ChatwootMessageLink) { link.SourceID = "WAID:live" }},
		{"history sync", func(link *domainChatStorage.ChatwootMessageLink) { link.SourceID = "WAID:sync" }},
		{"Postgres importer", func(link *domainChatStorage.ChatwootMessageLink) { link.SourceID = "WAID:import" }},
		{"no message", func(link *domainChatStorage.ChatwootMessageLink) { link.ChatwootMessageID = 0 }},
		{"no conversation", func(link *domainChatStorage.ChatwootMessageLink) { link.ChatwootConversationID = 0 }},
	} {
		link := scope
		link.WhatsAppMessageID = tc.name
		tc.change(&link)
		if err := repo.UpsertChatwootMessageLink(&link); err != nil {
			t.Fatalf("store %s: %v", tc.name, err)
		}
	}

	lookup := func() *domainChatStorage.ChatwootMessageLink {
		t.Helper()
		link, err := repo.GetLatestOutgoingChatwootMessageLinkByChat(
			scope.DeviceID, scope.WhatsAppChatJID, scope.ChatwootConfigID, scope.ChatwootAccountID, scope.ChatwootInboxID,
		)
		if err != nil {
			t.Fatal(err)
		}
		return link
	}
	if got := lookup(); got != nil {
		t.Fatalf("lookup matched ineligible link %+v", got)
	}

	latest, older := scope, scope
	latest.WhatsAppMessageID = "latest"
	latest.CreatedAt = scope.CreatedAt.Add(-time.Hour)
	older.WhatsAppMessageID = "older"
	older.CreatedAt = latest.CreatedAt.Add(-time.Hour)
	for _, link := range []*domainChatStorage.ChatwootMessageLink{&latest, &older} {
		if err := repo.UpsertChatwootMessageLink(link); err != nil {
			t.Fatal(err)
		}
	}
	if got := lookup(); got == nil || got.WhatsAppMessageID != latest.WhatsAppMessageID {
		t.Fatalf("lookup = %+v, want %s", got, latest.WhatsAppMessageID)
	}
}

func TestChatwootLeaseMigrationPreservesPublishedAndPreviewDatabases(t *testing.T) {
	for _, schema := range []string{"main-56", "preview-55"} {
		t.Run(schema, func(t *testing.T) {
			repo := legacyMessageTimeRepository(t) // starts at schema 54
			now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
			leaseUntil := now.Add(time.Minute)
			const body = `{"payload":{"id":"wa-1"}}`
			_, err := repo.db.Exec(`INSERT INTO chatwoot_forward_queue
				(device_id, event_name, wa_message_id, payload_json, next_attempt_at)
				VALUES ('device', 'message', 'wa-1', ?, ?)`, body, now)
			require.NoError(t, err)
			require.NoError(t, repo.StoreChat(&domainChatStorage.Chat{DeviceID: "device", JID: "chat", Name: "chat", LastMessageTime: now}))
			require.NoError(t, repo.StoreMessage(&domainChatStorage.Message{
				ID: "legacy", DeviceID: "device", ChatJID: "chat", Sender: "chat", Content: "example", Timestamp: now,
			}))
			setStamp := func(raw string) {
				t.Helper()
				_, err := repo.db.Exec("UPDATE messages SET timestamp = ? WHERE id = 'legacy'", raw)
				require.NoError(t, err)
			}
			setStamp("2026-11-30 07:00:00.000000045 -0500 EST m=+1.23")

			if schema == "main-56" {
				require.NoError(t, repo.runMigration(updateMessageTimestamp, 55))
				require.NoError(t, repo.runMigration(legacyMessageTimestampTriggers, 56))
			} else {
				// Reproduce the preview release's schema marker and in-flight job.
				_, err := repo.db.Exec("ALTER TABLE chatwoot_forward_queue ADD COLUMN lease_until TIMESTAMP NULL")
				require.NoError(t, err)
				_, err = repo.db.Exec("INSERT INTO schema_info (version) VALUES (55)")
				require.NoError(t, err)
				_, err = repo.db.Exec("UPDATE chatwoot_forward_queue SET lease_until = ?", leaseUntil)
				require.NoError(t, err)

				setStamp("invalid")
				require.ErrorContains(t, repo.InitializeSchema(), "migration 56")
				version, err := repo.getSchemaVersion()
				require.NoError(t, err)
				require.Equal(t, 55, version, "a failed conversion must roll back the migration")
				setStamp("2026-11-30 07:00:00.000000045 -0500 EST m=+1.23")
			}

			require.NoError(t, repo.InitializeSchema())
			require.NoError(t, repo.InitializeSchema())
			var raw string
			require.NoError(t, repo.db.QueryRow("SELECT CAST(timestamp AS TEXT) FROM messages WHERE id='legacy'").Scan(&raw))
			require.Equal(t, "2026-11-30 12:00:00.000000045+00:00", raw)

			claimTime := now
			if schema == "preview-55" {
				claimed, err := repo.ClaimNextChatwootForwardEvent(now, leaseUntil)
				require.NoError(t, err)
				require.Nil(t, claimed, "an existing lease still excludes other workers")
				claimTime = leaseUntil
			}
			freshLease := claimTime.Add(time.Minute)
			claimed, err := repo.ClaimNextChatwootForwardEvent(claimTime, freshLease)
			require.NoError(t, err)
			require.NotNil(t, claimed)
			require.Equal(t, "wa-1", claimed.WhatsAppMessageID)
			require.Equal(t, body, claimed.PayloadJSON)
			require.NoError(t, repo.MarkChatwootForwardEventDone(claimed.ID, freshLease))
		})
	}
}
