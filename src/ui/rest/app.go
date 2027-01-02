package rest

import (
	"strings"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/voip"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/metrics"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/sysmetrics"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/gofiber/fiber/v3"
)

// InitRestAppInfo registers /app/info outside the device-scoped group so
// standalone UIs can read server metadata before any device exists.
func InitRestAppInfo(app fiber.Router, dm *whatsapp.DeviceManager, deviceAPIKeys bool) {
	app.Get("/app/info", func(c fiber.Ctx) error { return appInfo(c, deviceAPIKeys) })
	app.Get("/app/metrics", func(c fiber.Ctx) error { return appMetrics(c, dm) })
	app.Get("/metrics", func(c fiber.Ctx) error { return prometheusMetrics(c, dm) })
}

// prometheusMetrics serves the instance and per-device state in the Prometheus
// text format, for scraping with the same Basic Auth as the rest of the API.
func prometheusMetrics(c fiber.Ctx, dm *whatsapp.DeviceManager) error {
	gauges := []metrics.Gauge{{Name: "gowa_info", Help: "GOWA version.", Labels: []string{"version", config.AppVersion}, Value: 1}}
	if dm != nil {
		for _, device := range dm.ListDevices() {
			labels := []string{"device_id", device.ID()}
			gauges = append(gauges,
				metrics.Gauge{Name: "gowa_device_logged_in", Help: "1 when the device is paired with WhatsApp.", Labels: labels, Value: boolGauge(device.IsLoggedIn())},
				metrics.Gauge{Name: "gowa_device_connected", Help: "1 when the device's WhatsApp connection is open.", Labels: labels, Value: boolGauge(device.IsConnected())},
			)
		}
	}
	// Same folders as /app/metrics: the folder walk is cached for both.
	snapshot := sysmetrics.Collect(metricsFolders(), config.PathStorages)
	for label, folder := range snapshot.Folders {
		gauges = append(gauges, metrics.Gauge{Name: "gowa_folder_bytes", Help: "Disk used by a GOWA data folder.", Labels: []string{"folder", label}, Value: float64(folder.Bytes)})
	}
	gauges = append(gauges,
		metrics.Gauge{Name: "process_start_time_seconds", Help: "Start time of the GOWA process since the Unix epoch.", Value: float64(snapshot.StartedAt.Unix())},
		metrics.Gauge{Name: "go_goroutines", Help: "Goroutines that currently exist.", Value: float64(snapshot.Memory.Goroutines)},
	)
	if snapshot.Memory.ProcessRSSBytes != nil {
		gauges = append(gauges, metrics.Gauge{Name: "process_resident_memory_bytes", Help: "Resident memory of the GOWA process.", Value: float64(*snapshot.Memory.ProcessRSSBytes)})
	}
	if snapshot.Filesystem.FreeBytes != nil {
		gauges = append(gauges, metrics.Gauge{Name: "gowa_storage_free_bytes", Help: "Free space on the storages volume.", Value: float64(*snapshot.Filesystem.FreeBytes)})
	}

	var body strings.Builder
	metrics.Write(&body, gauges)
	c.Set(fiber.HeaderContentType, "text/plain; version=0.0.4; charset=utf-8")
	return c.SendString(body.String())
}

func metricsFolders() map[string]string {
	return map[string]string{"media": config.PathMedia, "storages": config.PathStorages}
}

func boolGauge(v bool) float64 {
	if v {
		return 1
	}
	return 0
}

// appMetrics reports the health of the instance itself — memory of the process and of
// its container, disk used by media and storages, free space on the volume, and how
// many devices are registered, logged in and connected — so a panel can show whether
// the server needs attention before a phone stops receiving messages.
func appMetrics(c fiber.Ctx, dm *whatsapp.DeviceManager) error {
	snapshot := sysmetrics.Collect(metricsFolders(), config.PathStorages)

	devices := map[string]int{"total": 0, "logged_in": 0, "connected": 0}
	if dm != nil {
		for _, device := range dm.ListDevices() {
			devices["total"]++
			if device.IsLoggedIn() {
				devices["logged_in"]++
			}
			if device.IsConnected() {
				devices["connected"]++
			}
		}
	}

	sessionStore := "sqlite"
	if whatsapp.IsPostgresURI(config.DBURI) {
		sessionStore = "postgres"
	}

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Fetch app metrics success",
		Results: map[string]any{
			"version":       config.AppVersion,
			"session_store": sessionStore,
			"devices":       devices,
			"system":        snapshot,
		},
	})
}

func appInfo(c fiber.Ctx, deviceAPIKeys bool) error {
	voice := voip.Status(config.WhatsappVoIPEnabled)
	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Fetch app info success",
		Results: map[string]any{
			"version":                     config.AppVersion,
			"os":                          config.AppOs,
			"base_path":                   config.AppBasePath,
			"statics_require_auth":        config.AppStaticsRequireAuth,
			"max_file_size":               config.WhatsappSettingMaxFileSize,
			"max_video_size":              config.WhatsappSettingMaxVideoSize,
			"max_image_size":              config.WhatsappSettingMaxImageSize,
			"chatwoot_enabled":            config.ChatwootEnabled,
			"chatwoot_device_auto_create": canProvisionDeviceInboxes(), // device configs can use auto_create in place of inbox_id
			"scheduled_sends":             true,
			"blast_sends":                 true,
			"remove_avatar":               true,
			"newsletter_management":       true,
			"profile_about":               true,
			"group_membership_settings":   true,
			"poll_vote":                   true,
			"chat_mute":                   true,
			"delete_chat":                 true,
			"status_styling":              true,
			"custom_link_preview":         true,
			"device_proxy":                true,
			"device_api_keys":             deviceAPIKeys, // complete Basic Auth and protected statics
			"webhook_headers":             true,
			"login_code_body":             true,
			"labels":                      true,
			"privacy_update":              true,
			"video_note":                  true,
			"group_status":                true,
			"ws_events":                   true,
			"voip":                        voice,
			"voice_calls":                 voice.Available,
			"video_calls":                 voice.VideoAvailable(),
			"call_media":                  voice.Available,
		},
	})
}
