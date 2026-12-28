package cmd

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/usecase"
	"github.com/stretchr/testify/require"
)

func TestVoiceRoutes(t *testing.T) {
	enabled, ui, auth := config.WhatsappVoIPEnabled, config.AppUIEnabled, config.AppBasicAuthCredential
	mcp, oauth, uri := config.McpEnabled, config.McpOAuthEnabled, config.McpOAuthDBURI
	t.Cleanup(func() {
		config.WhatsappVoIPEnabled, config.AppUIEnabled, config.AppBasicAuthCredential = enabled, ui, auth
		config.McpEnabled, config.McpOAuthEnabled, config.McpOAuthDBURI = mcp, oauth, uri
	})
	config.AppUIEnabled, config.AppBasicAuthCredential = false, []string{"operator:fixture"}
	config.McpEnabled, config.McpOAuthEnabled, config.McpOAuthDBURI = false, false, "file:"+filepath.Join(t.TempDir(), "oauth.db")
	dm := whatsapp.NewDeviceManager(nil, nil, nil)
	for _, name := range []string{"sales", "desk"} {
		dm.AddDevice(whatsapp.NewDeviceInstance(name, nil, nil))
	}
	for _, on := range []bool{false, true} {
		config.WhatsappVoIPEnabled = on
		app, err := buildApp(t.Context(), services{dm: dm, Call: usecase.NewCallService(nil)})
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
		info := httptest.NewRequest("GET", "/app/info", nil)
		info.SetBasicAuth("operator", "fixture")
		res, err := app.Test(info)
		require.NoError(t, err)
		var data struct{ Results map[string]any }
		require.NoError(t, json.NewDecoder(res.Body).Decode(&data))
		res.Body.Close()
		require.Equal(t, on, data.Results["voip"].(map[string]any)["enabled"])
		require.Equal(t, false, data.Results["voice_calls"])
		require.Equal(t, false, data.Results["video_calls"])
		require.Equal(t, false, data.Results["call_media"])
		check := func(action, body, slot string, auth bool, want int) {
			t.Helper()
			method := "POST"
			if action == "status" || action == "logs" || action == "audio" || action == "video" || action == "recording" {
				method = "GET"
			}
			req := httptest.NewRequest(method, "/call/"+action, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Device-Id", slot)
			if auth {
				req.SetBasicAuth("operator", "fixture")
			}
			resp, err := app.Test(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, want, resp.StatusCode, "voip=%t action=%s", on, action)
		}
		check("reject", "{}", "sales", true, 400)
		check("logs", "", "", true, 400)
		if on {
			check("media", "{}", "sales", false, 401)
			check("recording", "", "sales", false, 401)
			check("recording", "", "sales", true, 400)
			check("media", `{"call_id":"abc","action":"start_recording"}`, "sales", true, 400)
			check("media", `{"call_id":"abc","action":"start_recording","consent":true}`, "sales", true, 409)
			check("media", `{"call_id":"abc","action":"play"}`, "sales", true, 400)
			check("start", `{"target":"15550000001","media_control":true,"test_tone":true}`, "sales", true, 400)
			check("video", "", "sales", false, 401)
			check("video", "", "sales", true, 426)
			check("video", "", "", true, 400)
			check("start", `{"target":"15550000001","video":true}`, "sales", true, 400)
			check("answer", `{"call_id":"one","video":true}`, "sales", true, 400)
			check("audio", "", "sales", false, 401)
			check("audio", "", "sales", true, 426)
			check("start", `{"target":"15550000001","browser_audio":true,"test_tone":true}`, "sales", true, 400)
			check("answer", `{"call_id":"abc","browser_audio":true,"test_tone":true}`, "sales", true, 400)
		} else {
			check("media", "{}", "sales", true, 404)
			check("recording", "", "sales", true, 404)
			check("audio", "", "sales", true, 404)
			check("video", "", "sales", true, 404)
		}
		for _, action := range []string{"start", "answer", "hangup", "status"} {
			if !on {
				check(action, "{}", "sales", true, 404)
				continue
			}
			check(action, "{}", "sales", false, 401)
			check(action, "{}", "", true, 400)
			check(action, "{}", "other", true, 404)
			if action != "status" {
				check(action, "{}", "sales", true, 400)
			}
			check(action, `{"target":"+15550000001","call_id":"cid"}`, "sales", true, 409)
		}
	}
}
