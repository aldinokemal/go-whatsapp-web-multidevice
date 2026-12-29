package whatsapp

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
)

// appStateTurns maps an account and app state collection to its one-slot
// chan struct{}, held while a patch is sent.
var appStateTurns sync.Map

// sendAppStatePatch leaves out whatsmeow's own conflict resend. That one
// writes the collection without the lock its fetches hold, so the two can store
// the same patch twice, fail and leave a wrong version or hash behind.
var sendAppStatePatch = func(ctx context.Context, client *whatsmeow.Client, patch appstate.PatchInfo) error {
	return client.DangerousInternals().SendAppState(ctx, patch, false)
}

var fetchAppStateChanges = func(ctx context.Context, client *whatsmeow.Client, name appstate.WAPatchName) error {
	return client.FetchAppState(ctx, name, false, false)
}

// SendAppState sends an app state patch. A patch extends the version of its
// collection stored when it is sent, so patches of one account and collection
// take turns. If WhatsApp still rejects it, usually because another linked
// device changed the collection first, it is resent once on top of that change.
func SendAppState(ctx context.Context, client *whatsmeow.Client, patch appstate.PatchInfo) error {
	slot, _ := appStateTurns.LoadOrStore(StorageDeviceID(ctx, client)+" "+string(patch.Type), make(chan struct{}, 1))
	turn := slot.(chan struct{})
	select {
	case turn <- struct{}{}:
		defer func() { <-turn }()
	case <-ctx.Done():
		return ctx.Err()
	}
	err := sendAppStatePatch(ctx, client, patch)
	if !errors.Is(err, whatsmeow.ErrAppStateUpdate) {
		return err
	}
	if fetchErr := fetchAppStateChanges(ctx, client, patch.Type); fetchErr != nil {
		return fmt.Errorf("%w (also, fetching newer changes failed: %w)", err, fetchErr)
	}
	return sendAppStatePatch(ctx, client, patch)
}
