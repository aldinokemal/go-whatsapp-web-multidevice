package whatsapp

import (
	"context"
	"database/sql"
	"io"
	"net"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/websocket"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

// standInProxy accepts connections and reports the first byte each one sends:
// 0x05 opens a SOCKS5 handshake, 'C' an HTTP CONNECT.
func standInProxy(t *testing.T) (string, <-chan byte) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	first := make(chan byte, 8)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			b := make([]byte, 1)
			if _, err := io.ReadFull(conn, b); err == nil {
				first <- b[0]
			}
			_ = conn.Close()
		}
	}()
	return ln.Addr().String(), first
}

func requireDialedThrough(t *testing.T, first <-chan byte, want byte) {
	t.Helper()
	select {
	case got := <-first:
		require.Equal(t, want, got)
	case <-time.After(10 * time.Second):
		t.Fatal("the client never dialed the proxy")
	}
}

// proxyStubStorage keeps device records and their proxies in memory.
type proxyStubStorage struct {
	domainChatStorage.IChatStorageRepository
	records map[string]*domainChatStorage.DeviceRecord
	order   []string
	proxies map[string]string
}

func proxyTestRepo(t *testing.T) *proxyStubStorage {
	t.Helper()
	return &proxyStubStorage{records: map[string]*domainChatStorage.DeviceRecord{}, proxies: map[string]string{}}
}

func (s *proxyStubStorage) SaveDeviceRecord(record *domainChatStorage.DeviceRecord) error {
	if s.records[record.DeviceID] == nil {
		s.order = append(s.order, record.DeviceID)
	}
	s.records[record.DeviceID] = record
	return nil
}

func (s *proxyStubStorage) ListDeviceRecords() ([]*domainChatStorage.DeviceRecord, error) {
	records := make([]*domainChatStorage.DeviceRecord, 0, len(s.order))
	for _, id := range s.order {
		records = append(records, s.records[id])
	}
	return records, nil
}

func (s *proxyStubStorage) SetDeviceProxyURL(deviceID string, proxyURL *string) error {
	if s.records[deviceID] == nil {
		return sql.ErrNoRows
	}
	if proxyURL == nil {
		delete(s.proxies, deviceID)
	} else {
		s.proxies[deviceID] = *proxyURL
	}
	return nil
}

func (s *proxyStubStorage) GetDeviceProxyURL(deviceID string) (*string, error) {
	proxyURL, ok := s.proxies[deviceID]
	if !ok {
		return nil, nil
	}
	return &proxyURL, nil
}

func setGlobalProxyForTest(t *testing.T, proxyURL string) {
	t.Helper()
	old := config.WhatsappProxy
	config.WhatsappProxy = proxyURL
	t.Cleanup(func() { config.WhatsappProxy = old })
}

func connectInBackground(t *testing.T, client *whatsmeow.Client) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- client.Connect() }()
	t.Cleanup(client.Disconnect)
	return done
}

func TestEnsureClientDialsThroughTheDeviceProxy(t *testing.T) {
	addr, first := standInProxy(t)
	repo := proxyTestRepo(t)
	require.NoError(t, repo.SaveDeviceRecord(&domainChatStorage.DeviceRecord{DeviceID: "slot-a"}))
	proxyURL := "socks5://slot-a:secret@" + addr
	require.NoError(t, repo.SetDeviceProxyURL("slot-a", &proxyURL))

	manager := NewDeviceManager(newTestSQLStore(t), nil, repo)
	inst, err := manager.EnsureClient(context.Background(), "slot-a")
	require.NoError(t, err)

	connectInBackground(t, inst.GetClient())
	requireDialedThrough(t, first, 0x05)
}

func TestEnsureClientFallsBackToWhatsappProxy(t *testing.T) {
	addr, first := standInProxy(t)
	setGlobalProxyForTest(t, "http://"+addr)
	repo := proxyTestRepo(t)
	require.NoError(t, repo.SaveDeviceRecord(&domainChatStorage.DeviceRecord{DeviceID: "slot-a"}))

	manager := NewDeviceManager(newTestSQLStore(t), nil, repo)
	inst, err := manager.EnsureClient(context.Background(), "slot-a")
	require.NoError(t, err)

	connectInBackground(t, inst.GetClient())
	requireDialedThrough(t, first, 'C')
}

func TestEnsureClientBlocksADeviceWhoseProxyCannotBeApplied(t *testing.T) {
	addr, first := standInProxy(t)
	setGlobalProxyForTest(t, "http://"+addr)
	repo := proxyTestRepo(t)
	require.NoError(t, repo.SaveDeviceRecord(&domainChatStorage.DeviceRecord{DeviceID: "slot-a"}))
	broken := "ftp://relay.internal:21"
	require.NoError(t, repo.SetDeviceProxyURL("slot-a", &broken))

	manager := NewDeviceManager(newTestSQLStore(t), nil, repo)
	inst, err := manager.EnsureClient(context.Background(), "slot-a")
	require.NoError(t, err)

	err = <-connectInBackground(t, inst.GetClient())
	require.ErrorIs(t, err, errDeviceProxyUnavailable)
	select {
	case <-first:
		t.Fatal("a device with a broken proxy of its own fell back to WHATSAPP_PROXY")
	case <-time.After(200 * time.Millisecond):
	}
}

