package whatsapp

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	domainDevice "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/device"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/sqlite"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/websocket"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waAdv"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

func TestApplyKeyCacheStorePreservesPrivacyTokens(t *testing.T) {
	primaryStore := &store.NoopStore{Error: errors.New("primary")}
	keyCacheStore := &store.NoopStore{Error: errors.New("keys")}
	device := &store.Device{}
	device.SetAllStores(primaryStore)

	applyKeyCacheStore(device, keyCacheStore)

	if device.Identities != keyCacheStore {
		t.Fatal("expected identities to use key cache store")
	}
	if device.Sessions != keyCacheStore {
		t.Fatal("expected sessions to use key cache store")
	}
	if device.PreKeys != keyCacheStore {
		t.Fatal("expected prekeys to use key cache store")
	}
	if device.SenderKeys != keyCacheStore {
		t.Fatal("expected sender keys to use key cache store")
	}
	if device.MsgSecrets != keyCacheStore {
		t.Fatal("expected message secrets to use key cache store")
	}
	if device.PrivacyTokens != primaryStore {
		t.Fatal("expected privacy tokens to stay on primary store")
	}
}

func TestNamedSlotWithAtSignSurvivesRestart(t *testing.T) {
	ctx := t.Context()
	container, repo := newTestSQLStore(t), eventTestStore(t)
	manager := NewDeviceManager(container, nil, repo)
	const alias = "ops@example.test"
	slot, err := manager.CreateDevice(ctx, domainDevice.AddRequest{DeviceID: alias})
	require.NoError(t, err)
	jid := types.NewADJID("12025550107", types.WhatsAppDomain, 8)
	device := newTestStoreDevice(container, jid, "")
	require.NoError(t, device.Save(ctx))
	slot.SetClient(whatsmeow.NewClient(device, nil))
	handleConnectionEvents(ctx, slot.GetClient(), slot)

	// InitWaCLI adopts the startup session by its companion ID first.
	first, err := container.GetFirstDevice(ctx)
	require.NoError(t, err)
	reloaded := NewDeviceManager(container, nil, repo)
	reloaded.EnsureDefault(NewDeviceInstance(first.ID.String(), whatsmeow.NewClient(first, nil), repo))
	require.NoError(t, reloaded.LoadExistingDevices(ctx))
	require.Len(t, reloaded.ListDevices(), 1)
	restored, ok := reloaded.GetDevice(alias)
	require.True(t, ok)
	require.True(t, restored.CreatedAt().Equal(slot.CreatedAt()))
	require.Equal(t, jid, restored.GetClient().Store.GetJID())
}

func TestPairedSlotSurvivesRestartBeforeConnected(t *testing.T) {
	eventTestBroadcast(t)
	ctx := t.Context()
	container, repo := newTestSQLStore(t), eventTestStore(t)
	manager := NewDeviceManager(container, nil, repo)
	const alias = "sales"
	slot, err := manager.CreateDevice(ctx, domainDevice.AddRequest{DeviceID: alias})
	require.NoError(t, err)
	jid := types.NewADJID("12025550150", types.WhatsAppDomain, 3)
	device := newTestStoreDevice(container, jid, "")
	device.ID = nil
	client := whatsmeow.NewClient(device, nil)
	slot.SetClient(client)

	// whatsmeow saves the session before confirming the pairing. Its first
	// Connected event can arrive on a later connection, after a restart.
	device.ID = &jid
	require.NoError(t, device.Save(ctx))
	require.Nil(t, slot.PairedSender())
	manager.eventHandler(client)(&events.PairSuccess{ID: jid})
	require.Equal(t, "LOGIN_SUCCESS", recvBroadcast(t).Code)

	first, err := container.GetFirstDevice(ctx)
	require.NoError(t, err)
	reloaded := NewDeviceManager(container, nil, repo)
	reloaded.EnsureDefault(NewDeviceInstance(first.ID.String(), whatsmeow.NewClient(first, nil), repo))
	require.NoError(t, reloaded.LoadExistingDevices(ctx))
	require.Len(t, reloaded.ListDevices(), 1)
	restored, ok := reloaded.GetDevice(alias)
	require.True(t, ok)
	require.True(t, restored.CreatedAt().Equal(slot.CreatedAt()))
	require.NotNil(t, restored.PairedSender())
	require.Equal(t, jid.String(), restored.ADJID())
	require.Equal(t, jid.ToNonAD().String(), restored.JID())
}

