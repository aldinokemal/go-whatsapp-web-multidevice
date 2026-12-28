package usecase

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/mcp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/rest"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/rest/middleware"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

type newsletterContinuationFixture struct {
	ids []int // sparse, ascending IDs from the upstream device
}

const continuationSince = int64(1_778_000_000)

func (f newsletterContinuationFixture) SendMexIQ(_ context.Context, queryID string, variables any) (json.RawMessage, error) {
	input := variables.(map[string]any)["input"].(map[string]any)
	var field string
	switch queryID {
	case queryNewsletterDirectorySearch:
		field = "directory_search_fixture"
		if input["search_text"] != "News & Sports" {
			return nil, fmt.Errorf("unexpected directory search %v", input)
		}
	case queryNewsletterDirectoryList:
		field = "xwa2_newsletters_directory_list"
		filter, ok := input["filters"].(map[string]any)
		if !ok || input["view"] != "TRENDING" || !slices.Equal(filter["country_codes"].([]string), []string{"ID", "SG"}) || !slices.Equal(filter["categories"].([]string), []string{"NEWS", "SPORTS"}) {
			return nil, fmt.Errorf("unexpected directory filters %v", input)
		}
	default:
		return nil, fmt.Errorf("unknown directory query %s", queryID)
	}
	// Only the provider can interpret these tokens. Whitespace, '+' and '&' must survive both transports.
	cursor := func(i int) string { return fmt.Sprintf(" cursor:%d+/=& ", i) }
	payload := func(start int) (json.RawMessage, error) {
		end := min(start+input["limit"].(int), len(f.ids))
		entries := make([]map[string]string, 0, end-start)
		for _, id := range f.ids[start:end] {
			entries = append(entries, map[string]string{"id": fmt.Sprintf("%d@newsletter", id)})
		}
		return json.Marshal(map[string]any{field: map[string]any{
			"result": entries, "page_info": map[string]any{"hasNextPage": end < len(f.ids), "endCursor": cursor(end)},
		}})
	}
	token, continuing := input["start_cursor"]
	if !continuing {
		return payload(0)
	}
	for i := range f.ids {
		if token == cursor(i) {
			return payload(i)
		}
	}
	return nil, fmt.Errorf("unknown cursor %q", token)
}

func (f newsletterContinuationFixture) GetNewsletterMessages(_ context.Context, _ types.JID, p *whatsmeow.GetNewsletterMessagesParams) ([]*types.NewsletterMessage, error) {
	var page []*types.NewsletterMessage
	for _, id := range slices.Backward(f.ids) {
		if p.Before != 0 && id >= p.Before {
			continue
		}
		page = append(page, &types.NewsletterMessage{MessageServerID: id})
		if len(page) == p.Count {
			break
		}
	}
	// Deliberately put the oldest history ID first so taking the last row as the boundary loses progress.
	slices.Reverse(page)
	return page, nil
}

func (f newsletterContinuationFixture) GetNewsletterMessageUpdates(_ context.Context, _ types.JID, p *whatsmeow.GetNewsletterUpdatesParams) ([]*types.NewsletterMessage, error) {
	var page []*types.NewsletterMessage
	for i, id := range f.ids {
		updated := time.Unix(continuationSince+5, 0)
		if i == 40 {
			updated = time.Unix(continuationSince-1, 0)
		}
		if id <= p.After || updated.Before(p.Since) {
			continue
		}
		page = append(page, &types.NewsletterMessage{MessageServerID: id})
		if len(page) == p.Count {
			break
		}
	}
	// Rows with the same update timestamp span a page boundary. History and updates have opposite anchors.
	slices.Reverse(page)
	return page, nil
}

