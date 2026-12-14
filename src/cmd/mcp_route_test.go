package cmd

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainMessage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/message"
	domainSend "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	uimcp "github.com/aldinokemal/go-whatsapp-web-multidevice/ui/mcp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/rest/middleware"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/validations"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func mcpRPC(t *testing.T, app *fiber.App, body string, auth bool) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	return mcpRPCOnDevice(t, app, body, auth, "")
}

func mcpRPCOnDevice(t *testing.T, app *fiber.App, body string, auth bool, device string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := httptest.NewRequest("POST", "/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("X-Device-Id", device)
	if auth {
		req.SetBasicAuth("user", "secret")
	}
	// Multipart fixtures spill to disk and can exceed Fiber's 1s default under -race.
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 10 * time.Second, FailOnTimeout: true})
	require.NoError(t, err)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	rec.Code = resp.StatusCode

	var decoded map[string]any
	if len(raw) > 0 && resp.StatusCode == 200 {
		// streamable HTTP may answer as JSON or as a single SSE event
		payload := string(raw)
		if strings.HasPrefix(payload, "event:") || strings.HasPrefix(payload, "data:") {
			for _, line := range strings.Split(payload, "\n") {
				if strings.HasPrefix(line, "data:") {
					payload = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
					break
				}
			}
		}
		require.NoError(t, json.Unmarshal([]byte(payload), &decoded), "body: %s", string(raw))
	}
	return rec, decoded
}

