package whatsapp

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
)

// pairedTestClient returns a client whose store holds a paired session.
func pairedTestClient(t *testing.T) (*sqlstore.Container, types.JID, *whatsmeow.Client) {
	t.Helper()
	container := newTestSQLStore(t)
	ad := types.NewADJID("6281777000099", types.WhatsAppDomain, 28)
	storeDevice := newTestStoreDevice(container, ad, "Sales")
	require.NoError(t, storeDevice.Save(context.Background()))
	client := newClient(storeDevice, nil)
	t.Cleanup(client.Disconnect)
	return container, ad, client
}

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

// socksDestination answers SOCKS5 greetings without auth and reports the
// destination each CONNECT request asks for.
func socksDestination(t *testing.T) (string, <-chan string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	dest := make(chan string, 16)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
				read := func(n int) []byte {
					b := make([]byte, n)
					if _, err := io.ReadFull(conn, b); err != nil {
						return nil
					}
					return b
				}
				greeting := read(2)
				if greeting == nil || read(int(greeting[1])) == nil {
					return
				}
				if _, err := conn.Write([]byte{0x05, 0x00}); err != nil {
					return
				}
				request := read(4)
				if request == nil {
					return
				}
				var host string
				switch request[3] {
				case 0x01:
					ip := read(4)
					if ip == nil {
						return
					}
					host = net.IP(ip).String()
				case 0x03:
					size := read(1)
					if size == nil {
						return
					}
					name := read(int(size[0]))
					if name == nil {
						return
					}
					host = string(name)
				default:
					return
				}
				port := read(2)
				if port == nil {
					return
				}
				dest <- net.JoinHostPort(host, strconv.Itoa(int(port[0])<<8|int(port[1])))
			}()
		}
	}()
	return ln.Addr().String(), dest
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

// unreadableRegistry fails every attempt to list the device registry.
type unreadableRegistry struct{ *proxyStubStorage }

func (unreadableRegistry) ListDeviceRecords() ([]*domainChatStorage.DeviceRecord, error) {
	return nil, errors.New("database is locked")
}

// flakyRegistry fails to list the device registry until it is made readable.
type flakyRegistry struct {
	*proxyStubStorage
	readable atomic.Bool
}

func (s *flakyRegistry) ListDeviceRecords() ([]*domainChatStorage.DeviceRecord, error) {
	if !s.readable.Load() {
		return nil, errors.New("database is locked")
	}
	return s.proxyStubStorage.ListDeviceRecords()
}

// proxyReadFailsOnce fails the first read of a device's proxy.
type proxyReadFailsOnce struct {
	*proxyStubStorage
	read atomic.Bool
}

func (s *proxyReadFailsOnce) GetDeviceProxyURL(deviceID string) (*string, error) {
	if !s.read.Swap(true) {
		return nil, errors.New("database is locked")
	}
	return s.proxyStubStorage.GetDeviceProxyURL(deviceID)
}

func setRegistryRetryForTest(t *testing.T, interval time.Duration) {
	t.Helper()
	old := registryRetryInterval
	registryRetryInterval = interval
	t.Cleanup(func() { registryRetryInterval = old })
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

	container, _, client := pairedTestClient(t)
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

	container, _, client := pairedTestClient(t)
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

// closingProxy accepts connections and closes them at once, so dials through it
// fail fast.
func closingProxy(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	return ln.Addr().String()
}

// Media transfers do not take routeMu, so a proxy change must be safe while one is
// running; run with -race.
func TestAProxyChangeDuringAMediaTransferIsRaceFree(t *testing.T) {
	media := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("media")) }))
	t.Cleanup(media.Close)
	repo := proxyTestRepo(t)
	require.NoError(t, repo.SaveDeviceRecord(&domainChatStorage.DeviceRecord{DeviceID: "slot-a"}))
	container, _, client := pairedTestClient(t)
	manager := NewDeviceManager(container, nil, repo)
	manager.AddDevice(NewDeviceInstance("slot-a", client, nil))
	proxies := []string{"socks5://" + closingProxy(t), "socks5://" + closingProxy(t)}

	transfers := make(chan struct{})
	go func() {
		defer close(transfers)
		for range 50 {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			if resp, err := client.DangerousInternals().DoMediaDownloadRequest(ctx, media.URL); err == nil {
				_ = resp.Body.Close()
			}
			cancel()
		}
	}()
	for i := range 20 {
		require.NoError(t, manager.SetDeviceProxy("slot-a", proxies[i%2]))
	}
	<-transfers
}

// A pairing socket is open on the current route and nothing would move it, so a
// change during pairing is refused before it is stored.
func TestSetDeviceProxyRefusesAChangeDuringPairing(t *testing.T) {
	repo := proxyTestRepo(t)
	require.NoError(t, repo.SaveDeviceRecord(&domainChatStorage.DeviceRecord{DeviceID: "slot-a"}))
	container := newTestSQLStore(t)
	client := newClient(container.NewDevice(), nil)
	manager := NewDeviceManager(container, nil, repo)
	manager.AddDevice(NewDeviceInstance("slot-a", client, nil))
	pairing := clientPairing
	clientPairing = func(c *whatsmeow.Client) bool { return c == client }
	t.Cleanup(func() { clientPairing = pairing })

	require.ErrorIs(t, manager.SetDeviceProxy("slot-a", "socks5://"+closingProxy(t)), pkgError.ErrDevicePairing)
	stored, err := repo.GetDeviceProxyURL("slot-a")
	require.NoError(t, err)
	require.Nil(t, stored)
}

