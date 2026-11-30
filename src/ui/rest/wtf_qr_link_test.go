package rest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	domainApp "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/app"
	domainDevice "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/device"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/rest/middleware"
	"github.com/gofiber/fiber/v3"
)

// WTF: in multi-user mode the usecase names the owner-checked URL of the QR
// image (ImageURL), and qr_link must be that URL: the plain /statics route a
// built link would point at is not mounted there, so it 404ed every time.

type qrLoginAppStub struct {
	appDevicesStub
	resp domainApp.LoginResponse
}

func (s *qrLoginAppStub) Login(context.Context, string) (domainApp.LoginResponse, error) {
	return s.resp, nil
}

type qrLoginDeviceStub struct {
	domainDevice.IDeviceUsecase
	resp domainApp.LoginResponse
}

func (s *qrLoginDeviceStub) LoginDevice(context.Context, string) (domainApp.LoginResponse, error) {
	return s.resp, nil
}

func qrLinkFrom(t *testing.T, app *fiber.App, target string) any {
	t.Helper()
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, target, nil))
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	var parsed struct {
		Results map[string]any `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return parsed.Results["qr_link"]
}

func newQRAppLoginApp(resp domainApp.LoginResponse) *fiber.App {
	app := fiber.New()
	app.Use(middleware.Recovery())
	app.Use(func(c fiber.Ctx) error {
		c.Locals("device", whatsapp.NewDeviceInstance("d_alice", nil, nil))
		return c.Next()
	})
	controller := App{Service: &qrLoginAppStub{resp: resp}}
	app.Get("/app/login", controller.Login)
	return app
}

func newQRDeviceLoginApp(resp domainApp.LoginResponse) *fiber.App {
	app := fiber.New()
	app.Use(middleware.Recovery())
	controller := Device{Service: &qrLoginDeviceStub{resp: resp}}
	app.Get("/devices/:device_id/login", controller.LoginDevice)
	return app
}

const ownerCheckedQR = "https://wtf.example.com/files/d_alice/qrcode/scan-qr-abc.png"

func TestAppLogin_QRLinkIsTheUsecasesURLWhenGiven(t *testing.T) {
	app := newQRAppLoginApp(domainApp.LoginResponse{
		ImagePath: "statics/media/d_alice/qrcode/scan-qr-abc.png",
		ImageURL:  ownerCheckedQR,
	})
	if got := qrLinkFrom(t, app, "http://wtf.example.com/app/login"); got != ownerCheckedQR {
		t.Fatalf("qr_link = %v, want %q", got, ownerCheckedQR)
	}
}

func TestAppLogin_QRLinkStaysStaticWithoutURL(t *testing.T) {
	app := newQRAppLoginApp(domainApp.LoginResponse{ImagePath: "statics/qrcode/scan-qr-abc.png"})
	want := "http://localhost:3000/statics/qrcode/scan-qr-abc.png"
	if got := qrLinkFrom(t, app, "http://localhost:3000/app/login"); got != want {
		t.Fatalf("qr_link = %v, want %q", got, want)
	}
}

func TestLoginDevice_QRLinkIsTheUsecasesURLWhenGiven(t *testing.T) {
	app := newQRDeviceLoginApp(domainApp.LoginResponse{
		ImagePath: "statics/media/d_alice/qrcode/scan-qr-abc.png",
		ImageURL:  ownerCheckedQR,
	})
	if got := qrLinkFrom(t, app, "http://wtf.example.com/devices/d_alice/login"); got != ownerCheckedQR {
		t.Fatalf("qr_link = %v, want %q", got, ownerCheckedQR)
	}
}
