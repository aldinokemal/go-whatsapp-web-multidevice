package usecase

import (
	"context"
	"errors"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainSend "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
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
	infoErr  error
	calls    int
}

func (f *fakeRecipientLookup) IsOnWhatsApp(context.Context, []string) ([]types.IsOnWhatsAppResponse, error) {
	f.calls++
	return f.numbers, f.err
}

func (f *fakeRecipientLookup) GetUserInfo(context.Context, []types.JID) (map[types.JID]types.UserInfo, error) {
	f.calls++
	return f.userInfo, f.infoErr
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

func TestLookupLIDFallbackTimeout(t *testing.T) {
	jid := types.NewJID("557312345678", types.DefaultUserServer)
	lookup := &fakeRecipientLookup{
		numbers: []types.IsOnWhatsAppResponse{{IsIn: true, JID: jid}},
		infoErr: context.DeadlineExceeded,
	}
	_, err := lookupLID(t.Context(), fakeLIDs{}, lookup, jid)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	var transient pkgError.RecipientLookupError
	require.ErrorAs(t, err, &transient)
	require.Equal(t, 503, transient.StatusCode())
}

// The phone-number lookup would answer with another spelling here, so a send must not ask it.
func TestRegisteredRecipientExactNumber(t *testing.T) {
	previous := config.WhatsappSendExactNumber
	config.WhatsappSendExactNumber = true
	t.Cleanup(func() { config.WhatsappSendExactNumber = previous })

	typed := types.NewJID("5573912345678", types.DefaultUserServer)
	lid := types.NewJID("123456789012345", types.HiddenUserServer)
	other := []types.IsOnWhatsAppResponse{{IsIn: true, PhoneNumber: types.NewJID("557312345678", types.DefaultUserServer)}}

	for _, tc := range []struct {
		name      string
		lids      fakeLIDs
		lookup    *fakeRecipientLookup
		wantErr   error
		wantCalls int
	}{
		{
			name:      "a number registered under another spelling is rejected",
			lookup:    &fakeRecipientLookup{numbers: other, userInfo: map[types.JID]types.UserInfo{typed: {}}},
			wantErr:   whatsmeow.ErrRecipientNotOnWhatsApp,
			wantCalls: 1,
		},
		{
			name:      "the exact registered number is used",
			lookup:    &fakeRecipientLookup{numbers: other, userInfo: map[types.JID]types.UserInfo{typed: {LID: lid}}},
			wantCalls: 1,
		},
		{name: "a known number costs no lookup", lids: fakeLIDs{lid: lid}, lookup: &fakeRecipientLookup{}},
		{
			name:      "a failed lookup is an error",
			lookup:    &fakeRecipientLookup{infoErr: context.DeadlineExceeded},
			wantErr:   context.DeadlineExceeded,
			wantCalls: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := registeredRecipient(t.Context(), tc.lids, lookupForSend(tc.lookup), typed)
			require.Equal(t, tc.wantCalls, tc.lookup.calls)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, typed, got)
		})
	}

	// GET /user/lid still answers with the registered spelling, so a caller can find it.
	registered := other[0].PhoneNumber
	response, err := lookupLID(t.Context(), fakeLIDs{}, &fakeRecipientLookup{
		numbers: other, userInfo: map[types.JID]types.UserInfo{registered: {LID: lid}},
	}, typed)
	require.NoError(t, err)
	require.Equal(t, registered.String(), response.PN)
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

func TestChatPresenceState(t *testing.T) {
	for action, want := range map[string]struct {
		state types.ChatPresence
		media types.ChatPresenceMedia
		label string
	}{
		"start":     {types.ChatPresenceComposing, types.ChatPresenceMediaText, "start typing"},
		"recording": {types.ChatPresenceComposing, types.ChatPresenceMediaAudio, "start recording"},
		"stop":      {types.ChatPresencePaused, types.ChatPresenceMediaText, "stop typing"},
	} {
		state, media, label, err := chatPresenceState(action)
		require.NoError(t, err)
		require.Equal(t, want.state, state, action)
		require.Equal(t, want.media, media, action)
		require.Equal(t, want.label, label, action)
	}
	_, _, _, err := chatPresenceState("typing")
	require.Error(t, err)
}

func TestSendPresenceReportsDisconnectedDevice(t *testing.T) {
	account := types.NewJID("62812", types.DefaultUserServer)
	client := whatsmeow.NewClient(&store.Device{ID: &account, PushName: "GOWA"}, nil)
	ctx := whatsapp.ContextWithDevice(t.Context(), whatsapp.NewDeviceInstance("test", client, nil))

	_, err := (&serviceSend{}).SendPresence(ctx, domainSend.PresenceRequest{Type: "available"})

	require.ErrorIs(t, err, pkgError.ErrNotConnected)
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

// WhatsApp tags a group member only by the JID the group lists for them.
func TestResolveMentionsFollowsGroupAddressing(t *testing.T) {
	client := scheduledPollClient(t, types.NewADJID("628222222222", types.WhatsAppDomain, 3))
	ctx := whatsapp.ContextWithDevice(t.Context(), whatsapp.NewDeviceInstance("sales", client, nil))
	lidGroup, phoneGroup := scopeGroup, types.NewJID("120363000000000043", types.GroupServer)
	client.DangerousInternals().CacheGroupInfo(&types.GroupInfo{JID: lidGroup, AddressingMode: types.AddressingModeLID}, true)
	client.DangerousInternals().CacheGroupInfo(&types.GroupInfo{JID: phoneGroup, AddressingMode: types.AddressingModePN}, true)
	member, memberLID := scopeMember, types.NewJID("7111", types.HiddenUserServer)
	require.NoError(t, client.Store.LIDs.PutLIDMapping(ctx, memberLID, member))
	unmapped := types.NewJID("628444444444", types.DefaultUserServer)

	service := &serviceSend{validateRecipient: func(client *whatsmeow.Client, phone string) (types.JID, error) {
		// The production parser without its login check.
		jid, err := utils.ParseJID(phone)
		return utils.ResolveLIDToPhone(ctx, jid, client), err
	}}

	for _, tc := range []struct {
		name     string
		chat     types.JID
		text     string
		mentions []string
		want     types.JID
	}{
		{name: "LID group, phone in text", chat: lidGroup, text: "hi @" + member.User, want: memberLID},
		{name: "LID group, explicit LID", chat: lidGroup, mentions: []string{memberLID.String()}, want: memberLID},
		{name: "LID group, both for one member", chat: lidGroup, text: "hi @" + member.User, mentions: []string{memberLID.String()}, want: memberLID},
		{name: "LID group, phone without a known LID", chat: lidGroup, text: "hi @" + unmapped.User, want: unmapped},
		{name: "phone group, phone in text", chat: phoneGroup, text: "hi @" + member.User, want: member},
		{name: "phone group, explicit LID", chat: phoneGroup, mentions: []string{memberLID.String()}, want: member},
		{name: "direct chat, phone in text", chat: member, text: "hi @" + member.User, want: member},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, []string{tc.want.String()}, service.resolveMentions(ctx, tc.text, tc.mentions, tc.chat))
		})
	}
}
