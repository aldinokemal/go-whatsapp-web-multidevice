package chatwoot

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

// IgnoredJIDs is the ignore list of the device this config was resolved for:
// CHATWOOT_IGNORE_JIDS plus the device's own ignore_jids.
func (rc *ResolvedConfig) IgnoredJIDs() []string {
	if rc == nil {
		return config.ChatwootIgnoreJids
	}
	return slices.Concat(config.ChatwootIgnoreJids, rc.IgnoreJids)
}

// withIgnoredAliases adds the other address (phone or LID) of every contact the
// list names. Chat storage keeps one address per chat and sender, which may not
// be the one the operator wrote. Wildcards stay as they are: nearly every phone
// has a LID, so "@lid" must not follow one to its phone chat.
//
// A failed lookup is returned: importing what it hides cannot be undone.
func withIgnoredAliases(ctx context.Context, ignore []string, client *whatsmeow.Client) ([]string, error) {
	var out []string
	for _, entry := range ignore {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		out = append(out, entry)
		jid, err := types.ParseJID(entry)
		if err != nil || jid.User == "" || client == nil || client.Store == nil || client.Store.LIDs == nil {
			continue
		}
		var other types.JID
		switch jid.Server {
		case types.HiddenUserServer:
			other, err = client.Store.LIDs.GetPNForLID(ctx, jid)
		case types.DefaultUserServer:
			other, err = client.Store.LIDs.GetLIDForPN(ctx, jid)
		}
		if err != nil {
			return nil, fmt.Errorf("failed to resolve ignored JID %s: %w", entry, err)
		}
		if !other.IsEmpty() {
			out = append(out, other.ToNonAD().String())
		}
	}
	return out, nil
}
