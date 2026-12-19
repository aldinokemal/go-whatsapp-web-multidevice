package usecase

import (
	"context"
	"errors"
	"testing"

	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

type fakeLIDs struct {
	store.LIDStore
	lid types.JID
	pn  types.JID
	err error
}

func (f fakeLIDs) GetLIDForPN(context.Context, types.JID) (types.JID, error) { return f.lid, f.err }
func (f fakeLIDs) GetPNForLID(context.Context, types.JID) (types.JID, error) { return f.pn, f.err }

type fakeRecipientLookup struct {
	numbers  []types.IsOnWhatsAppResponse
	userInfo map[types.JID]types.UserInfo
	err      error
	calls    int
}

func (f *fakeRecipientLookup) IsOnWhatsApp(context.Context, []string) ([]types.IsOnWhatsAppResponse, error) {
	f.calls++
	return f.numbers, f.err
}

func (f *fakeRecipientLookup) GetUserInfo(context.Context, []types.JID) (map[types.JID]types.UserInfo, error) {
	f.calls++
	return f.userInfo, f.err
}

func TestRegisteredRecipient(t *testing.T) {
	typed := types.NewJID("5573912345678", types.DefaultUserServer)
	registered := types.NewJID("557312345678", types.DefaultUserServer)
	lid := types.NewJID("123456789012345", types.HiddenUserServer)
	group := types.NewJID("120363000000000000", types.GroupServer)

	for _, tc := range []struct {
		name          string
		jid           types.JID
		lids          fakeLIDs
		lookup        *fakeRecipientLookup
		want          types.JID
		wantErr       error
		wantTransient bool
		wantCalls     int
	}{
		{name: "groups are sent as given", jid: group, lookup: &fakeRecipientLookup{}, want: group},
		{name: "a known number costs no lookup", jid: typed, lids: fakeLIDs{lid: lid}, lookup: &fakeRecipientLookup{}, want: typed},
		{
			// Brazil's ninth digit: the exact spelling is not registered, the other one is.
			name:      "an unknown number uses the spelling WhatsApp registered",
			jid:       typed,
			lookup:    &fakeRecipientLookup{numbers: []types.IsOnWhatsAppResponse{{IsIn: true, JID: lid, PhoneNumber: registered}}},
			want:      registered,
			wantCalls: 1,
		},
		{
			name:      "a LID store error falls back to the lookup",
			jid:       typed,
			lids:      fakeLIDs{err: errors.New("db down")},
			lookup:    &fakeRecipientLookup{numbers: []types.IsOnWhatsAppResponse{{IsIn: true, PhoneNumber: registered}}},
			want:      registered,
			wantCalls: 1,
		},
		{
			name:      "a number nobody registered is rejected before sending",
			jid:       typed,
			lookup:    &fakeRecipientLookup{userInfo: map[types.JID]types.UserInfo{typed: {}}},
			wantErr:   whatsmeow.ErrRecipientNotOnWhatsApp,
			wantCalls: 2,
		},
		{
			name:          "a transient lookup failure is retryable",
			jid:           typed,
			lookup:        &fakeRecipientLookup{err: context.DeadlineExceeded},
			wantErr:       context.DeadlineExceeded,
			wantTransient: true,
			wantCalls:     1,
		},
		{
			name:      "a permanent lookup refusal stays permanent",
			jid:       typed,
			lookup:    &fakeRecipientLookup{err: whatsmeow.ErrIQBadRequest},
			wantErr:   whatsmeow.ErrIQBadRequest,
			wantCalls: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := registeredRecipient(t.Context(), tc.lids, tc.lookup, tc.jid)
			require.Equal(t, tc.wantCalls, tc.lookup.calls)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				var transient pkgError.RecipientLookupError
				require.Equal(t, tc.wantTransient, errors.As(err, &transient))
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestChatPresenceRecipient(t *testing.T) {
	pn := types.NewJID("12025550123", types.DefaultUserServer)
	lid := types.NewJID("123456789012345", types.HiddenUserServer)
	group := types.NewJID("120363000000000000", types.GroupServer)
	mapping := fakeLIDs{lid: lid, pn: pn}

	for _, tc := range []struct {
		name string
		to   string
		lids fakeLIDs
		want types.JID
	}{
		{name: "keep explicit LID even when phone is known", to: lid.String(), lids: mapping, want: lid},
		{name: "use known LID for phone JID", to: pn.String(), lids: mapping, want: lid},
		{name: "use known LID for plain number", to: pn.User, lids: mapping, want: lid},
		{name: "retain phone JID without mapping", to: pn.String(), want: pn},
		{name: "retain group JID", to: group.String(), lids: mapping, want: group},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &whatsmeow.Client{Store: &store.Device{LIDs: tc.lids}}
			got, err := chatPresenceRecipient(t.Context(), client, tc.to)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestKeepMentionAfterLookupError(t *testing.T) {
	require.True(t, keepMentionAfterLookupError(t.Context(), errors.New("lookup timed out")))
	require.False(t, keepMentionAfterLookupError(t.Context(), whatsmeow.ErrRecipientNotOnWhatsApp))
	// The shared mention budget ran out while the request is still alive.
	require.True(t, keepMentionAfterLookupError(t.Context(), context.DeadlineExceeded))

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.False(t, keepMentionAfterLookupError(ctx, errors.New("lookup timed out")))
}
