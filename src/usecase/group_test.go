package usecase

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	domainGroup "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/group"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waVnameCert"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

func TestParticipantStatusesReportEveryFailure(t *testing.T) {
	participants := []types.GroupParticipant{
		{JID: types.NewJID("100", types.DefaultUserServer)},
		{JID: types.NewJID("200", types.DefaultUserServer), Error: 403},
		{JID: types.NewJID("300", types.DefaultUserServer), Error: 409},
		{JID: types.NewJID("400", types.DefaultUserServer), Error: 403, AddRequest: &types.GroupParticipantAddRequest{}},
	}
	rows := participantStatuses(participants, "add")
	require.Len(t, rows, len(participants))
	require.Equal(t, "success", rows[0].Status)
	for i, code := range []string{"403", "409", "403"} {
		require.Equal(t, participants[i+1].JID.String(), rows[i+1].Participant)
		require.Equal(t, "error", rows[i+1].Status)
		require.Contains(t, rows[i+1].Message, code)
	}
}

func TestInviteIdempotencyKeyIsStablePerGroupAndRecipient(t *testing.T) {
	group := types.NewJID("120363", types.GroupServer)
	other := types.NewJID("120364", types.GroupServer)
	recipient := types.NewJID("200", types.DefaultUserServer)
	require.Equal(t, inviteIdempotencyKey("k", group, recipient), inviteIdempotencyKey("k", group, recipient), "a retry must derive the same key")
	require.NotEqual(t, inviteIdempotencyKey("k", group, recipient), inviteIdempotencyKey("k", other, recipient), "another group must send its own invite")
}

func TestSendAddInvitesChecksExpiryUntilDispatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(scopeContext(scopeDeviceA), 10*time.Second)
		defer cancel()
		ctx = whatsapp.ContextWithIdempotencyKey(ctx, t.Name())
		key := inviteIdempotencyKey(t.Name(), scopeGroup, scopeMember)
		lookup := time.Second
		svc := serviceGroup{
			sender: &serviceSend{},
			fetchGroupInfo: func(context.Context, *whatsmeow.Client, string) (*types.GroupInfo, error) {
				time.Sleep(lookup)
				return &types.GroupInfo{}, nil
			},
		}
		svc.sender.sendMessage = func(_ *whatsmeow.Client, sendCtx context.Context, _ types.JID, msg *waE2E.Message, _ ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
			require.Less(t, time.Now().Unix(), msg.GetGroupInviteMessage().GetInviteExpiration())
			require.Equal(t, idempotentMessageID(scopeDeviceA, key), whatsapp.SendMessageIDFromContext(sendCtx))
			time.Sleep(2 * time.Second)
			require.NoError(t, sendCtx.Err(), "the code lifetime must not cut an acknowledgement short")
			return whatsmeow.SendResponse{}, context.DeadlineExceeded
		}
		send := func() *domainGroup.ParticipantAddRequest {
			participants := []types.GroupParticipant{{
				JID: scopeMember, Error: 403,
				AddRequest: &types.GroupParticipantAddRequest{Code: "short", Expiration: time.Now().Add(time.Second)},
			}}
			rows := participantStatuses(participants, "add")
			svc.sendAddInvites(ctx, whatsapp.ClientFromContext(ctx), scopeGroup, participants, rows, "")
			return rows[0].AddRequest
		}
		require.Nil(t, send(), "expired during group lookup")

		lookup = 0
		_, _, finish, err := beginIdempotentSend(whatsapp.ContextWithIdempotencyKey(ctx, key), nil, scopeDeviceA, scopeMember)
		require.NoError(t, err)
		blocked := send()
		finish(nil)
		require.Nil(t, blocked, "expired waiting for an in-flight send")

		svc.sender.webhookSlots = make(chan struct{}, 1)
		svc.sender.webhookSlots <- struct{}{}
		start := time.Now()
		require.Nil(t, send(), "expired while waiting for webhook capacity")
		require.Equal(t, time.Second, time.Since(start))
		<-svc.sender.webhookSlots

		require.Equal(t, &domainGroup.ParticipantAddRequest{InviteError: context.DeadlineExceeded.Error()}, send())
		require.Empty(t, svc.sender.webhookSlots)
	})
}

