package validations

import (
	"context"
	"strings"

	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
)

// ValidateDeviceID checks management routes that can run without a paired client.
func ValidateDeviceID(_ context.Context, deviceID string) error {
	if strings.TrimSpace(deviceID) == "" {
		return pkgError.ValidationError("device_id is required")
	}
	return nil
}