func TestSetDeviceProxyGivesARestoredSessionARegistryRow(t *testing.T) {
	addr, first := standInProxy(t)
	repo := proxyTestRepo(t)
	container, ad, client := pairedTestClient(t)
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
	// ListDeviceRecords orders by created_at, so the old auto-created row comes first.
	require.NoError(t, repo.SaveDeviceRecord(&domainChatStorage.DeviceRecord{DeviceID: ad.String(), JID: ad.ToNonAD().String(), ADJID: ad.String()}))
	require.NoError(t, repo.SaveDeviceRecord(&domainChatStorage.DeviceRecord{DeviceID: "slot-a", JID: ad.ToNonAD().String(), ADJID: ad.String()}))
	proxyURL := "socks5://" + addr
	require.NoError(t, repo.SetDeviceProxyURL("slot-a", &proxyURL))

	isolateStartupGlobals(t)

	client := InitWaCLI(ctx, container, nil, repo)
	require.NoError(t, GetDeviceManager().LoadExistingDevices(ctx))
	connectInBackground(t, client)
	requireDialedThrough(t, first, 0x05)
}

// When the registry cannot be read, nothing tells the startup client which slot,
// and so which proxy, it serves; it must not connect through WHATSAPP_PROXY.
// A slot whose proxy could not be read is blocked; once storage recovers, sending
// the same proxy again applies it.
func TestSetDeviceProxyRetriesARouteThatFailedToApply(t *testing.T) {
	addr, first := standInProxy(t)
	ctx := context.Background()
	container := newTestSQLStore(t)
	ad := types.NewADJID("6281777000099", types.WhatsAppDomain, 28)
	require.NoError(t, newTestStoreDevice(container, ad, "Sales").Save(ctx))
	repo := &proxyReadFailsOnce{proxyStubStorage: proxyTestRepo(t)}
	require.NoError(t, repo.SaveDeviceRecord(&domainChatStorage.DeviceRecord{DeviceID: "slot-a", JID: ad.ToNonAD().String(), ADJID: ad.String()}))
	proxyURL := "socks5://" + addr
	require.NoError(t, repo.SetDeviceProxyURL("slot-a", &proxyURL))
	isolateStartupGlobals(t)

	client := InitWaCLI(ctx, container, nil, repo)
	manager := GetDeviceManager()
	require.NoError(t, manager.LoadExistingDevices(ctx))
	require.ErrorIs(t, <-connectInBackground(t, client), errDeviceProxyUnavailable)

	require.NoError(t, manager.SetDeviceProxy("slot-a", proxyURL))
	requireDialedThrough(t, first, 0x05)
}

func TestTheStartupClientIsBlockedWhenTheRegistryCannotBeRead(t *testing.T) {
	addr, first := standInProxy(t)
	setGlobalProxyForTest(t, "http://"+addr)
	ctx := context.Background()
	container, _, _ := pairedTestClient(t)
	isolateStartupGlobals(t)

	client := InitWaCLI(ctx, container, nil, unreadableRegistry{proxyTestRepo(t)})
	require.NoError(t, GetDeviceManager().LoadExistingDevices(ctx))
	require.ErrorIs(t, <-connectInBackground(t, client), errDeviceProxyUnavailable)
	select {
	case <-first:
		t.Fatal("the startup client connected through WHATSAPP_PROXY")
	case <-time.After(200 * time.Millisecond):
	}
}

// With the registry unreadable, the sessions restored from the store have no known
// slot and so no known proxy: none of them may connect through WHATSAPP_PROXY, and
// none may be moved there by a proxy change.
func TestRestoredSessionsStayBlockedWhileTheRegistryCannotBeRead(t *testing.T) {
	addr, first := standInProxy(t)
	setGlobalProxyForTest(t, "http://"+addr)
	ctx := context.Background()
	container := newTestSQLStore(t)
	for _, ad := range []types.JID{
		types.NewADJID("6281777000099", types.WhatsAppDomain, 28),
		types.NewADJID("6281777000011", types.WhatsAppDomain, 5),
	} {
		require.NoError(t, newTestStoreDevice(container, ad, "Sales").Save(ctx))
	}
	isolateStartupGlobals(t)

	InitWaCLI(ctx, container, nil, unreadableRegistry{proxyTestRepo(t)})
	manager := GetDeviceManager()
	require.NoError(t, manager.LoadExistingDevices(ctx))
	devices := manager.ListDevices()
	require.Len(t, devices, 2)
	for _, listed := range devices {
		inst, err := manager.EnsureClient(ctx, listed.ID())
		require.NoError(t, err)
		require.ErrorIs(t, <-connectInBackground(t, inst.GetClient()), errDeviceProxyUnavailable, listed.ID())
		require.ErrorIs(t, manager.SetDeviceProxy(listed.ID(), ""), errDeviceRegistryUnreadable, listed.ID())
		require.ErrorIs(t, <-connectInBackground(t, inst.GetClient()), errDeviceProxyUnavailable, listed.ID())
	}
	select {
	case <-first:
		t.Fatal("a restored session connected through WHATSAPP_PROXY")
	case <-time.After(200 * time.Millisecond):
	}
}

