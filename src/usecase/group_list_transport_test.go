package usecase

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/mcp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/rest"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/rest/middleware"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

func groupFixtureJID(i int) types.JID {
	return types.NewJID(fmt.Sprintf("120363000000000%03d", i), types.GroupServer)
}

func memberFixtureJID(i int) types.JID {
	return types.NewJID(fmt.Sprintf("62811222%03d", i), types.DefaultUserServer)
}

type groupListRoute struct {
	path, tool, action string
	total              int
	jid                func(int) types.JID
}

func (tc groupListRoute) read(t *testing.T, app *fiber.App, device string, filters map[string]any) map[string]any {
	t.Helper()
	if tc.tool == "whatsapp_group" {
		params := map[string]any{"group_id": groupFixtureJID(0).String()}
		maps.Copy(params, filters)
		filters = params
	}
	return readListPage(t, app, device, tc.path, tc.tool, tc.action, filters)
}

// readListPage compares REST data with both MCP representations when the operation has a tool.
func readListPage(t *testing.T, app *fiber.App, device, path, tool, action string, filters map[string]any) map[string]any {
	t.Helper()
	args := map[string]any{"action": action}
	qs := url.Values{}
	for k, v := range filters {
		if values, ok := v.([]string); ok {
			for _, value := range values {
				qs.Add(k, value)
			}
		} else {
			qs.Set(k, fmt.Sprint(v))
		}
		args[k] = v
	}

	req := httptest.NewRequest(http.MethodGet, path+"?"+qs.Encode(), nil)
	req.Header.Set("X-Device-Id", device)
	res, err := app.Test(req)
	require.NoError(t, err)
	defer res.Body.Close()
	require.Equal(t, http.StatusOK, res.StatusCode)
	var envelope struct{ Results json.RawMessage }
	restBody, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(restBody, &envelope))

	var page map[string]any
	require.NoError(t, json.Unmarshal(envelope.Results, &page))
	if tool == "" {
		return page
	}

	rpc, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
	require.NoError(t, err)
	req = httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(rpc))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("X-Device-Id", device)
	res, err = app.Test(req)
	require.NoError(t, err)
	defer res.Body.Close()
	require.Equal(t, http.StatusOK, res.StatusCode)
	var response struct {
		Result struct {
			IsError           bool
			StructuredContent json.RawMessage
			Content           []struct{ Type, Text string }
		}
	}
	mcpBody, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(mcpBody, &response))
	if action == "my_groups" && device == "office" && len(filters) == 0 {
		// The default returns all 450 summaries; rosters must stay out, so each row stays small.
		t.Logf("450 joined groups with 126 members each: default REST body %d bytes, MCP JSON-RPC body %d bytes", len(restBody), len(mcpBody))
		require.Less(t, len(restBody), 450*160)
		require.Less(t, len(mcpBody), 2*450*160)
	}
	require.False(t, response.Result.IsError, "%v", response.Result.Content)
	require.Len(t, response.Result.Content, 1)
	require.Equal(t, "text", response.Result.Content[0].Type)
	require.JSONEq(t, string(envelope.Results), string(response.Result.StructuredContent))
	require.JSONEq(t, string(envelope.Results), response.Result.Content[0].Text)
	return page
}

