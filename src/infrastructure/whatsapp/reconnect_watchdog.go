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
	var checks reconnectChecks
	// Shutdown interrupts the dials. Return once they have stopped.
	defer checks.wg.Wait()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.reconnectDropped(ctx, &checks)
		}
	}
}

// reconnectChecks runs one check per slot at a time.
type reconnectChecks struct {
	running sync.Map // *DeviceInstance
	wg      sync.WaitGroup
}

// Each device is checked on its own, and a slot is skipped while its previous
// check is still running. A dial that never returns holds up only that slot.
func (m *DeviceManager) reconnectDropped(ctx context.Context, checks *reconnectChecks) {
	for _, inst := range m.ListDevices() {
		if _, busy := checks.running.LoadOrStore(inst, struct{}{}); busy {
			continue
		}
		checks.wg.Go(func() {
			defer checks.running.Delete(inst)
			inst.reconnectIfDropped(ctx)
		})
	}
}

func (d *DeviceInstance) reconnectIfDropped(ctx context.Context) {
	// Check before locking. IsConnected waits for a dial in progress.
	if d.droppedClient() == nil {
		return
	}
	unlock, ok := d.TryLockLogin()
	if !ok {
		return
	}
	defer unlock()
	client := d.droppedClient()
	if client == nil || ctx.Err() != nil {
		return
	}
	logrus.Warnf("[RECONNECT][%s] connection is down, reconnecting", d.ID())
	// whatsmeow keeps this context for the life of the connection. Shutdown may
	// interrupt the dial, but an open connection must outlive ctx so sends can drain.
	connCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(ctx, cancel)
	err := client.ConnectContext(connCtx)
	stop()
	if err != nil {
		cancel()
	}
	// whatsmeow's own retry may win the race.
	if err != nil && !errors.Is(err, whatsmeow.ErrAlreadyConnected) {
		logrus.Warnf("[RECONNECT][%s] reconnect failed: %v", d.ID(), err)
	}
	d.UpdateStateFromClient()
}

// droppedClient excludes intentional disconnects: a logout, a ban, an outdated
// client, or a session taken over by another process must stay offline.
func (d *DeviceInstance) droppedClient() *whatsmeow.Client {
	sender := d.PairedSender()
	if sender == nil {
		return nil
	}
	client := sender.GetClient()
	if client.IsConnected() || client.DangerousInternals().IsExpectedDisconnect() {
		return nil
	}
	return client
}