// Once the registry can be read again, each restored session is moved into its
// slot and reconnects through that slot's proxy, never through WHATSAPP_PROXY.
func TestRestoredSessionsTakeTheirSlotProxiesOnceTheRegistryCanBeRead(t *testing.T) {
	globalAddr, globalFirst := standInProxy(t)
	setGlobalProxyForTest(t, "http://"+globalAddr)
	setRegistryRetryForTest(t, 10*time.Millisecond)
	ctx := context.Background()
	container := newTestSQLStore(t)
	repo := &flakyRegistry{proxyStubStorage: proxyTestRepo(t)}
	var slotFirst []<-chan byte
	for i, ad := range []types.JID{
		types.NewADJID("6281777000099", types.WhatsAppDomain, 28),
		types.NewADJID("6281777000011", types.WhatsAppDomain, 5),
	} {
		require.NoError(t, newTestStoreDevice(container, ad, "Sales").Save(ctx))
		slot := "slot-" + strconv.Itoa(i)
		require.NoError(t, repo.SaveDeviceRecord(&domainChatStorage.DeviceRecord{DeviceID: slot, JID: ad.ToNonAD().String(), ADJID: ad.String()}))
		addr, first := standInProxy(t)
		proxyURL := "socks5://" + addr
		require.NoError(t, repo.SetDeviceProxyURL(slot, &proxyURL))
		slotFirst = append(slotFirst, first)
	}
	isolateStartupGlobals(t)

	InitWaCLI(ctx, container, nil, repo)
	manager := GetDeviceManager()
	require.NoError(t, manager.LoadExistingDevices(ctx))
	for _, listed := range manager.ListDevices() {
		inst, err := manager.EnsureClient(ctx, listed.ID())
		require.NoError(t, err)
		require.ErrorIs(t, <-connectInBackground(t, inst.GetClient()), errDeviceProxyUnavailable, listed.ID())
	}

	repo.readable.Store(true)
	for _, first := range slotFirst {
		requireDialedThrough(t, first, 0x05)
	}
	select {
	case <-globalFirst:
		t.Fatal("a restored session connected through WHATSAPP_PROXY")
	case <-time.After(200 * time.Millisecond):
	}
}

// GET and PATCH answer with DeviceProxy, so a token anywhere in a stored proxy,
// including one saved before paths and queries were rejected, must not show.
func TestDeviceProxyShowsNoToken(t *testing.T) {
	repo := proxyTestRepo(t)
	manager := NewDeviceManager(newTestSQLStore(t), nil, repo)
	manager.AddDevice(NewDeviceInstance("slot-a", nil, nil))
	stored := "socks5://DUMMY_TOKEN:DUMMY_TOKEN@relay.internal:1080/DUMMY_TOKEN?token=DUMMY_TOKEN#DUMMY_TOKEN"
	require.NoError(t, repo.SetDeviceProxyURL("slot-a", &stored))

	shown, err := manager.DeviceProxy("slot-a")
	require.NoError(t, err)
	require.Equal(t, "socks5://***@relay.internal:1080", shown)
}

// Go reads the proxy environment once per process, so the test re-runs itself
// with HTTPS_PROXY set.
func TestADeviceSOCKSProxyIgnoresTheProxyEnvironment(t *testing.T) {
	if os.Getenv("GOWA_TEST_ENV_PROXY") == "" {
		// os.Args[0] is this test binary, re-run with a fixed argument.
		cmd := exec.Command(os.Args[0], "-test.run=^TestADeviceSOCKSProxyIgnoresTheProxyEnvironment$") // nosemgrep
		cmd.Env = append(os.Environ(), "GOWA_TEST_ENV_PROXY=1", "HTTPS_PROXY=http://127.0.0.1:3128", "NO_PROXY=")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
		return
	}
	addr, dest := socksDestination(t)
	repo := proxyTestRepo(t)
	require.NoError(t, repo.SaveDeviceRecord(&domainChatStorage.DeviceRecord{DeviceID: "slot-a"}))
	proxyURL := "socks5://" + addr
	require.NoError(t, repo.SetDeviceProxyURL("slot-a", &proxyURL))

	manager := NewDeviceManager(newTestSQLStore(t), nil, repo)
	inst, err := manager.EnsureClient(context.Background(), "slot-a")
	require.NoError(t, err)
	connectInBackground(t, inst.GetClient())
	select {
	case got := <-dest:
		require.Equal(t, "web.whatsapp.com:443", got)
	case <-time.After(10 * time.Second):
		t.Fatal("the client never dialed the proxy")
	}
}