func TestSetDeviceProxyMovesALoggedInClientToTheNewRoute(t *testing.T) {
	socksAddr, socksFirst := standInProxy(t)
	httpAddr, httpFirst := standInProxy(t)
	setGlobalProxyForTest(t, "http://"+httpAddr)
	repo := proxyTestRepo(t)
	require.NoError(t, repo.SaveDeviceRecord(&domainChatStorage.DeviceRecord{DeviceID: "slot-a"}))

	container := newTestSQLStore(t)
	ad := types.NewADJID("6281777000099", types.WhatsAppDomain, 28)
	storeDevice := newTestStoreDevice(container, ad, "Sales")
	require.NoError(t, storeDevice.Save(context.Background()))
	client := whatsmeow.NewClient(storeDevice, nil)
	t.Cleanup(client.Disconnect)
	manager := NewDeviceManager(container, nil, repo)
	manager.AddDevice(NewDeviceInstance("slot-a", client, nil))

	require.NoError(t, manager.SetDeviceProxy("slot-a", "socks5://slot-a:secret@"+socksAddr))
	requireDialedThrough(t, socksFirst, 0x05)
	shown, err := manager.DeviceProxy("slot-a")
	require.NoError(t, err)
	require.Equal(t, "socks5://***@"+socksAddr, shown)

	require.NoError(t, manager.SetDeviceProxy("slot-a", ""))
	requireDialedThrough(t, httpFirst, 'C')
	stored, err := repo.GetDeviceProxyURL("slot-a")
	require.NoError(t, err)
	require.Nil(t, stored)
}

func TestSetDeviceProxyLeavesAnUnchangedProxyAlone(t *testing.T) {
	addr, first := standInProxy(t)
	repo := proxyTestRepo(t)
	require.NoError(t, repo.SaveDeviceRecord(&domainChatStorage.DeviceRecord{DeviceID: "slot-a"}))

	container := newTestSQLStore(t)
	ad := types.NewADJID("6281777000099", types.WhatsAppDomain, 28)
	storeDevice := newTestStoreDevice(container, ad, "Sales")
	require.NoError(t, storeDevice.Save(context.Background()))
	client := whatsmeow.NewClient(storeDevice, nil)
	t.Cleanup(client.Disconnect)
	manager := NewDeviceManager(container, nil, repo)
	manager.AddDevice(NewDeviceInstance("slot-a", client, nil))

	proxyURL := "socks5://" + addr
	require.NoError(t, manager.SetDeviceProxy("slot-a", proxyURL))
	requireDialedThrough(t, first, 0x05)

	require.NoError(t, manager.SetDeviceProxy("slot-a", proxyURL))
	select {
	case <-first:
		t.Fatal("re-sending the current proxy reconnected the device")
	case <-time.After(300 * time.Millisecond):
	}
}

func TestSetDeviceProxyGivesARestoredSessionARegistryRow(t *testing.T) {
	addr, first := standInProxy(t)
	repo := proxyTestRepo(t)
	container := newTestSQLStore(t)
	ad := types.NewADJID("6281777000099", types.WhatsAppDomain, 28)
	storeDevice := newTestStoreDevice(container, ad, "Sales")
	require.NoError(t, storeDevice.Save(context.Background()))
	client := whatsmeow.NewClient(storeDevice, nil)
	t.Cleanup(client.Disconnect)
	manager := NewDeviceManager(container, nil, repo)
	// InitWaCLI registers a restored session this way, without a registry row.
	manager.EnsureDefault(NewDeviceInstance(ad.String(), client, nil))

	require.NoError(t, manager.SetDeviceProxy(ad.String(), "socks5://"+addr))
	requireDialedThrough(t, first, 0x05)
}

func TestSetDeviceProxyRequiresARegisteredDevice(t *testing.T) {
	manager := NewDeviceManager(newTestSQLStore(t), nil, proxyTestRepo(t))

	require.ErrorIs(t, manager.SetDeviceProxy("missing", "socks5://relay.internal:1080"), pkgError.ErrDeviceNotFound)
}

// The startup client takes the proxy of the slot the registry moves it into,
// even when an old auto-created row claims the same companion session.
func TestTheStartupClientTakesTheProxyOfItsSlot(t *testing.T) {
	addr, first := standInProxy(t)
	ctx := context.Background()
	container := newTestSQLStore(t)
	ad := types.NewADJID("6281777000099", types.WhatsAppDomain, 28)
	require.NoError(t, newTestStoreDevice(container, ad, "Sales").Save(ctx))
	repo := proxyTestRepo(t)
	require.NoError(t, repo.SaveDeviceRecord(&domainChatStorage.DeviceRecord{DeviceID: "slot-a", JID: ad.ToNonAD().String(), ADJID: ad.String()}))
	require.NoError(t, repo.SaveDeviceRecord(&domainChatStorage.DeviceRecord{DeviceID: ad.String(), JID: ad.ToNonAD().String(), ADJID: ad.String()}))
	proxyURL := "socks5://" + addr
	require.NoError(t, repo.SetDeviceProxyURL("slot-a", &proxyURL))

	globalStateMu.Lock()
	oldManager, oldClient, oldDB, oldKeys := deviceManager, cli, db, keysDB
	deviceManager = nil
	globalStateMu.Unlock()
	oldOS, oldPlatform := store.DeviceProps.Os, store.DeviceProps.PlatformType
	oldChatwoot := config.ChatwootEnabled
	config.ChatwootEnabled = false
	oldBroadcast := websocket.Broadcast
	websocket.Broadcast = make(chan websocket.BroadcastMessage, 10)
	t.Cleanup(func() {
		websocket.Broadcast = oldBroadcast
		config.ChatwootEnabled = oldChatwoot
		store.DeviceProps.Os, store.DeviceProps.PlatformType = oldOS, oldPlatform
		globalStateMu.Lock()
		deviceManager, cli, db, keysDB = oldManager, oldClient, oldDB, oldKeys
		globalStateMu.Unlock()
	})

	client := InitWaCLI(ctx, container, nil, repo)
	require.NoError(t, GetDeviceManager().LoadExistingDevices(ctx))
	connectInBackground(t, client)
	requireDialedThrough(t, first, 0x05)
}
