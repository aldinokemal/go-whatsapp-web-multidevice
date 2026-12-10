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

// pageRequest reads limit/offset for lists that return everything when limit is omitted or 0.
func pageRequest(c fiber.Ctx) pagination.Request {
	return pagination.Request{Limit: queryInt(c, "limit"), Offset: queryInt(c, "offset")}
}

func queryInt(c fiber.Ctx, key string) int {
	if !c.Request().URI().QueryArgs().Has(key) {
		return 0
	}
	n, err := strconv.Atoi(c.Query(key))
	if err != nil {
		panic(pkgError.ValidationError(key + ": must be an integer."))
	}
	return n
}

// pageQueryInt preserves zero as the domain default only when a page size is omitted.
func pageQueryInt(c fiber.Ctx, key string) int {
	n := queryInt(c, key)
	if (key == "limit" || key == "count") && n == 0 && c.Request().URI().QueryArgs().Has(key) {
		panic(pkgError.ValidationError(key + ": must be no less than 1."))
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
