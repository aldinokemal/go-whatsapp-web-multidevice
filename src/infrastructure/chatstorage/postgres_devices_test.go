package chatstorage

import (
	"testing"
	"time"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"
	"github.com/stretchr/testify/require"
)

func TestPostgresDeviceGenerationAndWebhook(t *testing.T) {
	r := newPostgresTestRepository(t)
	ctx := t.Context()
	when := time.Date(2026, 11, 30, 18, 0, 0, 123456789, time.FixedZone("WIB", 7*3600))
	webhook := &domain.DeviceWebhookConfig{
		WebhookURL: new("https://a.example.test"), WebhookSecret: "fixture",
		WebhookHeaders: map[string]string{"X-Test": "header"},
	}
	require.NoError(t, r.CreateDeviceRecord(ctx, "slot", when, webhook, "socks5://proxy.example.test"))
	require.ErrorIs(t, r.CreateDeviceRecord(ctx, "slot", when, nil, ""), domain.ErrDeviceAlreadyExists)

	slot := &domain.DeviceRecord{DeviceID: "slot", JID: "account", CreatedAt: when.Add(-time.Nanosecond)}
	ok, err := r.UpdateDeviceSession(slot)
	require.NoError(t, err)
	require.False(t, ok, "do not round two slot generations to the same microsecond")
	slot.CreatedAt = when
	slot.LastPairedJID, slot.PairedAt = slot.JID, when.Add(72*time.Hour)
	ok, err = r.UpdateDeviceSession(slot)
	require.NoError(t, err)
	require.True(t, ok)
	stored, err := r.GetDeviceRecordByJID(slot.JID)
	require.NoError(t, err)
	require.NotNil(t, stored)
	require.True(t, stored.CreatedAt.Equal(when))
	require.Equal(t, slot.JID, stored.LastPairedJID)
	require.True(t, slot.PairedAt.Equal(stored.PairedAt))
	require.Equal(t, webhook.WebhookHeaders, stored.WebhookHeaders)
	proxy, err := r.GetDeviceProxyURL(slot.DeviceID)
	require.NoError(t, err)
	require.Equal(t, "socks5://proxy.example.test", proxy)

	cfg, err := r.PatchDeviceWebhookConfig(ctx, slot.DeviceID, domain.DeviceWebhookPatch{WebhookEvents: new("message")})
	require.NoError(t, err)
	require.Equal(t, webhook.WebhookSecret, cfg.WebhookSecret)
	cfg, err = r.PatchDeviceWebhookConfig(ctx, slot.DeviceID, domain.DeviceWebhookPatch{WebhookURL: new("https://b.example.test")})
	require.NoError(t, err)
	require.Empty(t, cfg.WebhookHeaders)
	require.Empty(t, cfg.WebhookSecret)
	require.Equal(t, "message", cfg.WebhookEvents)
}

func TestPostgresChatwootScopeAndPurge(t *testing.T) {
	r := newPostgresTestRepository(t)
	now := time.Now().UTC()
	for _, slot := range []string{"sales", "support"} {
		require.NoError(t, r.SaveDeviceRecord(&domain.DeviceRecord{DeviceID: slot, JID: "account"}))
		cfg := &domain.ChatwootDeviceConfig{DeviceID: slot, ChatwootURL: "https://" + slot + ".example.test", AccountID: 3, InboxID: 5, Enabled: true}
		require.NoError(t, r.SaveChatwootDeviceConfig(cfg))
		link := replyLink(slot, now)
		link.ChatwootConfigID = cfg.ID
		require.NoError(t, r.UpsertChatwootMessageLink(link))
		cfg.APIToken = "rotated"
		require.NoError(t, r.SaveChatwootDeviceConfig(cfg))
		cfg.InboxID++
		require.ErrorIs(t, r.SaveChatwootDeviceConfig(cfg), domain.ErrChatwootConfigLinked)
		createTestBlast(t, r, slot, "account", slot, now, 2)
	}
	page, err := r.ListChatwootDeviceConfigsPage(t.Context(), pagination.Request{Offset: 1})
	require.NoError(t, err)
	require.Equal(t, 2, page.Pagination.Total)
	require.Len(t, page.Data, 1)
	require.Equal(t, "support", page.Data[0].DeviceID)
	match, err := r.GetLatestChatwootMessageLinkByConversation(7, 3, false, 0)
	require.NoError(t, err)
	require.Nil(t, match, "the same numeric conversation can belong to two servers")

	require.NoError(t, r.PurgeDeviceData("sales", "sales", "account"))
	match, err = r.GetLatestChatwootMessageLinkByConversation(7, 3, false, 0)
	require.NoError(t, err)
	require.NotNil(t, match)
	require.Equal(t, "support", match.WhatsAppMessageID)
	var recipients int
	require.NoError(t, r.db.QueryRow("SELECT count(*) FROM blast_recipients").Scan(&recipients))
	require.Equal(t, 2, recipients, "only the purged slot's recipients should cascade")
}

func TestPostgresConcurrentPurgeRemovesLastPartition(t *testing.T) {
	r := newPostgresTestRepository(t)
	for _, slot := range []string{"a", "b"} {
		require.NoError(t, r.SaveDeviceRecord(&domain.DeviceRecord{DeviceID: slot, JID: "account"}))
	}
	now := time.Now().UTC()
	require.NoError(t, r.EnqueueChatwootForwardEvent(&domain.ChatwootForwardEvent{
		DeviceID: "account", EventName: "message", WhatsAppMessageID: "m", PayloadJSON: "{}", NextAttemptAt: now,
	}))
	start := make(chan struct{})
	done := make(chan error, 2)
	for _, slot := range []string{"a", "b"} {
		go func() {
			<-start
			done <- r.PurgeDeviceData(slot, slot, "account")
		}()
	}
	close(start)
	for range 2 {
		require.NoError(t, <-done)
	}
	events, err := r.ListDueChatwootForwardEvents(now.Add(time.Minute), 10)
	require.NoError(t, err)
	require.Empty(t, events, "the last purge must see the first purge's committed slot deletion")
}
