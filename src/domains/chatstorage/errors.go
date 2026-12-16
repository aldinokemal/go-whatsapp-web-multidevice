package chatstorage

import "errors"

var ErrChatwootConfigLinked = errors.New("cannot change chatwoot_url/account_id/inbox_id while linked conversations exist; delete and recreate the device config to rebind")

var ErrDeviceAlreadyExists = errors.New("device ID already exists")

// ErrMissingDeviceContext is returned when CreateIncomingCallRecord cannot resolve
// the WhatsApp client from context (e.g. context wiring regression).
var ErrMissingDeviceContext = errors.New("missing WhatsApp client/device context for incoming call persistence")

// ErrCallOfferMissingPeerJID is returned when a CallOffer has no group or peer From JID to map to a chat row.
var ErrCallOfferMissingPeerJID = errors.New("unable to resolve peer JID for CallOffer")