func TestSendAddInvitesMessagesOnlyRefusedParticipants(t *testing.T) {
	groupJID := types.NewJID("120363", types.GroupServer)
	added := types.NewJID("100", types.DefaultUserServer)
	blocked := types.NewJID("200", types.HiddenUserServer)
	blockedPhone := types.NewJID("201", types.DefaultUserServer)
	failing := types.NewJID("300", types.DefaultUserServer)
	failingLID := types.NewJID("301", types.HiddenUserServer)
	expires := time.Now().Add(time.Hour)
	participants := []types.GroupParticipant{
		{JID: added},
		{JID: added, Error: 409},
		{JID: added, Error: 403, AddRequest: &types.GroupParticipantAddRequest{Expiration: expires}},
		{JID: added, Error: 403, AddRequest: &types.GroupParticipantAddRequest{Code: "expired", Expiration: time.Unix(1, 0)}},
		{JID: blocked, PhoneNumber: blockedPhone, Error: 403, AddRequest: &types.GroupParticipantAddRequest{Code: "code-200", Expiration: expires}},
		{JID: failing, LID: failingLID, Error: 403, AddRequest: &types.GroupParticipantAddRequest{Code: "code-300", Expiration: expires}},
	}
	type sent struct {
		to  types.JID
		msg *waE2E.GroupInviteMessage
		key string
	}
	var sends []sent
	f := newScopeFixture(t)
	storeTimedChat(t, f, blockedPhone)
	storeChatWithTimer(t, f, failingLID, 604800)
	storeChatWithTimer(t, f, failing, 0)
	send := NewSendService(f.repo)
	send.sendMessage = func(_ *whatsmeow.Client, ctx context.Context, to types.JID, msg *waE2E.Message, _ ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		sends = append(sends, sent{to, msg.GetGroupInviteMessage(), whatsapp.IdempotencyKeyFromContext(ctx)})
		if to == failing {
			return whatsmeow.SendResponse{}, errors.New("offline")
		}
		return whatsmeow.SendResponse{ID: "3EB0INVITE", Timestamp: time.Now()}, nil
	}
	infoReads := 0
	svc := serviceGroup{
		sender: send,
		fetchGroupInfo: func(context.Context, *whatsmeow.Client, string) (*types.GroupInfo, error) {
			infoReads++
			return &types.GroupInfo{GroupName: types.GroupName{Name: "Family"}, GroupParent: types.GroupParent{IsParent: true}}, nil
		},
	}
	rows := participantStatuses(participants, "add")
	for _, row := range rows {
		require.Nil(t, row.AddRequest)
	}
	ctx := scopeContext(scopeDeviceA)
	client := whatsapp.ClientFromContext(ctx)
	key := client.GenerateMessageID()
	svc.sendAddInvites(whatsapp.ContextWithIdempotencyKey(ctx, key), client, groupJID, participants, rows, "")
	send.Wait()

	require.Equal(t, 1, infoReads)
	require.Len(t, sends, 2)
	require.Equal(t, blocked, sends[0].to)
	invite := sends[0].msg
	require.Equal(t, groupJID.String(), invite.GetGroupJID())
	require.Equal(t, "code-200", invite.GetInviteCode())
	require.Equal(t, expires.Unix(), invite.GetInviteExpiration())
	require.EqualValues(t, 86400, invite.GetContextInfo().GetExpiration())
	require.EqualValues(t, 604800, sends[1].msg.GetContextInfo().GetExpiration())
	require.Equal(t, "Family", invite.GetGroupName())
	require.Equal(t, defaultGroupInviteCaption, invite.GetCaption())
	require.Equal(t, waE2E.GroupInviteMessage_PARENT, invite.GetGroupType())
	stored, err := f.repo.GetMessageByIDAndDevice(scopeDeviceA, "3EB0INVITE")
	require.NoError(t, err)
	require.NotNil(t, stored)
	require.Equal(t, defaultGroupInviteCaption, stored.Content)
	require.Equal(t, inviteIdempotencyKey(key, groupJID, blocked), sends[0].key)
	require.NotEqual(t, sends[0].key, sends[1].key, "each invite needs its own idempotency key")

	for _, row := range rows[:4] {
		require.Nil(t, row.AddRequest)
	}
	require.Equal(t, "error", rows[4].Status, "an invitation does not add the participant")
	require.Equal(t, &domainGroup.ParticipantAddRequest{InviteSent: true, InviteMessageID: "3EB0INVITE"}, rows[4].AddRequest)
	require.Equal(t, &domainGroup.ParticipantAddRequest{InviteError: "offline"}, rows[5].AddRequest)
}

