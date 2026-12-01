package whatsapp

import (
	"context"
	"time"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

// RunLIDChatReconciliation repairs stored history even when a contact sends no
// further messages. Whatsmeow can learn the mapping without dispatching an event.
func (m *DeviceManager) RunLIDChatReconciliation(ctx context.Context) {
	for ctx.Err() == nil {
		m.reconcileLIDChats(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Minute):
		}
	}
}

func (m *DeviceManager) reconcileLIDChats(ctx context.Context) {
	m.mu.RLock()
	instances := make([]*DeviceInstance, 0, len(m.devices)+1)
	for _, instance := range m.devices {
		instances = append(instances, instance)
	}
	if m.transient != nil {
		instances = append(instances, m.transient)
	}
	m.mu.RUnlock()

	for _, instance := range instances {
		if ctx.Err() != nil {
			return
		}
		if err := m.reconcileInstanceLIDChats(ctx, instance); err != nil && ctx.Err() == nil {
			logrus.WithError(err).Warnf("Could not reconcile all LID chats on slot %s", instance.ID())
		}
	}
}

func (m *DeviceManager) reconcileInstanceLIDChats(ctx context.Context, instance *DeviceInstance) error {
	// A re-pair can replace both identity and client while the worker runs.
	instance.mu.RLock()
	deviceID, adJID, client := instance.jid, instance.adJID, instance.client
	repo, ok := instance.chatStorageRepo.(domain.LIDChatReconciler)
	instance.mu.RUnlock()
	if !ok || deviceID == "" {
		return nil
	}

	const pageSize = 256
	chats, err := repo.ListLIDChats(ctx, deviceID, "", pageSize)
	if err != nil || len(chats) == 0 {
		return err
	}

	var lids store.LIDStore
	if client != nil {
		if client.Store.GetJID().ToNonAD().String() != deviceID {
			return nil
		}
		lids = client.Store.LIDs
	} else if m.store != nil {
		// The registry and WhatsApp sessions may have been restored separately.
		// Only use mappings from a session that still belongs to this exact slot.
		identity, err := types.ParseJID(adJID)
		if err != nil || identity.User == "" || identity.ToNonAD().String() != deviceID {
			return nil
		}
		session, err := m.store.GetDevice(ctx, identity)
		if err != nil || session == nil {
			return err
		}
		lids = session.LIDs
	}
	if lids == nil {
		return nil
	}
	var firstErr error
	for {
		for _, chat := range chats {
			if err := ctx.Err(); err != nil {
				return err
			}
			lid, err := types.ParseJID(chat)
			if err != nil || lid.Server != types.HiddenUserServer || lid.User == "" {
				continue
			}
			phone, err := lids.GetPNForLID(ctx, lid)
			if err == nil && phone.Server == types.DefaultUserServer && phone.User != "" {
				err = repo.ReconcileLIDChat(ctx, deviceID, chat, phone.ToNonAD().String())
			}
			// A failed chat must not starve the rest of the page. Retry it
			// on the next pass, and report one error per affected account.
			if err != nil && firstErr == nil {
				firstErr = err
			}
		}
		if len(chats) < pageSize {
			return firstErr
		}
		chats, err = repo.ListLIDChats(ctx, deviceID, chats[len(chats)-1], pageSize)
		if err != nil {
			return err
		}
	}
}
