package whatsapp

import (
	"context"
	"maps"
	"slices"
	"strings"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

// chatContactInfoGetter is the subset of the WhatsApp contact store needed to
// resolve chat labels. GetContact keeps chat requests cheap, while
// GetAllContacts lets full scans collapse repeated lookups into one snapshot.
type chatContactInfoGetter interface {
	GetContact(context.Context, types.JID) (types.ContactInfo, error)
	GetAllContacts(context.Context) (map[types.JID]types.ContactInfo, error)
}

// maxPointContactLookups is the largest page the chat endpoints return.
const maxPointContactLookups = 100

// ChatDisplayNameResolver resolves a human-readable chat label from the chat
// metadata already stored by GOWA and the address book synced by whatsmeow.
// It starts with point lookups, then switches to a contact snapshot after
// maxPointContactLookups distinct contacts, which only a full scan reaches.
type ChatDisplayNameResolver struct {
	client        *whatsmeow.Client
	contacts      chatContactInfoGetter
	contactCache  map[types.JID]types.ContactInfo
	allContacts   map[types.JID]types.ContactInfo
	aliases       map[types.JID]types.JID
	pointLookups  int
	bulkAttempted bool
}

// NewChatDisplayNameResolver builds a resolver scoped to one response. Contact
// store failures are deliberately non-fatal: callers still receive the existing
// deterministic JID-derived fallback instead of failing the chat API.
func NewChatDisplayNameResolver(ctx context.Context, client *whatsmeow.Client) *ChatDisplayNameResolver {
	return newChatDisplayNameResolver(sessionContacts(ctx, client), client)
}

// A delayed write or callback keeps its original session's address book,
// even when whatsmeow swaps the live store out during remote logout.
func sessionContacts(ctx context.Context, client *whatsmeow.Client) chatContactInfoGetter {
	if device, _ := DeviceFromContext(ctx); device != nil {
		device.mu.RLock()
		defer device.mu.RUnlock()
		if device.client != client {
			return nil
		}
		return device.contacts
	}
	if client != nil && client.Store != nil {
		return client.Store.Contacts
	}
	return nil
}

func newChatDisplayNameResolver(contacts chatContactInfoGetter, client *whatsmeow.Client) *ChatDisplayNameResolver {
	return &ChatDisplayNameResolver{
		client:       client,
		contacts:     contacts,
		contactCache: make(map[types.JID]types.ContactInfo),
	}
}

func isPrivateChat(jid types.JID) bool {
	return jid.Server == types.DefaultUserServer || jid.Server == types.HiddenUserServer
}

// PrivateChatName prefers this device's address book and the peer's push name.
func (r *ChatDisplayNameResolver) PrivateChatName(ctx context.Context, jid types.JID, livePushName, fallback string) string {
	if !isPrivateChat(jid) {
		return fallback
	}
	contact, _ := r.contactInfo(ctx, jid)
	if hasDisplayName(contact.FullName) {
		return contact.FullName
	}
	// A contact can still be saved under its LID after chat storage switched to its phone JID.
	var alternate types.ContactInfo
	if jid.Server == types.DefaultUserServer && r != nil && r.contacts != nil {
		if lid := r.alternateJID(ctx, jid.ToNonAD()); !lid.IsEmpty() {
			if r.allContacts != nil {
				alternate = r.allContacts[lid]
			} else {
				alternate, _ = r.contacts.GetContact(ctx, lid)
			}
		}
	}
	if !usableContactInfo(contact) && !usableContactInfo(alternate) {
		return fallback
	}
	storedPushName := fallback
	if storedPushName == jid.User || storedPushName == jid.String() {
		storedPushName = ""
	}
	return firstDisplayName(alternate.FullName, livePushName, contact.PushName, alternate.PushName, storedPushName,
		contact.BusinessName, alternate.BusinessName, fallback)
}

func (r *ChatDisplayNameResolver) alternateJID(ctx context.Context, jid types.JID) types.JID {
	if r != nil && r.aliases != nil {
		return r.aliases[jid]
	}
	if r != nil && r.client != nil && r.client.Store != nil && r.client.Store.LIDs != nil {
		other, _ := r.client.Store.GetAltJID(ctx, jid)
		return other
	}
	return types.EmptyJID
}

// SearchNames reduces the stored name map to overrides before SQLite filters and paginates.
func (r *ChatDisplayNameResolver) SearchNames(ctx context.Context, stored map[string]string) map[string]string {
	if len(stored) == 0 || r == nil || r.contacts == nil {
		return nil
	}
	contacts, err := r.contacts.GetAllContacts(ctx)
	r.bulkAttempted = true
	r.allContacts, r.aliases = nil, nil
	if err == nil {
		r.allContacts = contacts
	}
	if err == nil && r.client != nil && r.client.Store != nil && r.client.Store.LIDs != nil {
		r.aliases = make(map[types.JID]types.JID)
		// A phone chat may have only a LID contact, or an old LID chat only a phone contact.
		phones := make(map[types.JID]struct{})
		for jid := range contacts {
			if jid.Server == types.DefaultUserServer {
				phones[jid.ToNonAD()] = struct{}{}
			}
		}
		for raw := range stored {
			if jid, ok := parseChatJID(raw); ok && jid.Server == types.DefaultUserServer {
				phones[jid] = struct{}{}
			}
		}
		// whatsmeow binds each phone as one SQL parameter when its mapping cache is cold.
		for batch := range slices.Chunk(slices.Collect(maps.Keys(phones)), 500) {
			aliases, err := r.client.Store.LIDs.GetManyLIDsForPNs(ctx, batch)
			if err != nil {
				// An incomplete snapshot would hide names saved under the other JID.
				r.aliases = nil
				break
			}
			for pn, lid := range aliases {
				r.aliases[pn], r.aliases[lid] = lid, pn
			}
		}
	}
	for raw, old := range stored {
		if name := r.Resolve(ctx, raw, old); name != old {
			stored[raw] = name
		} else {
			delete(stored, raw)
		}
	}
	return stored
}

// Resolve keeps group and newsletter subjects and prefers the synced contact for private chats.
func (r *ChatDisplayNameResolver) Resolve(ctx context.Context, rawJID, storedName string) string {
	if rawJID == "status@broadcast" {
		return "Status"
	}

	originalJID, validJID := parseChatJID(rawJID)
	jid := originalJID
	if jid.Server == types.HiddenUserServer {
		if phone := r.alternateJID(ctx, jid); !phone.IsEmpty() && hasDisplayName(phone.User) {
			jid = phone.ToNonAD()
		}
	}
	if validJID {
		switch jid.Server {
		case types.GroupServer:
			if hasDisplayName(storedName) {
				return storedName
			}
			return "Group " + jid.User
		case types.NewsletterServer:
			if hasDisplayName(storedName) {
				return storedName
			}
			return "Newsletter " + jid.User
		}
	}

	meaningful := hasDisplayName(storedName) && !isJIDFallbackName(rawJID, originalJID, validJID, jid, validJID, storedName)
	if validJID && isPrivateChat(jid) {
		fallback := jid.User
		if meaningful {
			fallback = storedName
		}
		return r.PrivateChatName(ctx, jid, "", fallback)
	}
	if meaningful {
		return storedName
	}
	if validJID {
		if contact, ok := r.contactInfo(ctx, jid); ok {
			if name := PreferredContactDisplayName(contact, ""); name != "" {
				return name
			}
		}
		if hasDisplayName(jid.User) {
			return jid.User
		}
	}

	if hasDisplayName(storedName) {
		return storedName
	}
	return rawJID
}

func parseChatJID(rawJID string) (types.JID, bool) {
	jid, err := types.ParseJID(rawJID)
	if err != nil || jid.IsEmpty() || !hasDisplayName(jid.User) {
		return types.EmptyJID, false
	}
	return jid.ToNonAD(), true
}

func (r *ChatDisplayNameResolver) contactInfo(ctx context.Context, jid types.JID) (types.ContactInfo, bool) {
	if r == nil || r.contacts == nil {
		return types.ContactInfo{}, false
	}
	jid = jid.ToNonAD()

	if r.allContacts != nil {
		contact := r.allContacts[jid]
		return contact, usableContactInfo(contact)
	}
	if contact, ok := r.contactCache[jid]; ok {
		return contact, usableContactInfo(contact)
	}

	// whatsmeow caches point lookups, misses included, so a page of chats is
	// cheap. Only a full scan, such as history sync, is worth one bulk read of
	// the whole address book.
	if r.pointLookups >= maxPointContactLookups && !r.bulkAttempted {
		r.bulkAttempted = true
		if allContacts, err := r.contacts.GetAllContacts(ctx); err == nil {
			r.allContacts = allContacts
			contact := allContacts[jid]
			return contact, usableContactInfo(contact)
		}
	}

	contact, err := r.contacts.GetContact(ctx, jid)
	r.pointLookups++
	if err != nil {
		return types.ContactInfo{}, false
	}
	r.contactCache[jid] = contact
	return contact, usableContactInfo(contact)
}

func usableContactInfo(contact types.ContactInfo) bool {
	return contact.Found || hasDisplayName(contact.FullName) || hasDisplayName(contact.PushName) || hasDisplayName(contact.BusinessName)
}

func isJIDFallbackName(rawJID string, originalJID types.JID, originalValid bool, normalizedJID types.JID, normalizedValid bool, storedName string) bool {
	name := strings.TrimSpace(storedName)
	if name == "" || name == strings.TrimSpace(rawJID) {
		return true
	}
	if originalValid && (name == originalJID.User || name == originalJID.String()) {
		return true
	}
	if normalizedValid && (name == normalizedJID.User || name == normalizedJID.String()) {
		return true
	}
	return false
}
