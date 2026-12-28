package usecase

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	domainGroup "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/group"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

func TestGroupParticipantPagesEnrichOnlySelectedIdentities(t *testing.T) {
	ctx := t.Context()
	account := types.NewJID("62812", types.DefaultUserServer)
	contacts := &countingContactStore{}
	device := &store.Device{ID: &account, LIDs: &store.NoopStore{}}
	device.SetAllStores(&store.NoopStore{})
	device.Contacts = contacts
	client := whatsmeow.NewClient(device, nil)
	ctx = whatsapp.ContextWithDevice(ctx, whatsapp.NewDeviceInstance("test", client, nil))
	group := &types.GroupInfo{JID: types.NewJID("12", types.GroupServer)}
	a := types.NewJID("111", types.DefaultUserServer)
	b := types.NewJID("222", types.DefaultUserServer)
	group.Participants = []types.GroupParticipant{{JID: b}, {JID: a}}
	later := time.Unix(60, 0)
	earlier := time.Unix(30, 0)
	pending := []types.GroupParticipantRequest{{JID: b, RequestedAt: later}, {JID: a, RequestedAt: later}, {JID: a, RequestedAt: earlier}}
	groupReads, requestReads := 0, 0
	svc := serviceGroup{
		fetchGroupInfo: func(context.Context, *whatsmeow.Client, string) (*types.GroupInfo, error) {
			groupReads++
			return group, nil
		},
		fetchJoinRequests: func(context.Context, *whatsmeow.Client, string) ([]types.GroupParticipantRequest, error) {
			requestReads++
			return pending, nil
		},
	}

	members, err := svc.GetGroupParticipants(ctx, domainGroup.GetGroupParticipantsRequest{GroupID: group.JID.String(), Limit: 1})
	require.NoError(t, err)
	require.Len(t, members.Data, 1)
	require.Equal(t, a.String(), members.Data[0].JID)
	require.Equal(t, 1, contacts.reads)
	require.Equal(t, 1, groupReads)

	full, err := svc.ExportGroupParticipants(ctx, group.JID.String())
	require.NoError(t, err)
	require.Len(t, full.Participants, 2)
	require.Equal(t, b.String(), full.Participants[0].JID)
	require.Equal(t, a.String(), full.Participants[1].JID)
	require.Equal(t, 3, contacts.reads)
	require.Equal(t, 2, groupReads)

	requests, err := svc.GetGroupRequestParticipants(ctx, domainGroup.GetGroupRequestParticipantsRequest{GroupID: group.JID.String(), Limit: 1})
	require.NoError(t, err)
	require.Len(t, requests.Data, 1)
	require.Equal(t, a.String(), requests.Data[0].JID)
	require.Equal(t, earlier, requests.Data[0].RequestedAt)
	require.Equal(t, 4, contacts.reads)
	require.Equal(t, 1, requestReads)

	requests, err = svc.GetGroupRequestParticipants(ctx, domainGroup.GetGroupRequestParticipantsRequest{GroupID: group.JID.String(), Offset: 100})
	require.NoError(t, err)
	require.Equal(t, []domainGroup.GetGroupRequestParticipantsResponse{}, requests.Data)
	require.Equal(t, 3, requests.Pagination.Total)
	require.Equal(t, 4, contacts.reads)
	require.Equal(t, 2, requestReads)
}

func TestGroupInfoResponseUsesSnakeCaseSummary(t *testing.T) {
	owner := types.NewJID("6281", types.DefaultUserServer)
	info := &types.GroupInfo{
		JID:          types.NewJID("120363", types.GroupServer),
		OwnerJID:     owner,
		GroupName:    types.GroupName{Name: "Team"},
		GroupLocked:  types.GroupLocked{IsLocked: true},
		Participants: []types.GroupParticipant{{JID: owner, IsSuperAdmin: true}, {JID: types.NewJID("6282", types.DefaultUserServer), IsAdmin: true}, {JID: types.NewJID("6283", types.DefaultUserServer)}},
	}
	got := groupInfoResponse(info)
	require.Equal(t, "120363@g.us", got.JID)
	require.Equal(t, "6281@s.whatsapp.net", got.OwnerJID)
	require.Empty(t, got.OwnerPN)
	require.Equal(t, 3, got.ParticipantCount)
	require.Equal(t, 2, got.AdminCount)
	require.True(t, got.IsLocked)

	raw, err := json.Marshal(got)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"is_locked":true`)
	require.NotContains(t, string(raw), "Participants")
}