func TestListDevices_SortsByCreatedAtAscending(t *testing.T) {
	manager := &DeviceManager{
		devices: make(map[string]*DeviceInstance),
	}

	// Create devices with different creation times (in random order)
	now := time.Now()
	devices := []*DeviceInstance{
		{id: "device-c", createdAt: now.Add(2 * time.Hour)},
		{id: "device-a", createdAt: now},
		{id: "device-b", createdAt: now.Add(1 * time.Hour)},
	}

	// Add in the given order (which is not sorted by createdAt)
	for _, d := range devices {
		manager.devices[d.id] = d
	}

	// Get list multiple times to verify consistent sorting
	for i := 0; i < 10; i++ {
		result := manager.ListDevices()

		// Verify order: device-a, device-b, device-c (oldest to newest)
		if len(result) != 3 {
			t.Fatalf("iteration %d: expected 3 devices, got %d", i, len(result))
		}
		if result[0].ID() != "device-a" {
			t.Errorf("iteration %d: expected first device to be device-a, got %s", i, result[0].ID())
		}
		if result[1].ID() != "device-b" {
			t.Errorf("iteration %d: expected second device to be device-b, got %s", i, result[1].ID())
		}
		if result[2].ID() != "device-c" {
			t.Errorf("iteration %d: expected third device to be device-c, got %s", i, result[2].ID())
		}
	}
}

func TestListDevices_EmptyList(t *testing.T) {
	manager := &DeviceManager{
		devices: make(map[string]*DeviceInstance),
	}

	result := manager.ListDevices()

	if len(result) != 0 {
		t.Errorf("expected empty slice, got %d devices", len(result))
	}
}

func TestListDevices_SingleDevice(t *testing.T) {
	manager := &DeviceManager{
		devices: make(map[string]*DeviceInstance),
	}

	device := &DeviceInstance{id: "only-device", createdAt: time.Now()}
	manager.devices[device.id] = device

	result := manager.ListDevices()

	if len(result) != 1 {
		t.Fatalf("expected 1 device, got %d", len(result))
	}
	if result[0].ID() != "only-device" {
		t.Errorf("expected device id to be only-device, got %s", result[0].ID())
	}
}

func TestResolveDeviceFindsManualDeviceByJID(t *testing.T) {
	manager := &DeviceManager{
		devices: make(map[string]*DeviceInstance),
	}
	instance := &DeviceInstance{
		id:        "support-phone",
		jid:       "628123456789@s.whatsapp.net",
		createdAt: time.Now(),
	}
	manager.devices[instance.id] = instance

	resolved, resolvedID, err := manager.ResolveDevice("628123456789@s.whatsapp.net")
	if err != nil {
		t.Fatalf("ResolveDevice by JID returned error: %v", err)
	}
	if resolved != instance {
		t.Fatal("ResolveDevice by JID returned the wrong instance")
	}
	if resolvedID != "support-phone" {
		t.Fatalf("resolvedID = %q, want support-phone", resolvedID)
	}
}

func TestListDevices_SameCreatedAt(t *testing.T) {
	manager := &DeviceManager{
		devices: make(map[string]*DeviceInstance),
	}

	// Devices with same creation time should be sorted by ID as tie-breaker
	sameTime := time.Now()
	devices := []*DeviceInstance{
		{id: "device-3", createdAt: sameTime},
		{id: "device-1", createdAt: sameTime},
		{id: "device-2", createdAt: sameTime},
	}

	for _, d := range devices {
		manager.devices[d.id] = d
	}

	expectedOrder := []string{"device-1", "device-2", "device-3"}

	// Call ListDevices multiple times to verify consistent ordering
	for i := 0; i < 10; i++ {
		result := manager.ListDevices()

		if len(result) != 3 {
			t.Fatalf("iteration %d: expected 3 devices, got %d", i, len(result))
		}

		// Verify order: devices should be sorted by ID when createdAt is equal
		for j, expected := range expectedOrder {
			if result[j].ID() != expected {
				t.Errorf("iteration %d: expected device at index %d to be %s, got %s",
					i, j, expected, result[j].ID())
			}
		}
	}
}

