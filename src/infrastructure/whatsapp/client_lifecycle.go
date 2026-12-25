package whatsapp

import (
	"sync"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store/sqlstore"
)

// InitializeDeviceManager creates the global DeviceManager if it doesn't exist.
func InitializeDeviceManager(storeContainer, keysStoreContainer *sqlstore.Container, chatStorageRepo domainChatStorage.IChatStorageRepository) *DeviceManager {
	globalStateMu.Lock()
	defer globalStateMu.Unlock()
	if deviceManager == nil {
		deviceManager = NewDeviceManager(storeContainer, keysStoreContainer, chatStorageRepo)
	}
	return deviceManager
}

// GetDeviceManager returns the global DeviceManager.
func GetDeviceManager() *DeviceManager {
	globalStateMu.RLock()
	defer globalStateMu.RUnlock()
	return deviceManager
}

// DisconnectAll stops every socket without logging out. Only call it at process
// shutdown. RemoveEventHandlers also waits for callbacks already in progress,
// so their synchronous message writes finish before chat storage is closed.
func (m *DeviceManager) DisconnectAll() {
	if m == nil {
		return
	}

	// Do not hold the registry lock while waiting for an event handler.
	m.mu.RLock()
	clients := make([]*whatsmeow.Client, 0, len(m.devices)+1)
	for _, inst := range m.devices {
		client := inst.GetClient()
		inst.VoiceCalls(client).close()
		clients = append(clients, client)
	}
	if m.transient != nil {
		m.transient.VoiceCalls(m.transient.GetClient()).close()
		clients = append(clients, m.transient.GetClient())
	}
	m.mu.RUnlock()

	var wg sync.WaitGroup
	for _, client := range clients {
		if client != nil {
			wg.Go(func() {
				client.Disconnect()
				client.RemoveEventHandlers()
			})
		}
	}
	wg.Wait()
	// Pending Chatwoot status retries would start new message tasks.
	cancelChatwootStatusRetries()
	incomingMessageTasks.Wait()
}
