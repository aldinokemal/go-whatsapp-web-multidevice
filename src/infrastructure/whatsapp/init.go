package whatsapp

import (
	"context"
	"sync"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store/sqlstore"
	waLog "go.mau.fi/whatsmeow/util/log"
)

// Type definitions
type ExtractedMedia struct {
	MediaPath string `json:"media_path"`
	MimeType  string `json:"mime_type"`
	Caption   string `json:"caption"`
}

// Global variables
var (
	globalStateMu sync.RWMutex
	deviceManager *DeviceManager
	log           waLog.Logger
)

// InitWaCLI initializes the startup client and returns the manager that owns it.
func InitWaCLI(ctx context.Context, storeContainer, keysStoreContainer *sqlstore.Container, chatStorageRepo domainChatStorage.IChatStorageRepository) *DeviceManager {
	device, err := storeContainer.GetFirstDevice(ctx)
	if err != nil {
		log.Errorf("Failed to get device: %v", err)
		panic(err)
	}

	if device == nil {
		log.Errorf("No device found")
		panic("No device found")
	}

	configureDeviceProps()

	dm := InitializeDeviceManager(storeContainer, keysStoreContainer, chatStorageRepo)
	if err := dm.configureKeysStore(ctx, device); err != nil {
		log.Errorf("Failed to configure keys store: %v", err)
		panic(err)
	}

	instanceID := ""
	if device.ID != nil {
		instanceID = device.ID.String()
	}

	// Create and configure the client with filtered logging to avoid noisy reconnection EOF errors
	baseLogger := waLog.Stdout("Client", config.WhatsappLogLevel, true)
	client := whatsmeow.NewClient(device, newFilteredLogger(baseLogger))
	applyClientProxy(client, effectiveProxyURL(chatStorageRepo, instanceID), baseLogger, instanceID)
	client.EnableAutoReconnect = true
	client.AutoTrustIdentity = true

	deviceRepo := newDeviceChatStorage(instanceID, chatStorageRepo)
	instance := NewDeviceInstance(instanceID, client, deviceRepo)

	dm.EnsureDefault(instance)
	client.AddEventHandler(dm.eventHandler(client))

	return dm
}