func TestLoadExistingDevicesPreservesStoreJIDForStoreOnlyDevice(t *testing.T) {
	ctx := context.Background()
	storeContainer := newTestSQLStore(t)
	adJID := types.NewADJID("6281111111111", types.WhatsAppDomain, 12)
	device := newTestStoreDevice(storeContainer, adJID, "stored-device")
	if err := storeContainer.PutDevice(ctx, device); err != nil {
		t.Fatalf("put device: %v", err)
	}

	manager := NewDeviceManager(storeContainer, nil, nil)

	if err := manager.LoadExistingDevices(ctx); err != nil {
		t.Fatalf("load existing devices: %v", err)
	}

	nonADJID := adJID.ToNonAD().String()
	instance, ok := manager.GetDevice(nonADJID)
	if !ok {
		t.Fatalf("expected device %s to be registered", nonADJID)
	}
	if instance.JID() != nonADJID {
		t.Fatalf("expected instance JID %s, got %q", nonADJID, instance.JID())
	}
}

func TestEnsureClientReusesPersistedADStoreDeviceFromNonADID(t *testing.T) {
	ctx := context.Background()
	storeContainer := newTestSQLStore(t)
	adJID := types.NewADJID("6281222222222", types.WhatsAppDomain, 23)
	device := newTestStoreDevice(storeContainer, adJID, "stored-device")
	if err := storeContainer.PutDevice(ctx, device); err != nil {
		t.Fatalf("put device: %v", err)
	}

	manager := NewDeviceManager(storeContainer, nil, nil)
	nonADJID := adJID.ToNonAD().String()

	require.NoError(t, manager.LoadExistingDevices(ctx))
	instance, err := manager.EnsureClient(ctx, nonADJID)
	if err != nil {
		t.Fatalf("ensure client: %v", err)
	}

	client := instance.GetClient()
	if client == nil || client.Store == nil || client.Store.ID == nil {
		t.Fatal("expected client to reuse persisted store device with a known JID")
	}
	if got := client.Store.ID.String(); got != adJID.String() {
		t.Fatalf("expected store JID %s, got %s", adJID.String(), got)
	}
	if got := instance.JID(); got != nonADJID {
		t.Fatalf("expected instance JID %s, got %q", nonADJID, got)
	}
}

func TestEnsureClientIgnoresEventsFromReplacedClient(t *testing.T) {
	ctx := context.Background()
	manager := NewDeviceManager(newTestSQLStore(t), nil, nil)
	_, err := manager.CreateDevice(ctx, domainDevice.AddRequest{DeviceID: "dev1"})
	require.NoError(t, err)
	instance, err := manager.EnsureClient(ctx, "dev1")
	if err != nil {
		t.Fatalf("ensure client: %v", err)
	}
	replaced := instance.GetClient()

	// Login replaces an unpaired client like this.
	instance.SetClient(nil)
	if _, err := manager.EnsureClient(ctx, "dev1"); err != nil {
		t.Fatalf("rebuild client: %v", err)
	}

	dispatched := make(chan struct{})
	go func() {
		replaced.DangerousInternals().DispatchEvent(&events.PairPasskeyConfirmation{Code: "OLD"})
		close(dispatched)
	}()
	select {
	case <-dispatched:
	case msg := <-websocket.Broadcast:
		t.Fatalf("replaced client's event reached the device: broadcast %s", msg.Code)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out dispatching the replaced client's event")
	}
	if _, code, _ := instance.PasskeyState(); code != "" {
		t.Fatalf("replaced client's event changed passkey state: code %q", code)
	}

	// The current client still drives the device.
	go instance.GetClient().DangerousInternals().DispatchEvent(&events.PairPasskeyConfirmation{Code: "NEW"})
	if msg := recvBroadcast(t); msg.Code != "PASSKEY_CONFIRMATION" {
		t.Fatalf("broadcast code = %s, want PASSKEY_CONFIRMATION", msg.Code)
	}
	if _, code, _ := instance.PasskeyState(); code != "NEW" {
		t.Fatalf("passkey code = %q, want NEW", code)
	}
}

func TestConfigureKeysStoreDoesNotDeleteOtherDevices(t *testing.T) {
	ctx := context.Background()
	primaryStore := newTestSQLStore(t)
	keysStore := newTestSQLStore(t)

	firstJID := types.NewADJID("6281333333333", types.WhatsAppDomain, 31)
	secondJID := types.NewADJID("6281444444444", types.WhatsAppDomain, 32)
	for _, testDevice := range []*store.Device{
		newTestStoreDevice(primaryStore, firstJID, "primary-first"),
		newTestStoreDevice(primaryStore, secondJID, "primary-second"),
		newTestStoreDevice(keysStore, firstJID, "keys-first"),
		newTestStoreDevice(keysStore, secondJID, "keys-second"),
	} {
		if err := testDevice.Save(ctx); err != nil {
			t.Fatalf("save device %s: %v", testDevice.ID.String(), err)
		}
	}

	device, err := primaryStore.GetDevice(ctx, firstJID)
	require.NoError(t, err)
	require.NoError(t, NewDeviceManager(primaryStore, keysStore, nil).configureKeysStore(ctx, device))

	devices, err := keysStore.GetAllDevices(ctx)
	if err != nil {
		t.Fatalf("get keys devices: %v", err)
	}
	if len(devices) != 2 {
		t.Fatalf("expected keys DB to retain 2 devices, got %d", len(devices))
	}
	assertStoreHasDevice(t, devices, firstJID.String())
	assertStoreHasDevice(t, devices, secondJID.String())
}

