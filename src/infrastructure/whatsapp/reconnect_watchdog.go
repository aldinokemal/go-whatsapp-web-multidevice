package whatsapp

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow"
)

const reconnectWatchdogInterval = time.Minute

// RunReconnectWatchdog reconnects paired devices that whatsmeow left offline.
// whatsmeow retries after a Disconnected event, but emits none when the first
// connection fails or the socket closes right at the end of the handshake.
// Start it after the boot reconnects.
func (m *DeviceManager) RunReconnectWatchdog(ctx context.Context) {
	ticker := time.NewTicker(reconnectWatchdogInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.reconnectDropped(ctx)
		}
	}
}

// Each device dials on its own so a slow proxy cannot hold up the others.
func (m *DeviceManager) reconnectDropped(ctx context.Context) {
	var wg sync.WaitGroup
	for _, inst := range m.ListDevices() {
		wg.Go(func() { inst.reconnectIfDropped(ctx) })
	}
	wg.Wait()
}

func (d *DeviceInstance) reconnectIfDropped(ctx context.Context) {
	// Check before locking. IsConnected waits for a dial in progress.
	if !d.dropped() {
		return
	}
	unlock, ok := d.TryLockLogin()
	if !ok {
		return
	}
	defer unlock()
	if ctx.Err() != nil || !d.dropped() {
		return
	}
	logrus.Warnf("[RECONNECT][%s] connection is down, reconnecting", d.ID())
	// whatsmeow's own retry may win the race.
	if err := d.GetClient().Connect(); err != nil && !errors.Is(err, whatsmeow.ErrAlreadyConnected) {
		logrus.Warnf("[RECONNECT][%s] reconnect failed: %v", d.ID(), err)
	}
	d.UpdateStateFromClient()
}

// dropped excludes intentional disconnects: a logout, a ban, an outdated
// client, or a session taken over by another process must stay offline.
func (d *DeviceInstance) dropped() bool {
	sender := d.PairedSender()
	if sender == nil {
		return false
	}
	client := sender.GetClient()
	return !client.IsConnected() && !client.DangerousInternals().IsExpectedDisconnect()
}
