package usecase

import (
	"context"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	domainDevice "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/device"
)

func TestDeviceServiceInterface(t *testing.T) {
	var _ domainDevice.IDeviceUsecase = (*serviceDevice)(nil)
}

func TestPatchDeviceWebhookConfig_InvalidManager(t *testing.T) {
	svc := &serviceDevice{manager: nil}
	_, err := svc.PatchDeviceWebhookConfig(context.Background(), "test-device", chatstorage.DeviceWebhookPatch{})
	if err == nil {
		t.Fatal("expected error when manager is nil")
	}
	if err.Error() != "device manager not initialized" {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestGetDeviceWebhookConfig_InvalidManager(t *testing.T) {
	svc := &serviceDevice{manager: nil}
	_, err := svc.GetDeviceWebhookConfig(context.Background(), "test-device")
	if err == nil {
		t.Fatal("expected error when manager is nil")
	}
	if err.Error() != "device manager not initialized" {
		t.Fatalf("unexpected error: %v", err)
	}
}
