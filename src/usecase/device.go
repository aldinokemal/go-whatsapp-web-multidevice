package usecase

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainApp "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/app"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	domainDevice "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/device"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/validations"
	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow/types"
)

type serviceDevice struct {
	manager *whatsapp.DeviceManager
	app     domainApp.IAppUsecase
	notify  DeviceNotifier
}

func NewDeviceService(manager *whatsapp.DeviceManager, app domainApp.IAppUsecase, notify DeviceNotifier) domainDevice.IDeviceUsecase {
	return &serviceDevice{
		manager: manager,
		app:     app,
		notify:  notify,
	}
}

func (s *serviceDevice) ListDevices(_ context.Context, request pagination.Request) (pagination.Page[domainDevice.Device], error) {
	var result pagination.Page[domainDevice.Device]
	if err := validations.ValidatePage(&request.Limit, request.Offset); err != nil {
		return result, err
	}
	var instances []*whatsapp.DeviceInstance
	if s.manager != nil {
		instances = s.manager.ListDevices()
	}
	page := pagination.Slice(instances, request.Limit, request.Offset)
	result.Pagination = page.Pagination
	result.Data = make([]domainDevice.Device, 0, len(page.Data))
	for _, inst := range page.Data {
		inst.UpdateStateFromClient()
		result.Data = append(result.Data, convertInstance(inst))
	}
	return result, nil
}

func (s *serviceDevice) GetDevice(ctx context.Context, deviceID string) (*domainDevice.Device, error) {
	if s.manager == nil {
		return nil, fmt.Errorf("device manager not initialized")
	}
	if inst, ok := s.manager.GetDeviceForRequest(ctx, deviceID); ok {
		device := convertInstance(inst)
		return &device, nil
	}
	return nil, pkgError.ErrDeviceNotFound
}

func (s *serviceDevice) AddDevice(ctx context.Context, req domainDevice.AddRequest) (*domainDevice.Device, error) {
	if err := validations.ValidateDeviceWebhookConfig(req.DeviceWebhookConfig); err != nil {
		return nil, err
	}
	req.ProxyURL = strings.TrimSpace(req.ProxyURL)
	if err := validations.ValidateProxyURL(req.ProxyURL); err != nil {
		return nil, err
	}
	if req.DeviceID != "" {
		if err := validations.ValidateDeviceID(ctx, req.DeviceID); err != nil {
			return nil, err
		}
	}
	inst, err := s.manager.CreateDevice(ctx, req)
	if errors.Is(err, chatstorage.ErrDeviceAlreadyExists) {
		return nil, pkgError.DeviceAlreadyExistsError(fmt.Sprintf("device %s already exists", req.DeviceID))
	}
	if err != nil {
		return nil, err
	}
	device := convertInstance(inst)
	device.ProxyURL = whatsapp.RedactProxyURL(req.ProxyURL)
	return &device, nil
}

func (s *serviceDevice) RemoveDevice(ctx context.Context, deviceID string) error {
	if err := validations.ValidateDeviceID(ctx, deviceID); err != nil {
		return err
	}
	if s.manager == nil {
		return fmt.Errorf("device manager not initialized")
	}
	// Deleting a device fully purges it: logs it out of WhatsApp, clears its session
	// and chat data, then removes the slot from the registry. (Logout, in contrast,
	// keeps the slot.) The WhatsApp unlink itself is best-effort inside PurgeDevice
	// (an already-dead session must not block the delete), but failures of the LOCAL
	// cleanup (chatstorage / store / keys rows) are surfaced: DELETE promises a real
	// purge, so we propagate the error instead of masking it as success.
	if err := s.manager.PurgeDevice(ctx, deviceID); err != nil {
		if errors.Is(err, pkgError.ErrDeviceNotFound) {
			return pkgError.ErrDeviceNotFound
		}
		logrus.WithError(err).Warnf("[DEVICE] purge for %s failed", deviceID)
		return fmt.Errorf("purge device %s: %w", deviceID, err)
	}

	s.notify.send("DEVICE_REMOVED", fmt.Sprintf("Device %s removed", deviceID), deviceID)
	return nil
}

func (s *serviceDevice) LoginDevice(ctx context.Context, deviceID string) (domainApp.LoginResponse, error) {
	if s.app == nil {
		return domainApp.LoginResponse{}, fmt.Errorf("app usecase not initialized")
	}
	return s.app.Login(ctx, deviceID)
}

