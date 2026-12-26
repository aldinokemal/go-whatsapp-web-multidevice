package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/deviceapi"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/mcp/oauth"
	mcpg "github.com/mark3labs/mcp-go/mcp"
)

// deviceResolver is the subset of *whatsapp.DeviceManager the MCP layer needs.
type deviceResolver interface {
	ResolveDevice(deviceID string) (*whatsapp.DeviceInstance, string, error)
}

// resolveDeviceContext returns a context carrying the device a tool call acts
// on. Priority: explicit device_id argument > device injected by the HTTP
// layer from the X-Device-Id header (see route.go) > error. Mirrors REST's
// DeviceMiddleware semantics for MCP handlers.
func resolveDeviceContext(ctx context.Context, request mcpg.CallToolRequest, resolver deviceResolver) (context.Context, *whatsapp.DeviceInstance, error) {
	ctx, inst, err := resolveRequestedDevice(ctx, request, resolver)
	if err != nil {
		return ctx, nil, err
	}
	// Recheck even the HTTP-selected slot. A key may have been issued or
	// rotated since authentication, including for a legacy wildcard token.
	if deviceapi.Check(ctx, inst) != nil {
		return ctx, nil, denyAccess(ctx)
	}
	if grant, ok := oauth.MCPGrant(ctx); ok && !grant.AllowsDevice(inst.ID()) {
		if deviceapi.Active(ctx) {
			return ctx, nil, denyAccess(ctx)
		}
		return ctx, nil, fmt.Errorf("device %s is not allowed for this OAuth client; re-authorize it with that device", inst.ID())
	}
	return deviceapi.Bind(ctx, inst), inst, nil
}

func resolveRequestedDevice(ctx context.Context, request mcpg.CallToolRequest, resolver deviceResolver) (context.Context, *whatsapp.DeviceInstance, error) {
	if deviceID := strings.TrimSpace(request.GetString("device_id", "")); deviceID != "" {
		if resolver == nil {
			return ctx, nil, errors.New("device manager not initialized")
		}
		inst, _, err := resolver.ResolveDevice(deviceID)
		if err != nil {
			if deviceapi.Active(ctx) {
				return ctx, nil, denyAccess(ctx)
			}
			return ctx, nil, err
		}
		return ctx, inst, nil
	}
	if inst, ok := whatsapp.DeviceFromContext(ctx); ok && inst != nil {
		return ctx, inst, nil
	}
	return ctx, nil, errors.New("device identification required: set the X-Device-Id header or pass device_id")
}
