package mcp

import (
	"fmt"
	"sort"
	"strings"

	domainUser "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/user"
	mcpg "github.com/mark3labs/mcp-go/mcp"
	"go.mau.fi/whatsmeow/types"
)

// maxMyGroupsLimit is the largest page a client may request. WhatsApp itself
// returns at most 500 joined groups per query, so one page can cover them all.
const maxMyGroupsLimit = 500

// myGroupsOptions are the MCP-only arguments of whatsapp_user action my_groups.
type myGroupsOptions struct {
	Search              string
	Limit               int // 0 means no limit
	Offset              int
	IncludeParticipants bool
}

// myGroupsResult is the MCP response of my_groups. Data keeps the shape of the
// REST response; Total and Offset let a client page through the matches.
type myGroupsResult struct {
	Data   []types.GroupInfo `json:"data"`
	Total  int               `json:"total"`
	Offset int               `json:"offset"`
}

// parseMyGroupsOptions reads and validates the my_groups arguments.
func parseMyGroupsOptions(request mcpg.CallToolRequest) (myGroupsOptions, error) {
	opts := myGroupsOptions{
		Search:              strings.TrimSpace(request.GetString("search", "")),
		Limit:               request.GetInt("limit", 0),
		Offset:              request.GetInt("offset", 0),
		IncludeParticipants: request.GetBool("include_participants", false),
	}
	if _, ok := request.GetArguments()["limit"]; ok && (opts.Limit < 1 || opts.Limit > maxMyGroupsLimit) {
		return opts, fmt.Errorf("limit must be between 1 and %d", maxMyGroupsLimit)
	}
	if opts.Offset < 0 {
		return opts, fmt.Errorf("offset must be 0 or greater")
	}
	return opts, nil
}

// shapeMyGroups filters, orders and pages the joined groups. The usecase returns
// every member of every group, which can be tens of megabytes for an account in
// hundreds of groups, so members are left out unless asked for.
//
// Groups are ordered by name, then JID, so that offset paging is stable between
// calls; WhatsApp does not promise an order. It does not modify resp.
func shapeMyGroups(resp domainUser.MyListGroupsResponse, opts myGroupsOptions) myGroupsResult {
	needle := strings.ToLower(opts.Search)
	matches := make([]types.GroupInfo, 0, len(resp.Data))
	for _, group := range resp.Data {
		if needle == "" || strings.Contains(strings.ToLower(group.Name), needle) {
			matches = append(matches, group)
		}
	}
	sort.SliceStable(matches, func(i, j int) bool {
		a, b := strings.ToLower(matches[i].Name), strings.ToLower(matches[j].Name)
		if a != b {
			return a < b
		}
		return matches[i].JID.String() < matches[j].JID.String()
	})

	result := myGroupsResult{Data: []types.GroupInfo{}, Total: len(matches), Offset: opts.Offset}
	if opts.Offset >= len(matches) {
		return result
	}
	page := matches[opts.Offset:]
	if opts.Limit > 0 && opts.Limit < len(page) {
		page = page[:opts.Limit]
	}
	for _, group := range page {
		if !opts.IncludeParticipants {
			group.Participants = nil // ParticipantCount is kept
		}
		result.Data = append(result.Data, group)
	}
	return result
}
