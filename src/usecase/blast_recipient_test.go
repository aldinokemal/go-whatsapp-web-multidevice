package usecase

import (
	"context"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
)

func TestBlastRejectsResolvedAliasBeforeSending(t *testing.T) {
	base := NewSendService(newScopeFixture(t).repo)
	s, ctx, req := blastFixture(t, base, 3)
	s.online = func(*whatsmeow.Client) bool { return true }
	now := scheduleTestNow
	s.now = func() time.Time { return now }
	// The first two distinct CSV values resolve to one registered number.
	base.validateRecipient = func(_ *whatsmeow.Client, phone string) (types.JID, error) {
		if phone == "15550000002" {
			phone = "15550000001"
		}
		return types.NewJID(phone, types.DefaultUserServer), nil
	}
	var sent []string
	base.sendMessage = func(_ *whatsmeow.Client, _ context.Context, jid types.JID, msg *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		sent = append(sent, jid.User+" "+msg.GetExtendedTextMessage().GetText())
		return whatsmeow.SendResponse{ID: extra[0].ID, Timestamp: now}, nil
	}
	job, err := s.Create(ctx, req)
	require.NoError(t, err)
	for range 3 {
		s.runDue(ctx)
		s.writes.Wait()
		base.Wait()
		now = now.Add(2 * time.Second)
	}
	require.Equal(t, []string{"15550000001 Hi Person 1", "15550000003 Hi Person 3"}, sent)
	page, err := s.Recipients(ctx, job.ID, send.BlastFilter{Status: "failed"})
	require.NoError(t, err)
	require.Len(t, page.Data, 1)
	require.Equal(t, "15550000002", page.Data[0].Phone)
	require.Contains(t, page.Data[0].LastError, "duplicate")
}
