package usecase

import (
	"context"
	"fmt"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/mcp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/rest"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/rest/middleware"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow/types"
)

func TestContactListsAcrossTransports(t *testing.T) {
	// In raw JID order this LID falls just before PN 24, across the end of page one.
	alias := types.NewJID(memberFixtureJID(24).User+"7", types.HiddenUserServer)
	dm := whatsapp.NewDeviceManager(nil, nil, nil)
	type deviceFixture struct {
		contacts  *chatContactStoreStub
		mappings  *pnLIDMapperStub
		blocklist *types.Blocklist
	}
	devices := make(map[*whatsapp.DeviceInstance]deviceFixture)
	for _, name := range []string{"office", "sales"} {
		inst := whatsapp.NewDeviceInstance(name, nil, nil)
		dm.AddDevice(inst)
		contacts := map[types.JID]types.ContactInfo{alias: {PushName: "Nickname from LID"}}
		blocked := &types.Blocklist{}
		first, mapped := 0, 24
		if name == "sales" {
			first, mapped = 25, 25
		}
		for i := 25; i >= first; i-- {
			pn := memberFixtureJID(i)
			contacts[pn] = types.ContactInfo{FullName: fmt.Sprintf("%s %d", name, i)}
			blocked.Items = append(blocked.Items, types.BlocklistItem{LID: pn})
		}
		mappedPN := memberFixtureJID(mapped)
		blocked.Items = append(blocked.Items, types.BlocklistItem{LID: alias, PN: mappedPN, Active: true})
		devices[inst] = deviceFixture{
			contacts:  &chatContactStoreStub{contacts: contacts},
			mappings:  &pnLIDMapperStub{lids: map[types.JID]types.JID{mappedPN: alias}},
			blocklist: blocked,
		}
	}
	user := &serviceUser{
		contactStores: func(ctx context.Context) (contactLister, pnLIDMapper, error) {
			inst, _ := whatsapp.DeviceFromContext(ctx)
			data, ok := devices[inst]
			if !ok {
				return nil, nil, fmt.Errorf("missing fixture for selected device")
			}
			return data.contacts, data.mappings, nil
		},
		getBlocklist: func(ctx context.Context) (*types.Blocklist, error) {
			inst, _ := whatsapp.DeviceFromContext(ctx)
			data, ok := devices[inst]
			if !ok {
				return nil, fmt.Errorf("missing fixture for selected device")
			}
			return data.blocklist, nil
		},
	}
	app := fiber.New()
	mcp.Register(app, dm, mcp.Deps{User: user})
	rest.InitRestUser(app.Group("", middleware.DeviceMiddleware(dm)), user)
	for _, tc := range []struct{ path, tool, action string }{
		{"/user/my/contacts", "whatsapp_chat", "list_contacts"},
		{"/user/my/contacts/detailed", "whatsapp_user", "my_contacts_detailed"},
		{"/user/my/blocklist", "", ""},
	} {
		t.Run(tc.path, func(t *testing.T) {
			for _, name := range []string{"office", "sales"} {
				first, total, mapped := 0, 26, 24
				if name == "sales" {
					first, total, mapped = 25, 1, 25
				}
				for _, offset := range []int{0, 25, 26} {
					params := map[string]any{"limit": 25}
					if offset != 0 {
						params["offset"] = offset
					}
					page := readListPage(t, app, name, tc.path, tc.tool, tc.action, params)
					if offset == 0 {
						all := readListPage(t, app, name, tc.path, tc.tool, tc.action, map[string]any{})
						require.Equal(t, map[string]any{"limit": float64(0), "offset": float64(0), "total": float64(total)}, all["pagination"])
						require.Len(t, all["data"], total)
					}
					require.Equal(t, map[string]any{"limit": float64(25), "offset": float64(offset), "total": float64(total)}, page["pagination"])
					want := []any{}
					for j := offset; j < min(total, offset+25); j++ {
						i := first + j
						pn := memberFixtureJID(i).String()
						label := fmt.Sprintf("%s %d", name, i)
						var row map[string]any
						switch tc.action {
						case "list_contacts":
							row = map[string]any{"jid": pn, "name": label}
						case "my_contacts_detailed":
							row = map[string]any{"jid": pn, "full_name": label}
							if i == mapped {
								row["lid"] = alias.String()
								row["push_name"] = "Nickname from LID"
							}
						default:
							row = map[string]any{"lid": pn, "active": nil}
							if i == mapped {
								row = map[string]any{"lid": alias.String(), "pn": pn, "active": true}
							}
						}
						want = append(want, row)
					}
					require.Equal(t, want, page["data"])
				}
			}
		})
	}
}
