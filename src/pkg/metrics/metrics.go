// Package metrics keeps the process counters exposed at GET /metrics in the
// Prometheus text format. It is a few counters, so it does not pull in the
// Prometheus client library.
package metrics

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
)

// Counter names. Each has a HELP line in help.
const (
	MessagesSent      = "gowa_messages_sent_total"
	MessagesReceived  = "gowa_messages_received_total"
	WebhookDeliveries = "gowa_webhook_deliveries_total"
	WebhookAttempts   = "gowa_webhook_attempts_total"
	IdempotentReplays = "gowa_send_idempotent_replays_total"
)

var help = map[string]string{
	MessagesSent:      "Messages sent through the API.",
	MessagesReceived:  "Messages received from WhatsApp.",
	WebhookDeliveries: "Webhook deliveries by final result.",
	WebhookAttempts:   "Webhook HTTP attempts, retries included.",
	IdempotentReplays: "Send requests answered from an earlier send with the same Idempotency-Key.",
}

var (
	mu       sync.Mutex
	counters = map[string]map[string]float64{} // name -> rendered labels -> value
)

// Inc adds one to the counter with the given label pairs (key, value, ...).
func Inc(name string, labels ...string) {
	key := renderLabels(labels)
	mu.Lock()
	defer mu.Unlock()
	if counters[name] == nil {
		counters[name] = map[string]float64{}
	}
	counters[name][key]++
}

// Value returns a counter's current value; for tests.
func Value(name string, labels ...string) float64 {
	mu.Lock()
	defer mu.Unlock()
	return counters[name][renderLabels(labels)]
}

// Gauge is one gauge sample written next to the counters.
type Gauge struct {
	Name, Help string
	Labels     []string
	Value      float64
}

// Write renders the gauges and every counter in the text exposition format.
func Write(w io.Writer, gauges []Gauge) {
	byName := map[string][]Gauge{}
	var gaugeNames []string
	for _, g := range gauges {
		if _, ok := byName[g.Name]; !ok {
			gaugeNames = append(gaugeNames, g.Name)
		}
		byName[g.Name] = append(byName[g.Name], g)
	}
	for _, name := range gaugeNames {
		fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s gauge\n", name, byName[name][0].Help, name)
		for _, g := range byName[name] {
			fmt.Fprintf(w, "%s%s %g\n", name, renderLabels(g.Labels), g.Value)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	names := make([]string, 0, len(help))
	for name := range help {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s counter\n", name, help[name], name)
		series := counters[name]
		keys := make([]string, 0, len(series))
		for key := range series {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			fmt.Fprintf(w, "%s%s %g\n", name, key, series[key])
		}
	}
}

var labelEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)

func renderLabels(labels []string) string {
	if len(labels) < 2 {
		return ""
	}
	parts := make([]string, 0, len(labels)/2)
	for i := 0; i+1 < len(labels); i += 2 {
		parts = append(parts, fmt.Sprintf(`%s="%s"`, labels[i], labelEscaper.Replace(labels[i+1])))
	}
	return "{" + strings.Join(parts, ",") + "}"
}
