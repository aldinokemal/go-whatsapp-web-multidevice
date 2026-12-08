package mcp

import (
	"encoding/json"
	"testing"

	domainUser "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/user"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow/types"
)

func testGroup(id, name string, members int) types.GroupInfo {
	g := types.GroupInfo{JID: types.NewJID(id, types.GroupServer)}
	g.Name = name
	g.ParticipantCount = members
	for i := 0; i < members; i++ {
		g.Participants = append(g.Participants, types.GroupParticipant{JID: types.NewJID("62811000"+string(rune('0'+i)), types.DefaultUserServer)})
	}
	return g
}

func testGroups() domainUser.MyListGroupsResponse {
	return domainUser.MyListGroupsResponse{Data: []types.GroupInfo{
		testGroup("3", "Zeta team", 3),
		testGroup("1", "alpha Team", 2),
		testGroup("2", "Family", 1),
		testGroup("4", "alpha team", 0), // same name as "alpha Team" apart from case
	}}
}

func groupIDs(r myGroupsResult) []string {
	ids := make([]string, 0, len(r.Data))
	for _, g := range r.Data {
		ids = append(ids, g.JID.User)
	}
	return ids
}

func TestShapeMyGroups(t *testing.T) {
	t.Run("members are left out by default and the count is kept", func(t *testing.T) {
		got := shapeMyGroups(testGroups(), myGroupsOptions{})
		require.Len(t, got.Data, 4)
		for _, g := range got.Data {
			assert.Empty(t, g.Participants)
		}
		byID := map[string]int{}
		for _, g := range got.Data {
			byID[g.JID.User] = g.ParticipantCount
		}
		assert.Equal(t, map[string]int{"1": 2, "2": 1, "3": 3, "4": 0}, byID)
	})

	t.Run("include_participants keeps members", func(t *testing.T) {
		got := shapeMyGroups(testGroups(), myGroupsOptions{IncludeParticipants: true})
		total := 0
		for _, g := range got.Data {
			total += len(g.Participants)
		}
		assert.Equal(t, 6, total)
	})

	t.Run("ordered by name then JID, ignoring case", func(t *testing.T) {
		got := shapeMyGroups(testGroups(), myGroupsOptions{})
		assert.Equal(t, []string{"1", "4", "2", "3"}, groupIDs(got))
	})

	t.Run("search is a case-insensitive name match", func(t *testing.T) {
		got := shapeMyGroups(testGroups(), myGroupsOptions{Search: "TEAM"})
		assert.Equal(t, []string{"1", "4", "3"}, groupIDs(got))
		assert.Equal(t, 3, got.Total)
		assert.Empty(t, shapeMyGroups(testGroups(), myGroupsOptions{Search: "nothing"}).Data)
	})

	t.Run("limit and offset page the matches and total counts all of them", func(t *testing.T) {
		first := shapeMyGroups(testGroups(), myGroupsOptions{Search: "team", Limit: 2})
		assert.Equal(t, []string{"1", "4"}, groupIDs(first))
		assert.Equal(t, 3, first.Total)
		second := shapeMyGroups(testGroups(), myGroupsOptions{Search: "team", Limit: 2, Offset: 2})
		assert.Equal(t, []string{"3"}, groupIDs(second))
		assert.Equal(t, 2, second.Offset)
	})

	t.Run("offset past the end returns an empty list, not null", func(t *testing.T) {
		got := shapeMyGroups(testGroups(), myGroupsOptions{Offset: 10})
		raw, err := json.Marshal(got)
		require.NoError(t, err)
		assert.Contains(t, string(raw), `"data":[]`)
		assert.Equal(t, 4, got.Total)
	})

	t.Run("the usecase response is not modified", func(t *testing.T) {
		in := testGroups()
		shapeMyGroups(in, myGroupsOptions{})
		assert.Equal(t, "Zeta team", in.Data[0].Name)
		assert.Len(t, in.Data[0].Participants, 3)
	})
}

func TestHandleUserMyGroups(t *testing.T) {
	call := func(t *testing.T, args map[string]any) (*stubUserToolService, string, bool) {
		t.Helper()
		svc := &stubUserToolService{}
		res, err := InitMcpUser(svc, &stubResolver{}).handleUser(deviceCtx(), callReq(args))
		require.NoError(t, err)
		if res.IsError {
			return svc, resultText(t, res), true
		}
		raw, err := json.Marshal(res.StructuredContent)
		require.NoError(t, err)
		return svc, string(raw), false
	}

	t.Run("default call returns data, total and offset", func(t *testing.T) {
		svc, out, isErr := call(t, map[string]any{"action": "my_groups"})
		require.False(t, isErr)
		assert.Equal(t, "my_groups", svc.called)
		assert.Contains(t, out, `"total":1`)
		assert.Contains(t, out, `"offset":0`)
		assert.Contains(t, out, `"data":[`)
	})

	t.Run("invalid paging is rejected before the usecase runs", func(t *testing.T) {
		for _, args := range []map[string]any{
			{"action": "my_groups", "limit": 0},
			{"action": "my_groups", "limit": 501},
			{"action": "my_groups", "offset": -1},
		} {
			svc, out, isErr := call(t, args)
			assert.True(t, isErr, args)
			assert.Empty(t, svc.called, args)
			assert.Contains(t, out, "must be")
		}
	})

	t.Run("a search with no match is still a successful empty result", func(t *testing.T) {
		_, out, isErr := call(t, map[string]any{"action": "my_groups", "search": "no such group"})
		require.False(t, isErr)
		assert.Contains(t, out, `"total":0`)
	})
}
