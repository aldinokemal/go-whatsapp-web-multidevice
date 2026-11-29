package usecase

import (
	"context"
	"errors"
	"testing"

	domainDevice "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/device"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
)

func TestDeviceServiceInterface(t *testing.T) {
	var _ domainDevice.IDeviceUsecase = (*serviceDevice)(nil)
}

func TestSetDeviceWebhook_InvalidManager(t *testing.T) {
	svc := &serviceDevice{manager: nil}
	err := svc.SetDeviceWebhook(context.Background(), "test-device", "https://example.com/webhook")
	if err == nil {
		t.Fatal("expected error when manager is nil")
	}
	if err.Error() != "device manager not initialized" {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestGetDeviceWebhook_InvalidManager(t *testing.T) {
	svc := &serviceDevice{manager: nil}
	_, err := svc.GetDeviceWebhook(context.Background(), "test-device")
	if err == nil {
		t.Fatal("expected error when manager is nil")
	}
	if err.Error() != "device manager not initialized" {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestSetDeviceProxy_ValidatesBeforeTouchingTheManager(t *testing.T) {
	svc := &serviceDevice{manager: nil}
	err := svc.SetDeviceProxy(context.Background(), "test-device", "ftp://user:s3cret@relay.internal:21")
	var validation pkgError.ValidationError
	if !errors.As(err, &validation) {
		t.Fatalf("expected a validation error, got %v", err)
	}
}

func TestGetDeviceProxy_ValidatesTheDeviceIDBeforeTouchingTheManager(t *testing.T) {
	svc := &serviceDevice{manager: nil}
	_, err := svc.GetDeviceProxy(context.Background(), "  ")
	var validation pkgError.ValidationError
	if !errors.As(err, &validation) {
		t.Fatalf("expected a validation error, got %v", err)
	}
}
