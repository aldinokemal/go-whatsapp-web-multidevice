package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/deviceapi"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/mcp/oauth"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/rest/middleware"
	mcpg "github.com/mark3labs/mcp-go/mcp"
)

// deviceResolver is the subset of *whatsapp.DeviceManager the MCP layer needs.
type deviceResolver interface {
	ResolveDevice(deviceID string) (*whatsapp.DeviceInstance, string, error)
}

var errAccessDenied = errors.New("ACCESS_DENIED")

// Resolve the effective selector only for tools. A Basic or OAuth client's
// default header must not obstruct discovery or an explicit device_id.
func resolveDeviceContext(ctx context.Context, request mcpg.CallToolRequest, resolver deviceResolver) (context.Context, *whatsapp.DeviceInstance, error) {
	inst, _ := whatsapp.DeviceFromContext(ctx)
	id := strings.TrimSpace(request.GetString("device_id", ""))
	if id == "" && inst == nil {
		id = strings.TrimSpace(request.Header.Get(middleware.DeviceIDHeader))
	}
	if id != "" && resolver == nil {
		return ctx, nil, errors.New("device manager not initialized")
	}
	grant, scoped := oauth.MCPGrant(ctx)
	if resolver != nil && (id != "" || inst == nil) {
		var err error
		inst, _, err = resolver.ResolveDevice(id)
		if err != nil && id != "" {
			if scoped && deviceapi.Active(ctx) {
				return ctx, nil, errAccessDenied
			}
			return ctx, nil, err
		}
	}
	if inst == nil {
		return ctx, nil, errors.New("device identification required: set the X-Device-Id header or pass device_id")
	}
	// Recheck even the key-pinned slot in case credentials changed in flight.
	if !deviceapi.AllowsDevice(ctx, inst) {
		return ctx, nil, errAccessDenied
	}
	if scoped && !grant.AllowsDevice(inst.ID()) {
		if deviceapi.Active(ctx) {
			return ctx, nil, errAccessDenied
		}
		return ctx, nil, fmt.Errorf("device %s is not allowed for this OAuth client; re-authorize it with that device", inst.ID())
	}
	return deviceapi.Bind(ctx, inst), inst, nil
}
