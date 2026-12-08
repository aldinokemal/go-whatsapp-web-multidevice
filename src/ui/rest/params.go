package rest

import (
	"net/url"
	"strconv"
	"strings"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/gofiber/fiber/v3"
)

// pathDeviceID returns the :device_id route parameter, path-unescaped so clients
// may safely use encodeURIComponent. Fiber v3 leaves percent-escapes in Params.
func pathDeviceID(c fiber.Ctx) string {
	raw := strings.TrimSpace(c.Params("device_id"))
	if raw == "" {
		return ""
	}
	decoded, err := url.PathUnescape(raw)
	if err != nil {
		return raw
	}
	return decoded
}

func pageRequest(c fiber.Ctx) pagination.Request {
	return pagination.Request{Limit: pageQueryInt(c, "limit"), Offset: pageQueryInt(c, "offset")}
}

// pageQueryInt distinguishes a missing limit (the domain default) from an explicit zero.
func pageQueryInt(c fiber.Ctx, key string) int {
	if !c.Request().URI().QueryArgs().Has(key) {
		return 0
	}
	n, err := strconv.Atoi(c.Query(key))
	if err != nil {
		panic(pkgError.ValidationError(key + ": must be an integer."))
	}
	if key == "limit" && n == 0 {
		panic(pkgError.ValidationError("limit: must be no less than 1."))
	}
	return n
}

func optionalQueryBool(c fiber.Ctx, key string) *bool {
	if !c.Request().URI().QueryArgs().Has(key) {
		return nil
	}
	v, err := strconv.ParseBool(c.Query(key))
	if err != nil {
		panic(pkgError.ValidationError(key + ": must be a boolean."))
	}
	return &v
}