const initializeRPC = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"test","version":"0"}}}`
const toolsListRPC = `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`

func newMcpTestApp(withAuth bool) *fiber.App {
	app := fiber.New()
	if withAuth {
		app.Use(newBasicAuthMiddleware(map[string]string{"user": "secret"}))
	}
	// nil DeviceManager: tools/list never touches devices, and the context
	// func guards nil. Empty deps: tools/list never calls usecases.
	uimcp.Register(app, nil, uimcp.Deps{})
	return app
}

func TestMcpEndpointListsEightTools(t *testing.T) {
	app := newMcpTestApp(false)

	rec, initRes := mcpRPC(t, app, initializeRPC, false)
	require.Equal(t, 200, rec.Code)
	require.NotNil(t, initRes["result"])

	rec, listRes := mcpRPC(t, app, toolsListRPC, false)
	require.Equal(t, 200, rec.Code)
	result, ok := listRes["result"].(map[string]any)
	require.True(t, ok, "tools/list result: %v", listRes)
	tools, ok := result["tools"].([]any)
	require.True(t, ok)
	require.Len(t, tools, 8)

	names := map[string]bool{}
	for _, tl := range tools {
		names[tl.(map[string]any)["name"].(string)] = true
	}
	for _, want := range []string{"whatsapp_send", "whatsapp_schedule", "whatsapp_message", "whatsapp_chat", "whatsapp_group", "whatsapp_app", "whatsapp_newsletter", "whatsapp_user"} {
		assert.True(t, names[want], "missing tool %s", want)
	}
}

func TestMcpEndpointRequiresBasicAuth(t *testing.T) {
	app := newMcpTestApp(true)

	rec, _ := mcpRPC(t, app, toolsListRPC, false)
	assert.Equal(t, 401, rec.Code)

	rec, _ = mcpRPC(t, app, initializeRPC, true)
	assert.Equal(t, 200, rec.Code)
}

// Match buildApp's route order. The SSE probe must return 405 before
// DeviceMiddleware can require a device or app.Test times out.
func TestMcpEndpointGetDoesNotHang(t *testing.T) {
	dm := whatsapp.NewDeviceManager(nil, nil, nil)
	app := fiber.New()
	apiGroup := app.Group("")
	uimcp.Register(apiGroup, dm, uimcp.Deps{})
	apiGroup.Group("", middleware.DeviceMiddleware(dm))

	req := httptest.NewRequest("GET", "/mcp", nil)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, fiber.StatusMethodNotAllowed, resp.StatusCode)
}

// TestMcpToolCallRejectsInvalidArgumentsViaSchema guards I1: with
// WithInputSchemaValidation enabled, a call missing a conditionally-required
// field (here: type=text without message) must be rejected by mcp-go's
// validator before the handler runs. The test app wires uimcp.Deps{} with a
// nil DeviceManager and nil usecases, so the handler itself would fail on
// device resolution first ("device identification required...") rather than
// panic — that generic tool error would make an isError:true assertion pass
// whether or not validation ran. So this test asserts on the actual
// validator error text ("input schema validation failed"), which can only
// appear if WithInputSchemaValidation rejected the call before the handler
// (and its device check) ever ran; the test must fail if validation is
// disabled again.
func TestMcpToolCallRejectsInvalidArgumentsViaSchema(t *testing.T) {
	app := newMcpTestApp(false)

	const callRPC = `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"whatsapp_send","arguments":{"type":"text","phone":"628"}}}`
	rec, res := mcpRPC(t, app, callRPC, false)
	require.Equal(t, 200, rec.Code)

	result, ok := res["result"].(map[string]any)
	require.True(t, ok, "tools/call response missing result: %v", res)
	require.Equal(t, true, result["isError"], "expected schema validation failure to surface as isError:true, got: %v", res)

	content, ok := result["content"].([]any)
	require.True(t, ok && len(content) > 0, "tools/call error result missing content: %v", res)
	text, _ := content[0].(map[string]any)["text"].(string)
	assert.Contains(t, text, "input schema validation failed",
		"expected mcp-go's validator to reject the missing 'message' field before the handler ran, got: %q", text)
	assert.Contains(t, text, "message", "expected the validator error to name the missing field, got: %q", text)
}

// TestMcpChatSchemaDeclaresLimitBounds guards #893: the whatsapp_chat limit
// cap enforced by ValidateListChats/ValidateGetChatMessages (1..100) must be
// published in the tools/list input schema, so clients can see it before
// they call.
func TestMcpChatSchemaDeclaresLimitBounds(t *testing.T) {
	app := newMcpTestApp(false)

	rec, listRes := mcpRPC(t, app, toolsListRPC, false)
	require.Equal(t, 200, rec.Code)
	result, ok := listRes["result"].(map[string]any)
	require.True(t, ok, "tools/list result: %v", listRes)
	tools, ok := result["tools"].([]any)
	require.True(t, ok)

	var chatTool map[string]any
	for _, tl := range tools {
		if m := tl.(map[string]any); m["name"] == "whatsapp_chat" {
			chatTool = m
		}
	}
	require.NotNil(t, chatTool, "whatsapp_chat missing from tools/list")

	schema, ok := chatTool["inputSchema"].(map[string]any)
	require.True(t, ok, "whatsapp_chat inputSchema: %v", chatTool)
	props, ok := schema["properties"].(map[string]any)
	require.True(t, ok)
	limit, ok := props["limit"].(map[string]any)
	require.True(t, ok)
	// 0 is valid for list_contacts (all rows); list_chats/get_messages raise it to 1 in allOf.
	assert.EqualValues(t, 0, limit["minimum"])
	assert.EqualValues(t, 100, limit["maximum"])
	offset, ok := props["offset"].(map[string]any)
	require.True(t, ok)
	assert.EqualValues(t, 0, offset["minimum"])
}

// TestMcpChatToolCallRejectsLimitOverMaximum guards #893: a limit above the
// cap is rejected by mcp-go's schema validator before the handler runs (see
// TestMcpToolCallRejectsInvalidArgumentsViaSchema for why the validator text
// is what proves that).
func TestMcpChatToolCallRejectsLimitOverMaximum(t *testing.T) {
	app := newMcpTestApp(false)

	const callRPC = `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"whatsapp_chat","arguments":{"action":"list_chats","limit":101}}}`
	rec, res := mcpRPC(t, app, callRPC, false)
	require.Equal(t, 200, rec.Code)

	result, ok := res["result"].(map[string]any)
	require.True(t, ok, "tools/call response missing result: %v", res)
	require.Equal(t, true, result["isError"], "expected schema validation failure to surface as isError:true, got: %v", res)

	content, ok := result["content"].([]any)
	require.True(t, ok && len(content) > 0, "tools/call error result missing content: %v", res)
	text, _ := content[0].(map[string]any)["text"].(string)
	assert.Contains(t, text, "input schema validation failed",
		"expected mcp-go's validator to reject limit 101 before the handler ran, got: %q", text)
	assert.Contains(t, text, "limit", "expected the validator error to name the limit field, got: %q", text)
}

type documentSendProbe struct {
	domainSend.ISendUsecase
	key      string
	device   *whatsapp.DeviceInstance
	request  domainSend.FileRequest
	contents []byte
}

func (p *documentSendProbe) SendFile(ctx context.Context, req domainSend.FileRequest) (domainSend.GenericResponse, error) {
	if err := validations.ValidateSendFile(ctx, req); err != nil {
		return domainSend.GenericResponse{}, err
	}
	p.device, _ = whatsapp.DeviceFromContext(ctx)
	p.key = whatsapp.IdempotencyKeyFromContext(ctx)
	p.request = req
	if req.File != nil {
		file, err := req.File.Open()
		if err != nil {
			return domainSend.GenericResponse{}, err
		}
		defer file.Close()
		p.contents, err = io.ReadAll(file)
		if err != nil {
			return domainSend.GenericResponse{}, err
		}
	}
	return domainSend.GenericResponse{MessageID: "fixture"}, nil
}

func TestMcpOAuthSendGuardsAndIdempotencyKey(t *testing.T) {
	dm := whatsapp.NewDeviceManager(nil, nil, nil)
	dm.AddDevice(whatsapp.NewDeviceInstance("office", nil, nil))
	app := fiber.New()
	useMcpOAuthMiddleware(app, newBasicAuthMiddleware(map[string]string{"user": "secret"}))
	probe := &documentSendProbe{}
	uimcp.Register(app, dm, uimcp.Deps{Send: probe})
	for _, tc := range []struct {
		origin, key string
		status      int
	}{
		{"https://other.example", "blocked", fiber.StatusForbidden},
		{"", strings.Repeat("a", 256), fiber.StatusBadRequest},
		{"", "order-42", fiber.StatusOK},
		{"", "", fiber.StatusOK},
	} {
		const rpc = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"whatsapp_send","arguments":{"type":"document","phone":"628","device_id":"office","file_url":"https://example.org/report.pdf"}}}`
		req := httptest.NewRequest("POST", "/mcp", strings.NewReader(rpc))
		req.SetBasicAuth("user", "secret")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Origin", tc.origin)
		req.Header.Set("Idempotency-Key", tc.key)
		resp, err := app.Test(req)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		require.Equal(t, tc.status, resp.StatusCode)
		if tc.status == fiber.StatusOK {
			require.Equal(t, tc.key, probe.key)
		} else {
			require.Nil(t, probe.device)
		}
	}
}