func (s *serviceDevice) LoginDeviceWithCode(ctx context.Context, deviceID string, phone string) (string, error) {
	if s.app == nil {
		return "", fmt.Errorf("app usecase not initialized")
	}
	return s.app.LoginWithCode(ctx, deviceID, phone)
}

func (s *serviceDevice) PasskeyChallenge(ctx context.Context, deviceID string) (domainApp.PasskeyChallengeResponse, error) {
	if s.app == nil {
		return domainApp.PasskeyChallengeResponse{}, fmt.Errorf("app usecase not initialized")
	}
	return s.app.PasskeyChallenge(ctx, deviceID)
}

func (s *serviceDevice) PasskeyResponse(ctx context.Context, deviceID string, assertion *types.WebAuthnResponse) error {
	if s.app == nil {
		return fmt.Errorf("app usecase not initialized")
	}
	return s.app.PasskeyResponse(ctx, deviceID, assertion)
}

func (s *serviceDevice) PasskeyConfirm(ctx context.Context, deviceID string) error {
	if s.app == nil {
		return fmt.Errorf("app usecase not initialized")
	}
	return s.app.PasskeyConfirm(ctx, deviceID)
}

func (s *serviceDevice) LogoutDevice(ctx context.Context, deviceID string) error {
	if s.app == nil {
		return fmt.Errorf("app usecase not initialized")
	}
	return s.app.Logout(ctx, deviceID)
}

func (s *serviceDevice) ReconnectDevice(ctx context.Context, deviceID string) error {
	if s.app == nil {
		return fmt.Errorf("app usecase not initialized")
	}
	return s.app.Reconnect(ctx, deviceID)
}

func (s *serviceDevice) GetStatus(ctx context.Context, deviceID string) (domainApp.StatusResponse, error) {
	if s.app == nil {
		return domainApp.StatusResponse{}, fmt.Errorf("app usecase not initialized")
	}
	return s.app.Status(ctx, deviceID)
}

func (s *serviceDevice) PatchDeviceWebhookConfig(ctx context.Context, deviceID string, patch chatstorage.DeviceWebhookPatch) (*chatstorage.DeviceWebhookConfig, error) {
	storage, err := s.deviceStorage(deviceID)
	if err != nil {
		return nil, err
	}
	if patch.WebhookURL == nil && patch.WebhookSecret == nil && patch.WebhookEvents == nil && patch.WebhookInsecureSkipVerify == nil && patch.WebhookHeaders == nil {
		return nil, pkgError.ValidationError("at least one webhook field is required")
	}
	if err := validations.ValidateDeviceWebhookConfig(&chatstorage.DeviceWebhookConfig{WebhookURL: patch.WebhookURL, WebhookHeaders: patch.WebhookHeaders}); err != nil {
		return nil, err
	}
	config, err := storage.PatchDeviceWebhookConfig(ctx, deviceID, patch)
	if err != nil {
		return nil, fmt.Errorf("failed to update device webhook config: %w", err)
	}
	s.notify.send("DEVICE_WEBHOOK_CONFIG_UPDATED", fmt.Sprintf("Device %s webhook config updated", deviceID), deviceID)
	return config, nil
}

func (s *serviceDevice) GetDeviceWebhookConfig(ctx context.Context, deviceID string) (*chatstorage.DeviceWebhookConfig, error) {
	storage, err := s.deviceStorage(deviceID)
	if err != nil {
		return nil, err
	}
	return storage.GetDeviceWebhookConfig(ctx, deviceID)
}

func convertInstance(inst *whatsapp.DeviceInstance) domainDevice.Device {
	if inst == nil {
		return domainDevice.Device{}
	}

	state := deriveState(inst)
	jid, phone, name := inst.Identity()

	return domainDevice.Device{
		ID:          inst.ID(),
		PhoneNumber: phone,
		DisplayName: name,
		State:       state,
		JID:         jid,
		SenderRef:   blastSenderRef(inst, jid),
		CreatedAt:   inst.CreatedAt().UTC(),
	}
}

func deriveState(inst *whatsapp.DeviceInstance) domainDevice.DeviceState {
	if inst == nil {
		return domainDevice.DeviceStateDisconnected
	}

	client := inst.GetClient()
	state := inst.State()
	if client != nil {
		if client.IsLoggedIn() {
			state = domainDevice.DeviceStateLoggedIn
		} else if client.IsConnected() {
			state = domainDevice.DeviceStateConnected
		} else {
			state = domainDevice.DeviceStateDisconnected
		}
		inst.SetState(state)
	}

	return state
}

