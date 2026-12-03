package usecase

import (
	"context"
	"encoding/json"
	"testing"

	domainUser "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/user"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/validations"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/types"
)

func TestBlocklistActivityFromBinaryNodes(t *testing.T) {
	assert.Equal(t, []domainUser.BlocklistItem{}, toBlocklistResponse(nil).Data)
	var client whatsmeow.Client
	node := waBinary.Node{Tag: "list", Content: []waBinary.Node{
		{Tag: "item", Attrs: waBinary.Attrs{"jid": types.NewJID("101", types.HiddenUserServer), "pn_jid": types.NewJID("628123456789", types.DefaultUserServer), "active": "true"}},
		{Tag: "item", Attrs: waBinary.Attrs{"jid": types.NewJID("102", types.HiddenUserServer), "active": "false"}},
		{Tag: "item", Attrs: waBinary.Attrs{"jid": types.NewJID("103", types.HiddenUserServer)}},
	}}
	// Feed the pinned parser the same binary nodes it receives for GET and SET replies.
	list, _ := client.DangerousInternals().ParseBlocklist(&node)
	got, err := json.Marshal(toBlocklistResponse(list))
	require.NoError(t, err)
	assert.JSONEq(t, `{"data":[
		{"lid":"101@lid","pn":"628123456789@s.whatsapp.net","active":true},
		{"lid":"102@lid","active":null},{"lid":"103@lid","active":null}
	]}`, string(got))
}

func TestBlocklistRejectsInvalidTargetsBeforeClientLookup(t *testing.T) {
	service := serviceUser{}
	for _, phone := range []string{"", "021234", "1@g.us", "2@newsletter", "status@broadcast", "3@other", "abc@lid", "1:2@lid", "4@s.whatsapp.net@lid", "1234567890123456", "5:0@s.whatsapp.net"} {
		t.Run(phone, func(t *testing.T) {
			request := domainUser.BlockRequest{Phone: phone}
			for _, mutate := range []func(context.Context, domainUser.BlockRequest) (domainUser.BlocklistResponse, error){service.Block, service.Unblock} {
				_, err := mutate(t.Context(), request)
				var invalid pkgError.ValidationError
				require.ErrorAs(t, err, &invalid)
			}
		})
	}
	for _, phone := range []string{"628123456789", "+628123456789", "628123456789@s.whatsapp.net", "1234567890123456@lid"} {
		require.NoError(t, validations.ValidateBlock(t.Context(), domainUser.BlockRequest{Phone: phone}))
	}
}
