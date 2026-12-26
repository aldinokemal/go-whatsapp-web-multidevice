package whatsapp

import (
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/device"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

func TestDeviceAPIKeyDoesNotAdoptUnclaimedSession(t *testing.T) {
	jid := types.NewADJID("12025550101", types.WhatsAppDomain, 3)
	for _, tc := range []struct {
		alias         string
		startupClient bool
		paired        bool
		keyed         bool
	}{
		{"sales", false, false, true},
		{jid.ToNonAD().String(), false, false, true},
		{jid.String(), true, false, true},
		{"confirmed", true, true, true},
		{"legacy", false, false, false},
	} {
		t.Run(tc.alias, func(t *testing.T) {
			ctx := t.Context()
			container, repo := newTestSQLStore(t), eventTestStore(t)
			manager := NewDeviceManager(container, nil, repo)
			slot, err := manager.CreateDevice(ctx, device.AddRequest{DeviceID: tc.alias})
			require.NoError(t, err)
			if tc.keyed {
				updated, err := repo.SetDeviceAPIKey(ctx, chatstorage.DeviceAPIKey{
					DeviceID: slot.ID(), CreatedAt: slot.CreatedAt(), Hash: "fixture", Scopes: "whatsapp:session",
				}, "")
				require.NoError(t, err)
				require.True(t, updated)
			}
			require.NoError(t, newTestStoreDevice(container, jid, "other").Save(ctx))
			if tc.paired {
				manager.applyStoreJID(slot, jid)
				require.NoError(t, manager.persistInstanceRecord(slot))
			}
			if tc.keyed && !tc.paired {
				// Before a restart, EnsureClient may also try the alias as a JID.
				fresh, err := manager.getOrCreateStoreDevice(ctx, slot)
				require.NoError(t, err)
				require.Nil(t, fresh.ID)
			}

			reloaded := NewDeviceManager(container, nil, repo)
			if tc.startupClient {
				first, err := container.GetFirstDevice(ctx)
				require.NoError(t, err)
				reloaded.EnsureDefault(NewDeviceInstance(first.ID.String(), whatsmeow.NewClient(first, nil), repo))
			}
			require.NoError(t, reloaded.LoadExistingDevices(ctx))
			restored, err := reloaded.EnsureClient(ctx, tc.alias)
			require.NoError(t, err)
			if tc.keyed && !tc.paired {
				require.Empty(t, restored.JID())
				require.Empty(t, restored.ADJID())
				require.Nil(t, restored.GetClient().Store.ID)
			} else {
				require.Equal(t, jid, restored.GetClient().Store.GetJID())
			}
		})
	}
}