func TestConfigureKeysStoreUsesValueEquality(t *testing.T) {
	ctx := context.Background()
	primaryStore := newTestSQLStore(t)
	keysStore := newTestSQLStore(t)
	jid := types.NewADJID("6281555555555", types.WhatsAppDomain, 44)

	primaryDevice := newTestStoreDevice(primaryStore, jid, "primary")
	keysDevice := newTestStoreDevice(keysStore, jid, "keys")
	if err := primaryDevice.Save(ctx); err != nil {
		t.Fatalf("save primary device: %v", err)
	}
	if err := keysDevice.Save(ctx); err != nil {
		t.Fatalf("save keys device: %v", err)
	}

	require.NoError(t, NewDeviceManager(primaryStore, keysStore, nil).configureKeysStore(ctx, primaryDevice))

	storedDevice, err := keysStore.GetDevice(ctx, jid)
	if err != nil {
		t.Fatalf("get keys device: %v", err)
	}
	if storedDevice == nil {
		t.Fatal("expected keys device to remain present")
	}
	if storedDevice.PushName != "keys" {
		t.Fatalf("expected existing keys device to be preserved, got push name %q", storedDevice.PushName)
	}
}

func TestConfigureKeysStorePreservesLegacyRowAndSupportsADForeignKeys(t *testing.T) {
	ctx := context.Background()
	primaryStore := newTestSQLStore(t)
	keysStore := newTestSQLStore(t)
	adJID := types.NewADJID("6281666666666", types.WhatsAppDomain, 50)
	nonADJID := adJID.ToNonAD()

	primaryDevice := newTestStoreDevice(primaryStore, adJID, "primary")
	keysDevice := newTestStoreDevice(keysStore, nonADJID, "keys")
	if err := primaryDevice.Save(ctx); err != nil {
		t.Fatalf("save primary device: %v", err)
	}
	if err := keysDevice.Save(ctx); err != nil {
		t.Fatalf("save keys device: %v", err)
	}

	require.NoError(t, NewDeviceManager(primaryStore, keysStore, nil).configureKeysStore(ctx, primaryDevice))

	devices, err := keysStore.GetAllDevices(ctx)
	if err != nil {
		t.Fatalf("get keys devices: %v", err)
	}
	require.Len(t, devices, 2)
	assertStoreHasDevice(t, devices, nonADJID.String())
	assertStoreHasDevice(t, devices, adJID.String())
	require.NoError(t, primaryDevice.Identities.PutIdentity(ctx, "peer", [32]byte{1}))
}

func newTestSQLStore(t *testing.T) *sqlstore.Container {
	t.Helper()

	uri := sqlite.FormatChatStorageURI("file:"+filepath.Join(t.TempDir(), "whatsmeow.db"), true, true)
	container, err := sqlstore.New(context.Background(), sqlite.DriverName, uri, nil)
	if err != nil {
		t.Fatalf("create sqlstore: %v", err)
	}
	t.Cleanup(func() {
		_ = container.Close()
	})
	return container
}

func newTestStoreDevice(container *sqlstore.Container, jid types.JID, pushName string) *store.Device {
	device := container.NewDevice()
	device.ID = &jid
	device.PushName = pushName
	device.Account = &waAdv.ADVSignedDeviceIdentity{
		Details:             []byte{1},
		AccountSignature:    make([]byte, 64),
		AccountSignatureKey: make([]byte, 32),
		DeviceSignature:     make([]byte, 64),
	}
	return device
}

func assertStoreHasDevice(t *testing.T, devices []*store.Device, jid string) {
	t.Helper()
	for _, device := range devices {
		if device != nil && device.ID != nil && device.ID.String() == jid {
			return
		}
	}
	t.Fatalf("expected store to contain device %s", jid)
}

