package usecase

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainApp "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/app"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/validations"
	fiberUtils "github.com/gofiber/utils/v2"
	"github.com/sirupsen/logrus"
	"github.com/skip2/go-qrcode"
	"go.mau.fi/libsignal/logger"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

// DeviceNotifier delivers a slot-scoped update to the dashboard when enabled.
type DeviceNotifier func(code, message, deviceID string)

func (notify DeviceNotifier) send(code, message, deviceID string) {
	if notify != nil {
		notify(code, message, deviceID)
	}
}

type serviceApp struct {
	deviceManager *whatsapp.DeviceManager
	notify        DeviceNotifier
}

func NewAppService(deviceManager *whatsapp.DeviceManager, notify DeviceNotifier) domainApp.IAppUsecase {
	return &serviceApp{deviceManager: deviceManager, notify: notify}
}

func (service *serviceApp) Login(ctx context.Context, deviceID string) (response domainApp.LoginResponse, err error) {
	unlock, err := service.lockLogin(ctx, deviceID)
	if err != nil {
		return response, err
	}
	defer unlock()

	instance, client, err := service.ensureClient(ctx, deviceID)
	if err != nil {
		return response, err
	}

	if client.IsLoggedIn() {
		instance.UpdateStateFromClient()
		return response, pkgError.ErrAlreadyLoggedIn
	}

	// Disconnect first to ensure QR flow starts cleanly.
	instance.VoiceCalls(client).Disconnect()
	client.Disconnect()
	instance.ClearPasskeyState()

	// Start every QR login on a fresh client. Disconnect emits no event, so the QR
	// channel of a previous login stays registered on the client and, once its context
	// expires, disconnects the next session right after its QR code is shown (#851).
	sender := instance.PairedSender()
	if sender == nil {
		instance.SetClient(nil)
		if instance, client, err = service.ensureClient(ctx, deviceID); err != nil {
			return response, err
		}
		sender = instance.PairedSender()
	}

	// A saved session needs a reconnect, not a QR channel. Store.ID is
	// already populated during pairing, before the session is confirmed.
	if sender != nil {
		if sender.GetClient() != client {
			return response, pkgError.ErrNotLoggedIn
		}
		_ = client.Connect()
		instance.UpdateStateFromClient()
		if client.IsLoggedIn() {
			return response, pkgError.ErrAlreadyLoggedIn
		}
		return response, pkgError.ErrSessionSaved
	}

	// Use a detached context for the QR channel so the pairing session
	// survives after the HTTP response is sent. The HTTP request context
	// has a short timeout (e.g. 45s) which would cancel the QR emitter
	// and disconnect the client before the user can scan the code.
	// Total QR window: ~160s (first code 60s + five codes at 20s each).
	qrCtx, qrCancel := context.WithTimeout(context.Background(), 3*time.Minute)

	ch, err := client.GetQRChannel(qrCtx)
	if err != nil {
		qrCancel()
		logrus.Errorf("[LOGIN][%s] GetQRChannel failed: %v", deviceID, err)
		return response, pkgError.ErrQrChannel
	}

	first := make(chan whatsmeow.QRChannelItem, 1)
	go func() {
		defer qrCancel()
		drainLoginQR(qrCtx, ch, first, func(item whatsmeow.QRChannelItem) {
			whatsapp.ForwardLoginQR(qrCtx, instance, client, item)
		})
	}()

	if err = client.Connect(); err != nil {
		qrCancel()
		logger.Error("Error when connect to whatsapp", err)
		return response, pkgError.ErrReconnect
	}

	instance.UpdateStateFromClient()

	select {
	case qr, ok := <-first:
		if !ok {
			return response, pkgError.ErrQrChannel
		}
		path := fmt.Sprintf("%s/scan-qr-%s.png", config.PathQrCode, fiberUtils.UUIDv4())
		if err := qrcode.WriteFile(qr.Code, qrcode.Medium, 512, path); err != nil {
			qrCancel()
			logrus.Errorf("[LOGIN][%s] QR image write failed: %v", deviceID, err)
			return response, pkgError.ErrQrChannel
		}
		duration := qr.Timeout / 2
		time.AfterFunc(duration, func() {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				logrus.Errorf("[LOGIN][%s] QR image removal failed: %v", deviceID, err)
			}
		})
		return domainApp.LoginResponse{ImagePath: path, Code: qr.Code, Duration: duration}, nil
	case <-ctx.Done():
		qrCancel()
		return response, ctx.Err()
	case <-time.After(120 * time.Second):
		qrCancel()
		return response, fmt.Errorf("timeout waiting for QR code")
	}
}

