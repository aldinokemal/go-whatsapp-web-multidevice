package rest

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	domainDevice "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/device"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/rest/middleware"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/validations"
	"github.com/gofiber/fiber/v3"
)

// proxyStubUsecase records the proxy it is given and shows it masked, as the
// device manager does.
type proxyStubUsecase struct {
	domainDevice.IDeviceUsecase
	calls  int
	stored string
}

func (s *proxyStubUsecase) SetDeviceProxy(_ context.Context, _ string, proxyURL string) error {
	s.calls++
	if err := validations.ValidateDeviceProxy(context.Background(), proxyURL); err != nil {
		return err
	}
	s.stored = proxyURL
	return nil
}

func (s *proxyStubUsecase) GetDeviceProxy(_ context.Context, _ string) (string, error) {
	return strings.Replace(s.stored, "slot-a:s3cret@", "***@", 1), nil
}

func patchDeviceProxy(t *testing.T, stub *proxyStubUsecase, body string) (int, string) {
	t.Helper()
	app := fiber.New()
	app.Use(middleware.Recovery())
	controller := Device{Service: stub}
	app.Patch("/devices/:device_id/proxy", controller.UpdateDeviceProxy)

	req := httptest.NewRequest(http.MethodPatch, "/devices/slot-a/proxy", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

func TestUpdateDeviceProxy_StoresTheURLAndNeverEchoesItsCredentials(t *testing.T) {
	stub := &proxyStubUsecase{}
	status, body := patchDeviceProxy(t, stub, `{"proxy_url":"socks5://slot-a:s3cret@relay.internal:1080"}`)

	if status != http.StatusOK {
		t.Fatalf("status = %d, body = %s", status, body)
	}
	if stub.stored != "socks5://slot-a:s3cret@relay.internal:1080" {
		t.Fatalf("stored = %q", stub.stored)
	}
	if strings.Contains(body, "s3cret") || !strings.Contains(body, "socks5://***@relay.internal:1080") {
		t.Fatalf("response must show the proxy masked, got %s", body)
	}
}

func TestUpdateDeviceProxy_EmptyStringClears(t *testing.T) {
	stub := &proxyStubUsecase{stored: "socks5://relay.internal:1080"}
	status, body := patchDeviceProxy(t, stub, `{"proxy_url":""}`)

	if status != http.StatusOK || stub.calls != 1 || stub.stored != "" {
		t.Fatalf("status = %d, calls = %d, stored = %q, body = %s", status, stub.calls, stub.stored, body)
	}
}

func TestUpdateDeviceProxy_RequiresProxyURL(t *testing.T) {
	stub := &proxyStubUsecase{}
	status, body := patchDeviceProxy(t, stub, `{}`)

	if status != http.StatusBadRequest || stub.calls != 0 {
		t.Fatalf("status = %d, calls = %d, body = %s", status, stub.calls, body)
	}
}

func TestUpdateDeviceProxy_InvalidURLIsABadRequest(t *testing.T) {
	stub := &proxyStubUsecase{}
	status, body := patchDeviceProxy(t, stub, `{"proxy_url":"ftp://relay.internal:21"}`)

	if status != http.StatusBadRequest || !strings.Contains(body, "VALIDATION_ERROR") {
		t.Fatalf("status = %d, body = %s", status, body)
	}
}

func TestUpdateDeviceProxy_RejectsATokenOutsideTheCredentialsWithoutEchoingIt(t *testing.T) {
	stub := &proxyStubUsecase{}
	status, body := patchDeviceProxy(t, stub, `{"proxy_url":"socks5://relay.internal:1080/?token=DUMMY_TOKEN"}`)

	if status != http.StatusBadRequest || stub.stored != "" || strings.Contains(body, "DUMMY_TOKEN") {
		t.Fatalf("status = %d, stored = %q, body = %s", status, stub.stored, body)
	}
}
