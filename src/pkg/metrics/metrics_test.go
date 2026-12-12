package metrics

import (
	"strings"
	"testing"
)

func TestWriteRendersGaugesAndCounters(t *testing.T) {
	Inc(MessagesSent, "device_id", `dev"1`)
	Inc(MessagesSent, "device_id", `dev"1`)

	var out strings.Builder
	Write(&out, []Gauge{{Name: "gowa_device_connected", Help: "Connected.", Labels: []string{"device_id", "a"}, Value: 1}})
	text := out.String()

	for _, want := range []string{
		"# TYPE gowa_device_connected gauge\ngowa_device_connected{device_id=\"a\"} 1\n",
		"# TYPE gowa_messages_sent_total counter\n",
		`gowa_messages_sent_total{device_id="dev\"1"} 2`,
		"# TYPE gowa_webhook_deliveries_total counter\n",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("output missing %q:\n%s", want, text)
		}
	}
}