func TestMcpDocumentUpload(t *testing.T) {
	headerDevice := whatsapp.NewDeviceInstance("office", nil, nil)
	override := whatsapp.NewDeviceInstance("sales", nil, nil)
	dm := whatsapp.NewDeviceManager(nil, nil, nil)
	dm.AddDevice(headerDevice)
	dm.AddDevice(override)
	app := fiber.New(fiber.Config{BodyLimit: int(config.WhatsappSettingMaxVideoSize)})
	app.Use(newBasicAuthMiddleware(map[string]string{"user": "secret"}))
	probe := &documentSendProbe{}
	uimcp.Register(app, dm, uimcp.Deps{Send: probe})

	const document = "%PDF-1.4\nfixture"
	const publicURL = "https://example.org/report.pdf"
	args := map[string]string{
		"type": "document", "phone": "12025550123", "filename": `C:\Documents\report.txt`,
		"content_base64": base64.StdEncoding.EncodeToString([]byte(document)), "mime_type": "application/pdf",
	}
	call := func(auth bool) (int, map[string]any) {
		t.Helper()
		encoded, err := json.Marshal(args)
		require.NoError(t, err)
		rpc := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"whatsapp_send","arguments":` + string(encoded) + `}}`
		resp, result := mcpRPCOnDevice(t, app, rpc, auth, "office")
		return resp.Code, result
	}

	status, _ := call(false)
	require.Equal(t, fiber.StatusUnauthorized, status)
	require.Nil(t, probe.device)
	status, result := call(true)
	require.Equal(t, fiber.StatusOK, status)
	require.Contains(t, result["result"], "content")
	require.Same(t, headerDevice, probe.device)
	require.Equal(t, []byte(document), probe.contents)
	require.Equal(t, "application/pdf", probe.request.MIMEType)
	require.Equal(t, "report.txt", probe.request.File.Filename)
	require.Nil(t, probe.request.FileURL)

	args["device_id"] = "sales"
	// The multipart parser spills this fixture to disk. It is readable by the
	// usecase during dispatch and the handler removes it after the call.
	large := bytes.Repeat([]byte("document fixture\n"), 1<<17)
	args["content_base64"] = base64.StdEncoding.EncodeToString(large)
	status, _ = call(true)
	require.Equal(t, fiber.StatusOK, status)
	require.Same(t, override, probe.device)
	require.True(t, bytes.Equal(large, probe.contents))
	_, err := probe.request.File.Open()
	require.ErrorIs(t, err, os.ErrNotExist)

	delete(args, "content_base64")
	args["file_url"] = publicURL
	call(true)
	require.Nil(t, probe.request.File)
	require.NotNil(t, probe.request.FileURL)
	require.Equal(t, publicURL, *probe.request.FileURL)
	require.Empty(t, probe.request.MIMEType)

	delete(args, "file_url")
	// 3 MiB of raw data already occupies the 4 MiB MCP body budget before JSON.
	args["content_base64"] = strings.Repeat("A", 4<<20)
	status, _ = call(true)
	require.Equal(t, fiber.StatusRequestEntityTooLarge, status)
}

type inlineDownloadProbe struct {
	domainMessage.IMessageUsecase
	request *domainMessage.DownloadMediaRequest
	device  *whatsapp.DeviceInstance
}

func (p *inlineDownloadProbe) DownloadMedia(ctx context.Context, request domainMessage.DownloadMediaRequest) (domainMessage.DownloadMediaResponse, error) {
	p.request = &request
	p.device, _ = whatsapp.DeviceFromContext(ctx)
	return domainMessage.DownloadMediaResponse{}, errors.New("download reached")
}

func TestInlineMediaRequiresVerifiedMCPRequest(t *testing.T) {
	old := config.AppBasicAuthCredential
	config.AppBasicAuthCredential = []string{"user:secret", "disabled:"}
	t.Cleanup(func() { config.AppBasicAuthCredential = old })
	dm := whatsapp.NewDeviceManager(nil, nil, nil)
	device := whatsapp.NewDeviceInstance("fixture", nil, nil)
	dm.AddDevice(device)
	const call = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"whatsapp_message","arguments":{"action":"download_media","device_id":"fixture","phone":"628","message_id":"M1","return":"content"}}}`
	for _, tc := range []struct {
		name            string
		protected       bool
		user, password  string
		reachesDownload bool
	}{
		{"anonymous route", false, "user", "secret", false},
		{"verified account", true, "user", "secret", true},
		{"empty password", true, "disabled", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := fiber.New()
			if tc.protected {
				app.Use(newBasicAuthMiddleware(map[string]string{"user": "secret", "disabled": ""}))
			}
			probe := &inlineDownloadProbe{}
			uimcp.Register(app, dm, uimcp.Deps{Message: probe})
			req := httptest.NewRequest("POST", "/mcp", strings.NewReader(call))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json, text/event-stream")
			req.SetBasicAuth(tc.user, tc.password)
			resp, err := app.Test(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, 200, resp.StatusCode)
			if tc.reachesDownload {
				require.Equal(t, &domainMessage.DownloadMediaRequest{MessageID: "M1", Phone: "628@s.whatsapp.net", Inline: true}, probe.request)
				require.Same(t, device, probe.device)
			} else {
				require.Nil(t, probe.request)
				body, err := io.ReadAll(resp.Body)
				require.NoError(t, err)
				require.Contains(t, string(body), "requires MCP authentication")
			}
		})
	}
}