type countingContactStore struct {
	store.NoopStore
	contacts map[types.JID]types.ContactInfo
	reads    int
}

func (s *countingContactStore) GetContact(_ context.Context, jid types.JID) (types.ContactInfo, error) {
	s.reads++
	return s.contacts[jid], nil
}

func TestResolveParticipantDisplayNamePreservesSourceOrdering(t *testing.T) {
	participantJID := types.NewJID("628123456789", types.DefaultUserServer)
	verifiedName := "Verified Business"
	userInfo := map[types.JID]types.UserInfo{
		participantJID: {
			VerifiedName: &types.VerifiedName{
				Details: &waVnameCert.VerifiedNameCertificate_Details{
					VerifiedName: &verifiedName,
				},
			},
		},
	}

	tests := []struct {
		name      string
		seed      string
		contact   types.ContactInfo
		want      string
		wantReads int
	}{
		{
			name:      "seed wins before contact and verified name",
			seed:      "Participant Seed",
			contact:   types.ContactInfo{Found: true, FullName: "Saved Contact"},
			want:      "Participant Seed",
			wantReads: 0,
		},
		{
			name:      "contact wins before verified name",
			contact:   types.ContactInfo{Found: true, FullName: "Saved Contact"},
			want:      "Saved Contact",
			wantReads: 1,
		},
		{
			name:      "verified name follows an unavailable contact",
			want:      "Verified Business",
			wantReads: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			contacts := &countingContactStore{
				contacts: map[types.JID]types.ContactInfo{
					participantJID: tt.contact,
				},
			}
			client := &whatsmeow.Client{
				Store: &store.Device{Contacts: contacts},
			}

			got := resolveParticipantDisplayName(
				context.Background(),
				client,
				tt.seed,
				participantJID,
				participantJID,
				userInfo,
			)
			if got != tt.want {
				t.Fatalf("resolveParticipantDisplayName() = %q, want %q", got, tt.want)
			}
			if contacts.reads != tt.wantReads {
				t.Fatalf("contact reads = %d, want %d", contacts.reads, tt.wantReads)
			}
		})
	}
}

func TestGroupParticipantPhoneUserIsEmptyWhenOnlyTheLIDIsKnown(t *testing.T) {
	lid := types.NewJID("84198740205822", types.HiddenUserServer)
	pn := types.NewJID("628123456789", types.DefaultUserServer)

	tests := []struct {
		name string
		p    types.GroupParticipant
		want string
	}{
		{"phone-number wire JID", types.GroupParticipant{JID: pn, LID: lid}, "628123456789"},
		{"LID wire JID with phone number from the group response", types.GroupParticipant{JID: lid, PhoneNumber: pn}, "628123456789"},
		{"LID wire JID without any phone number", types.GroupParticipant{JID: lid, LID: lid}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := groupParticipantPhoneUser(context.Background(), nil, tt.p); got != tt.want {
				t.Fatalf("phone = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestWireParticipantLookupAndPhoneIsEmptyWhenOnlyTheLIDIsKnown(t *testing.T) {
	lid := types.NewJID("84198740205822", types.HiddenUserServer)
	pn := types.NewJID("628123456789", types.DefaultUserServer)

	lookup, phone := wireParticipantLookupAndPhone(context.Background(), nil, pn)
	if lookup != pn || phone != "628123456789" {
		t.Fatalf("phone-number wire JID: lookup=%s phone=%q", lookup, phone)
	}
	lookup, phone = wireParticipantLookupAndPhone(context.Background(), nil, lid)
	if lookup != lid || phone != "" {
		t.Fatalf("unresolved LID: lookup=%s phone=%q, want lookup=%s phone=\"\"", lookup, phone, lid)
	}
}