// SetDeviceProxy stores the device's proxy and applies it.
func (s *serviceDevice) SetDeviceProxy(ctx context.Context, deviceID string, proxyURL string) (domainDevice.ProxySettings, error) {
	proxyURL = strings.TrimSpace(proxyURL)
	if err := validations.ValidateProxyURL(proxyURL); err != nil {
		return domainDevice.ProxySettings{}, err
	}
	storage, err := s.deviceStorage(deviceID)
	if err != nil {
		return domainDevice.ProxySettings{}, err
	}
	// Keep a login or reconnect from using the previous route between the
	// settings write and the transport swap.
	slot, ok := s.manager.GetDevice(deviceID)
	if !ok {
		return domainDevice.ProxySettings{}, pkgError.ErrDeviceNotFound
	}
	unlock, err := slot.LockLogin(ctx)
	if err != nil {
		return domainDevice.ProxySettings{}, err
	}
	defer unlock()
	if current, _ := s.manager.GetDevice(deviceID); current != slot {
		return domainDevice.ProxySettings{}, pkgError.ErrDeviceNotFound
	}
	if err := storage.SetDeviceProxyURL(deviceID, proxyURL); err != nil {
		return domainDevice.ProxySettings{}, fmt.Errorf("failed to set device proxy: %w", err)
	}
	reconnected, err := s.manager.ApplyDeviceProxy(deviceID)
	if err != nil {
		return domainDevice.ProxySettings{}, fmt.Errorf("device proxy saved but the reconnect failed: %w", err)
	}
	settings, err := s.GetDeviceProxy(ctx, deviceID)
	settings.Reconnected = reconnected
	return settings, err
}

// GetDeviceProxy returns the device's proxy settings, masked.
func (s *serviceDevice) GetDeviceProxy(_ context.Context, deviceID string) (domainDevice.ProxySettings, error) {
	storage, err := s.deviceStorage(deviceID)
	if err != nil {
		return domainDevice.ProxySettings{}, err
	}
	own, err := storage.GetDeviceProxyURL(deviceID)
	if err != nil {
		return domainDevice.ProxySettings{}, fmt.Errorf("failed to get device proxy: %w", err)
	}
	effective := own
	if effective == "" {
		effective = config.WhatsappProxy
	}
	return domainDevice.ProxySettings{
		DeviceID:          deviceID,
		ProxyURL:          whatsapp.RedactProxyURL(own),
		EffectiveProxyURL: whatsapp.RedactProxyURL(effective),
	}, nil
}

// CheckDeviceProxy reaches WhatsApp Web through the given or effective proxy.
func (s *serviceDevice) CheckDeviceProxy(ctx context.Context, deviceID string, proxyURL string) (domainDevice.ProxyCheck, error) {
	proxyURL = strings.TrimSpace(proxyURL)
	if err := validations.ValidateProxyURL(proxyURL); err != nil {
		return domainDevice.ProxyCheck{}, err
	}
	storage, err := s.deviceStorage(deviceID)
	if err != nil {
		return domainDevice.ProxyCheck{}, err
	}
	if proxyURL == "" {
		if proxyURL, err = storage.GetDeviceProxyURL(deviceID); err != nil {
			return domainDevice.ProxyCheck{}, fmt.Errorf("failed to get device proxy: %w", err)
		}
		if proxyURL == "" {
			proxyURL = config.WhatsappProxy
		}
	}
	result := whatsapp.CheckProxy(ctx, proxyURL)
	return domainDevice.ProxyCheck{
		ProxyURL:   whatsapp.RedactProxyURL(proxyURL),
		Reachable:  result.Reachable,
		StatusCode: result.StatusCode,
		LatencyMS:  result.LatencyMS,
		Error:      result.Error,
	}, nil
}

// deviceStorage resolves a registered device's storage.
func (s *serviceDevice) deviceStorage(deviceID string) (chatstorage.IChatStorageRepository, error) {
	if s.manager == nil {
		return nil, fmt.Errorf("device manager not initialized")
	}
	if _, ok := s.manager.GetDevice(deviceID); !ok {
		return nil, pkgError.ErrDeviceNotFound
	}
	storage := s.manager.GetStorage()
	if storage == nil {
		return nil, fmt.Errorf("storage not available")
	}
	return storage, nil
}