func TestGroupListsAcrossTransports(t *testing.T) {
	const rosterSize = 126
	const groupCount = 450
	const requestCount = 26
	stamp := time.Date(2026, 9, 15, 9, 0, 0, 0, time.UTC)
	owner := types.NewJID("62811999999", types.DefaultUserServer)
	var roster []types.GroupParticipant
	var pending []types.GroupParticipantRequest
	var groups []*types.GroupInfo
	// Reverse upstream order to exercise stable pages and preserve the CSV input order.
	for i := rosterSize - 1; i >= 0; i-- {
		member := memberFixtureJID(i)
		roster = append(roster, types.GroupParticipant{JID: member, PhoneNumber: member, DisplayName: fmt.Sprintf("Member %03d", i)})
	}
	for i := groupCount - 1; i >= 0; i-- {
		groups = append(groups, &types.GroupInfo{
			JID: groupFixtureJID(i), GroupName: types.GroupName{Name: "Team", NameSetByPN: owner},
			GroupCreated: stamp, OwnerPN: owner, Participants: roster,
		})
	}
	for i := requestCount - 1; i >= 0; i-- {
		pending = append(pending, types.GroupParticipantRequest{JID: memberFixtureJID(i), RequestedAt: stamp})
	}

	dm := whatsapp.NewDeviceManager(nil, nil, nil)
	clients := map[string]*whatsmeow.Client{}
	for i, alias := range []string{"office", "sales"} {
		account := types.NewJID(fmt.Sprint(44200+i), types.DefaultUserServer)
		noop := &store.NoopStore{}
		device := &store.Device{ID: &account, LIDs: noop}
		device.SetAllStores(noop)
		clients[alias] = whatsmeow.NewClient(device, nil)
		dm.AddDevice(whatsapp.NewDeviceInstance(alias, clients[alias], nil))
	}

	// Only WhatsApp reads are substituted. Validation, filtering, ordering,
	// participant enrichment, response encoding and CSV rendering use real code.
	user := &serviceUser{getJoinedGroups: func(ctx context.Context) ([]*types.GroupInfo, error) {
		if whatsapp.ClientFromContext(ctx) == clients["office"] {
			return groups, nil
		}
		return nil, nil
	}}
	group := &serviceGroup{
		fetchGroupInfo: func(ctx context.Context, client *whatsmeow.Client, id string) (*types.GroupInfo, error) {
			if client != clients["office"] || id != groupFixtureJID(0).String() {
				return nil, fmt.Errorf("unexpected roster query for %s", id)
			}
			return groups[len(groups)-1], nil
		},
		fetchJoinRequests: func(ctx context.Context, client *whatsmeow.Client, id string) ([]types.GroupParticipantRequest, error) {
			if client != clients["office"] || id != groupFixtureJID(0).String() {
				return nil, fmt.Errorf("unexpected request query for %s", id)
			}
			return pending, nil
		},
	}
	app := fiber.New()
	mcp.Register(app, dm, mcp.Deps{User: user, Group: group})
	api := app.Group("", middleware.DeviceMiddleware(dm))
	rest.InitRestUser(api, user)
	rest.InitRestGroup(api, group)

	for _, tc := range []groupListRoute{
		{"/user/my/groups", "whatsapp_user", "my_groups", groupCount, groupFixtureJID},
		{"/group/participants", "whatsapp_group", "participants", rosterSize, memberFixtureJID},
		{"/group/participant-requests", "whatsapp_group", "join_requests", requestCount, memberFixtureJID},
	} {
		t.Run(tc.action, func(t *testing.T) {
			offsets := []int{0, 25}
			if tc.total > 50 {
				offsets = append(offsets, (tc.total-1)/25*25)
			}
			offsets = append(offsets, tc.total)
			for _, off := range offsets {
				filters := map[string]any{"limit": 25}
				if off > 0 {
					filters["offset"] = off
				}
				page := tc.read(t, app, "office", filters)
				require.Equal(t, map[string]any{"limit": float64(25), "offset": float64(off), "total": float64(tc.total)}, page["pagination"])
				if tc.action == "my_groups" {
					wire, err := json.Marshal(page)
					require.NoError(t, err)
					require.NotContains(t, string(wire), owner.User)
					require.NotContains(t, string(wire), "62811222")
				}
				rows, ok := page["data"].([]any)
				require.True(t, ok, "expected a JSON array")
				require.Len(t, rows, min(25, tc.total-off))
				for i, row := range rows {
					item := row.(map[string]any)
					id := tc.jid(off + i).String()
					require.Equal(t, id, item["jid"])
					switch tc.action {
					case "my_groups":
						require.Equal(t, map[string]any{"jid": id, "name": "Team", "participant_count": float64(rosterSize), "created_at": stamp.Format(time.RFC3339)}, item)
					case "participants":
						require.Equal(t, fmt.Sprintf("Member %03d", off+i), item["display_name"])
						require.Equal(t, memberFixtureJID(off+i).User, item["phone_number"])
					case "join_requests":
						require.Equal(t, stamp.Format(time.RFC3339), item["requested_at"])
						require.Equal(t, memberFixtureJID(off+i).User, item["phone_number"])
					}
				}
				if off == 0 {
					all := tc.read(t, app, "office", map[string]any{})
					require.Equal(t, map[string]any{"limit": float64(0), "offset": float64(0), "total": float64(tc.total)}, all["pagination"])
					require.Len(t, all["data"], tc.total)
				}
			}
			if tc.action == "my_groups" {
				byID := tc.read(t, app, "office", map[string]any{"search": groupFixtureJID(25).String(), "participants": true})
				require.Len(t, byID["data"], 1)
				row := byID["data"].([]any)[0].(map[string]any)
				require.Equal(t, groupFixtureJID(25).String(), row["jid"])
				members := row["participants"].([]any)
				require.Len(t, members, rosterSize)
				require.NotContains(t, members[0], "display_name")
				require.Equal(t, []any{}, tc.read(t, app, "sales", nil)["data"])
			}
		})
	}

	t.Run("CSV contains every participant in original roster order", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/group/participants/export?group_id="+groupFixtureJID(0).String(), nil)
		req.Header.Set("X-Device-Id", "office")
		res, err := app.Test(req)
		require.NoError(t, err)
		defer res.Body.Close()
		require.Equal(t, http.StatusOK, res.StatusCode)
		rows, err := csv.NewReader(res.Body).ReadAll()
		require.NoError(t, err)
		require.Len(t, rows, rosterSize+1)
		require.Equal(t, []string{"participant_jid", "phone_number", "lid", "display_name", "role"}, rows[0])
		for i, row := range rows[1:] {
			n := rosterSize - 1 - i
			require.Equal(t, []string{memberFixtureJID(n).String(), memberFixtureJID(n).User, "", fmt.Sprintf("Member %03d", n), "member"}, row)
		}
	})
}
