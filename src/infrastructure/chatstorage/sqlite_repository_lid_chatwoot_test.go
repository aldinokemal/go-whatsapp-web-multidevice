package chatstorage

import (
	"testing"
	"time"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/stretchr/testify/require"
)

func TestReconcileLIDPreservesChatwootDeliveryIdentity(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	const device, lid, phone = "15550100101@s.whatsapp.net", "990001@lid", "15550100001@s.whatsapp.net"
	const payload = `{"event":"message","payload":{"chat_id":"990001@lid","id":"first","body":"990001@lid"}}`
	require.NoError(t, repo.EnqueueChatwootForwardEvent(&domain.ChatwootForwardEvent{
		DeviceID: device, WhatsAppMessageID: "first", EventName: "message", PayloadJSON: payload, NextAttemptAt: time.Now(),
	}))
	for id, remote := range map[string]string{"first": "", "second": "remote-contact-42"} {
		require.NoError(t, repo.UpsertChatwootMessageLink(&domain.ChatwootMessageLink{
			DeviceID: device, WhatsAppMessageID: id, WhatsAppChatJID: lid, ChatwootContactInboxSourceID: remote,
		}))
	}
	require.NoError(t, repo.ReconcileLIDChat(t.Context(), device, lid, phone))
	for id, remote := range map[string]string{"first": lid, "second": "remote-contact-42"} {
		link, err := repo.GetChatwootMessageLinkByWhatsAppID(device, id)
		require.NoError(t, err)
		require.Equal(t, phone, link.WhatsAppChatJID)
		require.Equal(t, remote, link.ChatwootContactInboxSourceID, "read receipts must use the source of the delivered conversation")
	}
	var saved string
	require.NoError(t, repo.db.QueryRow("SELECT payload_json FROM chatwoot_forward_queue WHERE device_id=? AND wa_message_id=?", device, "first").Scan(&saved))
	require.Equal(t, payload, saved, "a leased or pending delivery must keep its original route and payload")
}