// drainLoginQR hands the first code to the login request and reports every code
// and QR state until whatsmeow finishes pairing or the detached login window
// expires. Success is device.paired, and passkey prompts have their own websocket codes.
func drainLoginQR(ctx context.Context, events <-chan whatsmeow.QRChannelItem, first chan<- whatsmeow.QRChannelItem, report func(whatsmeow.QRChannelItem)) {
	defer close(first)
	sent := false
	for {
		select {
		case <-ctx.Done():
			return
		case item, ok := <-events:
			if !ok {
				return
			}
			switch item.Event {
			case whatsmeow.QRChannelSuccess.Event, whatsmeow.QRChannelEventPasskeyRequest, whatsmeow.QRChannelEventPasskeyResponse:
				continue
			case whatsmeow.QRChannelEventCode:
				if !sent {
					first <- item
					sent = true
				}
			}
			report(item)
		}
	}
}

func (service *serviceApp) LoginWithCode(ctx context.Context, deviceID string, phoneNumber string) (loginCode string, err error) {
	if err = validations.ValidateLoginWithCode(ctx, phoneNumber); err != nil {
		logrus.Errorf("[LOGIN_CODE] Invalid phone number for pairing: %s", err.Error())
		return loginCode, err
	}

	unlock, err := service.lockLogin(ctx, deviceID)
	if err != nil {
		return loginCode, err
	}
	defer unlock()

	instance, client, err := service.ensureClient(ctx, deviceID)
	if err != nil {
		return loginCode, err
	}

	if client.IsLoggedIn() {
		instance.UpdateStateFromClient()
		return loginCode, pkgError.ErrAlreadyLoggedIn
	}

	// Connect before requesting pairing code.
	if !client.IsConnected() {
		if err = client.Connect(); err != nil {
			return loginCode, err
		}
	}

	// Keep the phone number and the pairing code out of the logs: while the code
	// is valid, anyone who reads it can link a device to the account. The device
	// ID is left out too, since a caller may key the device by its phone JID.
	logrus.Info("[LOGIN_CODE] Starting phone pairing")
	loginCode, err = client.PairPhone(ctx, phoneNumber, true, whatsmeow.PairClientChrome, "Chrome (Linux)")
	if err != nil {
		logrus.Errorf("Error when pairing phone: %s", err.Error())
		return loginCode, err
	}

	instance.UpdateStateFromClient()
	logrus.Info("[LOGIN_CODE] Pairing code issued")
	return loginCode, nil
}

func (service *serviceApp) PasskeyChallenge(_ context.Context, deviceID string) (response domainApp.PasskeyChallengeResponse, err error) {
	if service.deviceManager == nil {
		return response, fmt.Errorf("device manager not initialized")
	}

	instance, ok := service.deviceManager.GetDevice(deviceID)
	if !ok || instance == nil {
		return response, pkgError.ErrDeviceNotFound
	}

	challenge, code, skipHandoffUX := instance.PasskeyState()
	response.Status = "none"
	if challenge != nil {
		response.Status = "awaiting_response"
	} else if code != "" {
		response.Status = "awaiting_confirmation"
	}
	response.Challenge = challenge
	response.Code = code
	response.SkipHandoffUX = skipHandoffUX
	return response, nil
}

func (service *serviceApp) PasskeyResponse(ctx context.Context, deviceID string, assertion *types.WebAuthnResponse) error {
	if err := validations.ValidatePasskeyResponse(ctx, assertion); err != nil {
		return err
	}

	if service.deviceManager == nil {
		return fmt.Errorf("device manager not initialized")
	}

	instance, ok := service.deviceManager.GetDevice(deviceID)
	if !ok || instance == nil {
		return pkgError.ErrDeviceNotFound
	}

	client := instance.GetClient()
	if client == nil {
		return pkgError.ErrWaCLI
	}

	challenge, _, _ := instance.PasskeyState()
	if challenge == nil {
		return pkgError.DeviceStateError("no pending passkey pairing request for this device")
	}

	if !client.IsConnected() {
		return pkgError.ErrNotConnected
	}

	if err := client.SendPasskeyResponse(ctx, assertion); err != nil {
		logrus.Errorf("[PASSKEY][%s] failed to send passkey response: %v", deviceID, err)
		return err
	}

	// The PairPasskeyConfirmation event repopulates the confirmation code shortly after.
	instance.ClearPasskeyState()
	return nil
}

func (service *serviceApp) PasskeyConfirm(ctx context.Context, deviceID string) error {
	if service.deviceManager == nil {
		return fmt.Errorf("device manager not initialized")
	}

	instance, ok := service.deviceManager.GetDevice(deviceID)
	if !ok || instance == nil {
		return pkgError.ErrDeviceNotFound
	}

	client := instance.GetClient()
	if client == nil {
		return pkgError.ErrWaCLI
	}

	_, code, _ := instance.PasskeyState()
	if code == "" {
		return pkgError.DeviceStateError("no pending passkey confirmation for this device")
	}

	if !client.IsConnected() {
		return pkgError.ErrNotConnected
	}

	if err := client.SendPasskeyConfirmation(ctx); err != nil {
		logrus.Errorf("[PASSKEY][%s] failed to send passkey confirmation: %v", deviceID, err)
		return err
	}

	instance.ClearPasskeyState()
	return nil
}