func TestNewsletterContinuationAcrossTransports(t *testing.T) {
	const channel = "120363000000000000@newsletter"
	dm := whatsapp.NewDeviceManager(nil, nil, nil)
	sources := map[string]newsletterContinuationFixture{}
	for device, start := range map[string]int{"office": 100, "sales": 900} {
		inst := whatsapp.NewDeviceInstance(device, nil, nil)
		dm.AddDevice(inst)
		var ids []int
		count := 51
		if device == "sales" {
			count = 1
		}
		for i := range count {
			ids = append(ids, start+i*3)
		}
		sources[device] = newsletterContinuationFixture{ids}
	}
	source := func(ctx context.Context) (newsletterContinuationFixture, error) {
		inst, ok := whatsapp.DeviceFromContext(ctx)
		if !ok || inst == nil {
			return newsletterContinuationFixture{}, fmt.Errorf("missing device")
		}
		f, ok := sources[inst.ID()]
		if !ok {
			return f, fmt.Errorf("unexpected device %s", inst.ID())
		}
		return f, nil
	}
	service := &serviceNewsletter{
		directoryClient: func(ctx context.Context) (newsletterMexClient, error) { return source(ctx) },
		messageClient: func(ctx context.Context, newsletterID string) (newsletterMessageClient, types.JID, error) {
			if newsletterID != channel {
				return nil, types.EmptyJID, fmt.Errorf("unexpected channel %q", newsletterID)
			}
			f, err := source(ctx)
			jid, _ := types.ParseJID(channel)
			return f, jid, err
		},
	}
	app := fiber.New()
	mcp.Register(app, dm, mcp.Deps{Newsletter: service})
	rest.InitRestNewsletter(app.Group("", middleware.DeviceMiddleware(dm)), service)
	for _, tc := range []struct {
		action, path, size, input, next, key string
		browse                               bool
	}{
		{"directory", "/newsletter/directory", "limit", "cursor", "next_cursor", "id", true},
		{"directory", "/newsletter/directory", "limit", "cursor", "next_cursor", "id", false},
		{"messages", "/newsletter/messages", "count", "before", "next_before", "server_id", false},
		{"message_updates", "/newsletter/message-updates", "count", "after", "next_after", "server_id", false},
	} {
		for _, device := range []string{"office", "sales"} {
			name := tc.action + "/" + device
			if tc.browse {
				name += "/browse"
			}
			t.Run(name, func(t *testing.T) {
				params := map[string]any{"newsletter_id": channel}
				if tc.action == "directory" {
					params = map[string]any{"search_text": "News & Sports"}
					if tc.browse {
						params = map[string]any{"country_codes": []string{"ID", "SG"}, "categories": []string{"NEWS", "SPORTS"}, "view": "TRENDING"}
					}
				}
				if tc.action == "message_updates" {
					params["after"] = 1
					params["since"] = continuationSince
				}
				var want []any
				for i, id := range sources[device].ids {
					switch {
					case tc.action == "directory":
						want = append(want, fmt.Sprintf("%d@newsletter", id))
					case tc.action == "message_updates" && i == 40:
						continue
					default:
						want = append(want, float64(id))
					}
				}
				var got []any
				for pageNum := 0; ; pageNum++ {
					require.Less(t, pageNum, 5, "pagination did not terminate")
					read := func(args map[string]any) map[string]any {
						return readListPage(t, app, device, tc.path, "whatsapp_newsletter", tc.action, args)
					}
					page := read(params)
					rows := page["data"].([]any)
					if pageNum == 0 {
						require.Len(t, rows, min(25, len(want)))
						explicit := maps.Clone(params)
						explicit[tc.size] = 25
						require.Equal(t, page, read(explicit))
					}
					for _, row := range rows {
						got = append(got, row.(map[string]any)[tc.key])
					}
					marker, ok := page[tc.next]
					if tc.action == "directory" {
						require.Equal(t, ok, page["has_more"])
					} else {
						require.Equal(t, len(rows) > 0, ok)
					}
					if !ok {
						break
					}
					if tc.action == "directory" {
						params[tc.input] = marker.(string)
					} else {
						params[tc.input] = int(marker.(float64))
					}
				}
				require.ElementsMatch(t, want, got, "all pages together must contain precisely the source IDs")
			})
		}
	}
}
