package whatsapp

import (
	"context"
	"errors"

	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
)

// whatsmeow initializes the SQL stores on the first Save, then writes the
// phone's identity before emitting PairSuccess. Install the key stores as
// part of that Save so even the first identity goes to the right database.
type pairingStore struct {
	primary, keys *sqlstore.Container
}

func (s *pairingStore) PutDevice(ctx context.Context, device *store.Device) error {
	firstSave := !device.Initialized
	if err := s.primary.PutDevice(ctx, device); err != nil {
		return err
	}
	if firstSave {
		// sqlstore has now initialized the device and set its container to
		// primary. Roll back there if the companion row cannot be created.
		if err := s.keys.PutDevice(ctx, device); err != nil {
			return errors.Join(err, device.Delete(context.WithoutCancel(ctx)))
		}
		applyKeyCacheStore(device, sqlstore.NewSQLStore(s.keys, *device.ID))
		device.Container = s
	}
	return nil
}

func (s *pairingStore) DeleteDevice(ctx context.Context, device *store.Device) error {
	// whatsmeow rolls back a failed pairing with Device.Delete.
	return errors.Join(s.primary.DeleteDevice(ctx, device), s.keys.DeleteDevice(ctx, device))
}

func (m *DeviceManager) configureKeysStore(ctx context.Context, device *store.Device) error {
	if m.keys == nil || m.keys == m.store {
		return nil
	}
	if device.ID == nil {
		device.Container = &pairingStore{primary: m.store, keys: m.keys}
		return nil
	}
	// The key tables reference the exact AD JID. A sibling or legacy
	// bare-number device row cannot satisfy this foreign key.
	existing, err := m.keys.GetDevice(ctx, *device.ID)
	if err != nil {
		return err
	}
	if existing == nil {
		if err := m.keys.PutDevice(ctx, device); err != nil {
			return err
		}
	}
	applyKeyCacheStore(device, sqlstore.NewSQLStore(m.keys, *device.ID))
	return nil
}

func applyKeyCacheStore(device *store.Device, keyCacheStore store.AllSessionSpecificStores) {
	device.Identities = keyCacheStore
	device.Sessions = keyCacheStore
	device.PreKeys = keyCacheStore
	device.SenderKeys = keyCacheStore
	device.MsgSecrets = keyCacheStore
}
