package rest

import (
	"fmt"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainApp "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/app"
	"github.com/gofiber/fiber/v3"
)

// qrLink is the qr_link a login reply carries. WTF: in multi-user mode the
// usecase names the owner-checked /files URL of the image (fetched with the
// same session cookie or API key as any other API call), because the plain
// /statics route upstream links to is not mounted there. Upstream it is
// still the /statics link built from the request's own scheme and host.
func qrLink(c fiber.Ctx, response domainApp.LoginResponse) string {
	if response.ImageURL != "" {
		return response.ImageURL
	}
	return fmt.Sprintf("%s://%s%s/%s", c.Scheme(), c.Host(), config.AppBasePath, response.ImagePath)
}
