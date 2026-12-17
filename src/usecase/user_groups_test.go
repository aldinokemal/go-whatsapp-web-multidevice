package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	domainUser "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/user"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow/types"
)

func TestMyListGroupsSummaries(t *testing.T) {
	created := time.Date(2026, 5, 1, 8, 0, 0, 0, time.UTC)
	member := types.NewJID("621919191", types.DefaultUserServer)
	late := &types.GroupInfo{
		JID: types.NewJID("002", types.GroupServer), GroupName: types.GroupName{Name: "PROJECT"},
		GroupCreated: created, OwnerPN: member, ParticipantCount: 3,
		Participants: []types.GroupParticipant{{JID: member}},
	}
	early := &types.GroupInfo{
		JID: types.NewJID("001", types.GroupServer), GroupName: types.GroupName{Name: "project"},
		GroupCreated: created, Participants: []types.GroupParticipant{{JID: member}},
	}
	other := &types.GroupInfo{JID: types.NewJID("003", types.GroupServer), GroupName: types.GroupName{Name: "Other"}}
	fetches := 0
	svc := serviceUser{getJoinedGroups: func(context.Context) ([]*types.GroupInfo, error) {
		fetches++
		return []*types.GroupInfo{late, nil, early, other}, nil
	}}
	page, err := svc.MyListGroups(t.Context(), domainUser.MyListGroupsRequest{Search: " ProJeCt "})
	require.NoError(t, err)
	require.Equal(t, 1, fetches)
	require.Equal(t, 2, page.Pagination.Total)
	require.Equal(t, 0, page.Pagination.Limit)
	require.Equal(t, []domainUser.GroupSummary{
		{JID: "001@g.us", Name: "project", ParticipantCount: 1, CreatedAt: created},
		{JID: "002@g.us", Name: "PROJECT", ParticipantCount: 3, CreatedAt: created},
	}, page.Data)
	encoded, err := json.Marshal(page.Data[1])
	require.NoError(t, err)
	require.JSONEq(t, `{"jid":"002@g.us","name":"PROJECT","participant_count":3,"created_at":"2026-05-01T08:00:00Z"}`, string(encoded))

	page, err = svc.MyListGroups(t.Context(), domainUser.MyListGroupsRequest{Search: "003@G.US"})
	require.NoError(t, err)
	require.Len(t, page.Data, 1)
	require.Equal(t, "Other", page.Data[0].Name)
	require.Equal(t, 2, fetches)
}

func TestMyListGroupsRejectsInvalidPageBeforeFetch(t *testing.T) {
	failure := errors.New("upstream error")
	fetches := 0
	svc := serviceUser{getJoinedGroups: func(context.Context) ([]*types.GroupInfo, error) {
		fetches++
		return nil, failure
	}}
	for _, request := range []domainUser.MyListGroupsRequest{{Limit: 101}, {Offset: -1}} {
		_, err := svc.MyListGroups(t.Context(), request)
		require.Error(t, err)
	}
	require.Zero(t, fetches)
	_, err := svc.MyListGroups(t.Context(), domainUser.MyListGroupsRequest{})
	require.ErrorIs(t, err, failure)
	require.Equal(t, 1, fetches)
}

func TestMyListGroupsAddsParticipantsOnRequest(t *testing.T) {
	phone := types.NewJID("621919191", types.DefaultUserServer)
	lid := types.NewJID("99887766", types.HiddenUserServer)
	svc := serviceUser{getJoinedGroups: func(context.Context) ([]*types.GroupInfo, error) {
		return []*types.GroupInfo{
			{JID: types.NewJID("002", types.GroupServer), GroupName: types.GroupName{Name: "B"}},
			{
				JID: types.NewJID("001", types.GroupServer), GroupName: types.GroupName{Name: "A"},
				Participants: []types.GroupParticipant{{JID: lid, LID: lid, PhoneNumber: phone, IsAdmin: true}, {JID: phone}},
			},
		}, nil
	}}
	list := func(request domainUser.MyListGroupsRequest) string {
		t.Helper()
		page, err := svc.MyListGroups(t.Context(), request)
		require.NoError(t, err)
		require.Equal(t, 2, page.Pagination.Total)
		encoded, err := json.Marshal(page.Data)
		require.NoError(t, err)
		return string(encoded)
	}
	const a = `{"jid":"001@g.us","name":"A","participant_count":2,"created_at":"0001-01-01T00:00:00Z","participants":[
		{"jid":"99887766@lid","phone_number":"621919191","lid":"99887766@lid","is_admin":true,"is_super_admin":false},
		{"jid":"621919191@s.whatsapp.net","phone_number":"621919191","is_admin":false,"is_super_admin":false}]}`
	// A group without members is told apart from a list that was not requested.
	const b = `{"jid":"002@g.us","name":"B","participant_count":0,"created_at":"0001-01-01T00:00:00Z","participants":[]}`
	require.JSONEq(t, "["+a+","+b+"]", list(domainUser.MyListGroupsRequest{Participants: true}))
	require.JSONEq(t, "["+a+"]", list(domainUser.MyListGroupsRequest{Participants: true, Limit: 1}))
	require.JSONEq(t, "["+b+"]", list(domainUser.MyListGroupsRequest{Participants: true, Limit: 1, Offset: 1}))
	require.NotContains(t, list(domainUser.MyListGroupsRequest{}), "participants\"")
}