func TestEnsureClientRequiresExactSlot(t *testing.T) {
	manager := NewDeviceManager(newTestSQLStore(t), nil, nil)
	ad := types.NewADJID("628111111111", types.WhatsAppDomain, 9)
	slot, err := manager.CreateDevice(t.Context(), domainDevice.AddRequest{DeviceID: "sales"})
	require.NoError(t, err)
	manager.applyStoreJID(slot, ad)
	for _, id := range []string{"missing", ad.String(), ad.ToNonAD().String()} {
		_, err := manager.EnsureClient(t.Context(), id)
		require.ErrorIs(t, err, pkgError.ErrDeviceNotFound)
	}
	require.Len(t, manager.ListDevices(), 1)
	require.Nil(t, slot.GetClient())
	require.Equal(t, ad.String(), slot.ADJID())
}

func TestEnsureClientConcurrentInitialization(t *testing.T) {
	manager := NewDeviceManager(newTestSQLStore(t), nil, nil)
	ctx := t.Context()
	slot, err := manager.CreateDevice(ctx, domainDevice.AddRequest{DeviceID: "sales"})
	require.NoError(t, err)
	start := make(chan struct{})
	clients := make(chan *whatsmeow.Client, 16)
	for range cap(clients) {
		go func() {
			<-start
			_, err := manager.EnsureClient(ctx, slot.ID())
			if err != nil {
				t.Error(err)
			}
			clients <- slot.GetClient()
		}()
	}
	close(start)
	for range cap(clients) {
		client := <-clients
		require.NotNil(t, client)
		require.Same(t, client, slot.GetClient())
	}
}

func TestPairingStoresFirstIdentityAndMessageSecretsInKeysDatabase(t *testing.T) {
	ctx := t.Context()
	primary, keys := newTestSQLStore(t), newTestSQLStore(t)
	manager := NewDeviceManager(primary, keys, nil)
	_, err := manager.CreateDevice(ctx, domainDevice.AddRequest{DeviceID: "sales"})
	require.NoError(t, err)
	slot, err := manager.EnsureClient(ctx, "sales")
	require.NoError(t, err)
	device := slot.GetClient().Store
	ad := types.NewADJID("628111111111", types.WhatsAppDomain, 9)
	device.ID = &ad
	device.Account = newTestStoreDevice(primary, ad, "").Account
	require.NoError(t, device.Save(ctx))
	require.NoError(t, device.Identities.PutIdentity(ctx, "peer", [32]byte{1}))
	chat := types.NewJID("628222222222", types.DefaultUserServer)
	require.NoError(t, device.MsgSecrets.PutMessageSecret(ctx, chat, chat, "poll", []byte("secret")))
	require.NoError(t, device.Save(ctx))
	require.Same(t, primary, device.PrivacyTokens.(*sqlstore.SQLStore).Container)
	require.Same(t, keys, device.Sessions.(*sqlstore.SQLStore).Container)

	restarted := NewDeviceManager(primary, keys, nil)
	require.NoError(t, restarted.LoadExistingDevices(ctx))
	loaded, err := restarted.EnsureClient(ctx, ad.ToNonAD().String())
	require.NoError(t, err)
	store := loaded.GetClient().Store
	trusted, err := store.Identities.IsTrustedIdentity(ctx, "peer", [32]byte{2})
	require.NoError(t, err)
	require.False(t, trusted, "identity was not retained in the keys database")
	secret, _, err := store.MsgSecrets.GetMessageSecret(ctx, chat, chat, "poll")
	require.NoError(t, err)
	require.Equal(t, []byte("secret"), secret)
	require.NoError(t, device.Delete(ctx))
	assertStoreLacksJID(t, ctx, primary, ad.ToNonAD().String())
	assertStoreLacksJID(t, ctx, keys, ad.ToNonAD().String())
}

func TestPairingFailsIfKeysDatabaseUnavailable(t *testing.T) {
	ctx := t.Context()
	primary, keys := newTestSQLStore(t), newTestSQLStore(t)
	manager := NewDeviceManager(primary, keys, nil)
	device := primary.NewDevice()
	require.NoError(t, manager.configureKeysStore(ctx, device))
	require.NoError(t, keys.Close())
	ad := types.NewADJID("628111111111", types.WhatsAppDomain, 9)
	device.ID = &ad
	device.Account = newTestStoreDevice(primary, ad, "").Account
	require.Error(t, device.Save(ctx))
	assertStoreLacksJID(t, ctx, primary, ad.ToNonAD().String())
}
