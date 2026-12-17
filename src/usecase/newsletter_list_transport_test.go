package usecase

import (
	"context"
	"fmt"
	"strconv"
	"sync"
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

type newsletterListFixture struct {
	channels []*types.NewsletterMetadata
	details  map[types.JID]int
	mu       sync.Mutex
	requests []string
}

func (f *newsletterListFixture) GetSubscribedNewsletters(context.Context) ([]*types.NewsletterMetadata, error) {
	return f.channels, nil
}

func (f *newsletterListFixture) GetNewsletterInfo(_ context.Context, jid types.JID) (*types.NewsletterMetadata, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, jid.String())
	return &types.NewsletterMetadata{ID: jid, ThreadMeta: types.NewsletterThreadMetadata{SubscriberCount: f.details[jid]}}, nil
}

func TestNewsletterListsAcrossTransports(t *testing.T) {
	const liveDuration = 2 * time.Hour
	renewed := time.Date(2026, 3, 5, 4, 0, 0, 0, time.UTC)
	jidFor := func(i int) types.JID {
		return types.NewJID(fmt.Sprintf("120363000000000%03d", i), types.NewsletterServer)
	}

	dm := whatsapp.NewDeviceManager(nil, nil, nil)
	sources := map[string]*newsletterListFixture{}
	statuses := map[string][]whatsapp.LiveUpdatesStatus{}
	// Both devices follow channel 25. Its subscriber count and live grant differ by device.
	for device, first := range map[string]int{"office": 0, "sales": 25} {
		account := types.NewJID(fmt.Sprintf("44200%d", first), types.DefaultUserServer)
		dm.AddDevice(whatsapp.NewDeviceInstance(device, &whatsmeow.Client{Store: &store.Device{ID: &account}}, nil))
		f := &newsletterListFixture{details: map[types.JID]int{}}
		for i := 25; i >= first; i-- {
			jid := jidFor(i)
			count := 1000 + first + i
			if i == 0 || i == 24 || i == 25 {
				f.details[jid] = count
				count = 0
			}
			f.channels = append(f.channels, &types.NewsletterMetadata{
				ID: jid, ThreadMeta: types.NewsletterThreadMetadata{
					Name: types.NewsletterText{Text: fmt.Sprintf("%s %02d", device, i)}, SubscriberCount: count,
				},
			})
		}
		sources[device] = f
		// The live subscription manager supplies JID-ordered per-device snapshots.
		for i := first; i <= 25; i++ {
			at := renewed.Add(time.Duration(first+i) * time.Minute)
			statuses[device] = append(statuses[device], whatsapp.LiveUpdatesStatus{
				NewsletterJID: jidFor(i), Duration: liveDuration, RenewedAt: at, ExpiresAt: at.Add(liveDuration),
			})
		}
	}
	user := &serviceUser{newsletterClient: func(ctx context.Context) (subscribedNewsletterClient, error) {
		inst, ok := whatsapp.DeviceFromContext(ctx)
		if !ok || sources[inst.ID()] == nil {
			return nil, fmt.Errorf("missing selected fixture device")
		}
		return sources[inst.ID()], nil
	}}
	newsletter := &serviceNewsletter{listLiveUpdates: func(deviceID string) []whatsapp.LiveUpdatesStatus {
		return statuses[deviceID]
	}}
	app := fiber.New()
	mcp.Register(app, dm, mcp.Deps{User: user, Newsletter: newsletter})
	api := app.Group("", middleware.DeviceMiddleware(dm))
	rest.InitRestUser(api, user)
	rest.InitRestNewsletter(api, newsletter)

	for _, tc := range []struct{ path, tool, action string }{
		{"/user/my/newsletters", "whatsapp_user", "my_newsletters"},
		{"/newsletter/live-updates", "whatsapp_newsletter", "live_updates_list"},
	} {
		t.Run(tc.action, func(t *testing.T) {
			for _, device := range []string{"office", "sales"} {
				first := 0
				if device == "sales" {
					first = 25
				}
				total := 26 - first
				all := readListPage(t, app, device, tc.path, tc.tool, tc.action, nil)
				require.Equal(t, map[string]any{"limit": float64(0), "offset": float64(0), "total": float64(total)}, all["pagination"])
				require.Len(t, all["data"], total)
				for _, source := range sources {
					source.requests = nil
				}
				for _, params := range []map[string]any{{"limit": 25}, {"limit": 25, "offset": 25}, {"limit": 25, "offset": 26}} {
					offset, _ := params["offset"].(int)
					page := readListPage(t, app, device, tc.path, tc.tool, tc.action, params)
					require.Equal(t, map[string]any{"limit": float64(25), "offset": float64(offset), "total": float64(total)}, page["pagination"])
					rows, ok := page["data"].([]any)
					require.True(t, ok, "expected a JSON array")
					require.Len(t, rows, min(25, max(0, total-offset)))
					var wantedDetails []string
					for j, row := range rows {
						i := first + offset + j
						jid := jidFor(i)
						item := row.(map[string]any)
						if tc.action == "my_newsletters" {
							require.Equal(t, jid.String(), item["id"])
							meta := item["thread_metadata"].(map[string]any)
							require.Equal(t, strconv.Itoa(1000+first+i), meta["subscribers_count"])
							require.Equal(t, fmt.Sprintf("%s %02d", device, i), meta["name"].(map[string]any)["text"])
							if i == 0 || i == 24 || i == 25 {
								// One lookup through REST and one through MCP.
								wantedDetails = append(wantedDetails, jid.String(), jid.String())
							}
						} else {
							at := renewed.Add(time.Duration(first+i) * time.Minute)
							require.Equal(t, map[string]any{"newsletter_id": jid.String(), "duration_seconds": liveDuration.Seconds(), "renewed_at": at.Format(time.RFC3339), "expires_at": at.Add(liveDuration).Format(time.RFC3339)}, item)
						}
					}
					for alias, source := range sources {
						if alias == device {
							require.ElementsMatch(t, wantedDetails, source.requests)
						} else {
							require.Empty(t, source.requests)
						}
						source.requests = nil
					}
				}
			}
		})
	}
}