func (service *serviceApp) Logout(ctx context.Context, deviceID string) error {
	if err := validations.ValidateDeviceID(ctx, deviceID); err != nil {
		return err
	}
	if service.deviceManager == nil {
		return fmt.Errorf("device manager not initialized")
	}

	if err := service.deviceManager.LogoutDeviceKeepSlot(ctx, deviceID); err != nil {
		logrus.WithError(err).Warnf("[LOGOUT][%s] logout completed with warnings", deviceID)
		return err
	}

	service.notify.send("DEVICE_LOGGED_OUT", fmt.Sprintf("Device %s logged out (slot kept)", deviceID), deviceID)
	return nil
}

func (service *serviceApp) Reconnect(ctx context.Context, deviceID string) (err error) {
	unlock, err := service.lockLogin(ctx, deviceID)
	if err != nil {
		return err
	}
	defer unlock()

	instance, client, err := service.ensureClient(ctx, deviceID)
	if err != nil {
		return err
	}

	if sender := instance.PairedSender(); sender == nil || sender.GetClient() != client {
		return pkgError.ErrNotLoggedIn
	}

	instance.VoiceCalls(client).Disconnect()
	client.Disconnect()
	err = client.Connect()
	instance.UpdateStateFromClient()
	if err != nil {
		logrus.Errorf("[RECONNECT][%s] Reconnect failed: %v", deviceID, err)
	}
	return err
}

// ConnectIfOffline is Reconnect without dropping the current socket. whatsmeow
// checks for an open one under its own lock, so a connection that came up while
// this call waited for the login lock is kept.
func (service *serviceApp) ConnectIfOffline(ctx context.Context, deviceID string) error {
	unlock, err := service.lockLogin(ctx, deviceID)
	if err != nil {
		return err
	}
	defer unlock()

	instance, client, err := service.ensureClient(ctx, deviceID)
	if err != nil {
		return err
	}
	if sender := instance.PairedSender(); sender == nil || sender.GetClient() != client {
		return pkgError.ErrNotLoggedIn
	}

	err = client.Connect()
	instance.UpdateStateFromClient()
	if errors.Is(err, whatsmeow.ErrAlreadyConnected) {
		return nil
	}
	return err
}

func (service *serviceApp) Status(_ context.Context, deviceID string) (domainApp.StatusResponse, error) {
	if service.deviceManager == nil {
		return domainApp.StatusResponse{}, fmt.Errorf("device manager not initialized")
	}

	instance, ok := service.deviceManager.GetDevice(deviceID)
	if !ok || instance == nil {
		return domainApp.StatusResponse{}, pkgError.ErrDeviceNotFound
	}

	instance.UpdateStateFromClient()
	return instance.ConnectionStatus(), nil
}

// FetchDevices supplies the complete inventory for startup reconnects.
func (service *serviceApp) FetchDevices(_ context.Context) (response []domainApp.DevicesResponse, err error) {
	if service.deviceManager == nil {
		return response, fmt.Errorf("device manager not initialized")
	}
	for _, inst := range service.deviceManager.ListDevices() {
		response = append(response, sessionDevice(inst))
	}
	return response, nil
}

func sessionDevice(inst *whatsapp.DeviceInstance) domainApp.DevicesResponse {
	inst.UpdateStateFromClient()
	jid, phone, name := inst.Identity()
	if name == "" {
		name = phone
	}
	return domainApp.DevicesResponse{Name: name, Device: inst.ID(), JID: jid}
}

func (service *serviceApp) ensureClient(ctx context.Context, deviceID string) (*whatsapp.DeviceInstance, *whatsmeow.Client, error) {
	if deviceID == "" {
		return nil, nil, fmt.Errorf("device id is required")
	}

	if service.deviceManager == nil {
		return nil, nil, fmt.Errorf("device manager not initialized")
	}

	instance, err := service.deviceManager.EnsureClient(ctx, deviceID)
	if err != nil {
		return nil, nil, err
	}

	client := instance.GetClient()
	if client == nil {
		return instance, nil, pkgError.ErrWaCLI
	}

	return instance, client, nil
}

func (service *serviceApp) lockLogin(ctx context.Context, deviceID string) (func(), error) {
	if service.deviceManager == nil {
		return nil, fmt.Errorf("device manager not initialized")
	}
	instance, ok := service.deviceManager.GetDevice(deviceID)
	if !ok {
		return nil, pkgError.ErrDeviceNotFound
	}
	return instance.LockLogin(ctx)
}
