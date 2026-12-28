package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"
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

func TestMyBlocklistDeduplicatesBeforePaging(t *testing.T) {
	phone := types.NewJID("100", types.DefaultUserServer)
	lid := types.NewJID("025", types.HiddenUserServer)
	adLID := lid
	adLID.Device = 4
	list := &types.Blocklist{Items: []types.BlocklistItem{
		{LID: phone}, {LID: adLID, PN: phone, Active: true},
	}}
	for i := 26; i > 0; i-- {
		list.Items = append(list.Items, types.BlocklistItem{LID: types.NewJID(fmt.Sprintf("%03d", i), types.HiddenUserServer)})
	}
	service := serviceUser{getBlocklist: func(context.Context) (*types.Blocklist, error) {
		return list, nil
	}}
	all, err := service.MyBlocklist(t.Context(), pagination.Request{})
	require.NoError(t, err)
	require.Len(t, all.Data, 26)
	require.Equal(t, pagination.Metadata{Limit: 0, Total: 26}, all.Pagination)
	first, err := service.MyBlocklist(t.Context(), pagination.Request{Limit: 25})
	require.NoError(t, err)
	require.Len(t, first.Data, 25)
	require.Equal(t, pagination.Metadata{Limit: 25, Total: 26}, first.Pagination)
	require.Equal(t, domainUser.BlocklistItem{LID: lid.String(), PN: phone.String(), Active: new(true)}, first.Data[24])
	last, err := service.MyBlocklist(t.Context(), pagination.Request{Limit: 25, Offset: 25})
	require.NoError(t, err)
	require.Equal(t, []domainUser.BlocklistItem{{LID: "026@lid"}}, last.Data)
	slices.Reverse(list.Items)
	reordered, err := service.MyBlocklist(t.Context(), pagination.Request{Limit: 25})
	require.NoError(t, err)
	require.Equal(t, first, reordered)
	require.Len(t, toBlocklistResponse(list).Data, len(list.Items), "block/unblock responses preserve all input rows")
}

func TestBlocklistKeepsUnprovenIdentitiesSeparate(t *testing.T) {
	lid1 := types.NewJID("1", types.HiddenUserServer)
	lid2 := types.NewJID("2", types.HiddenUserServer)
	pn1 := types.NewJID("1", types.DefaultUserServer)
	pn2 := types.NewJID("2", types.DefaultUserServer)
	for _, tc := range []struct {
		name  string
		items []types.BlocklistItem
	}{
		{"same digits", []types.BlocklistItem{{LID: lid1}, {LID: pn1}}},
		{"inactive pair", []types.BlocklistItem{{LID: lid1, PN: pn1}, {LID: pn1}}},
		{"phone linked to two LIDs", []types.BlocklistItem{{LID: lid1, PN: pn1, Active: true}, {LID: lid2, PN: pn1, Active: true}, {LID: pn1}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Len(t, blocklistContacts(&types.Blocklist{Items: tc.items}), len(tc.items))
		})
	}

	mixed := &types.Blocklist{Items: []types.BlocklistItem{
		{LID: lid1, PN: pn2}, {LID: lid1, PN: pn1, Active: true}, {LID: pn1}, {LID: pn2},
	}}
	require.Equal(t, []domainUser.BlocklistItem{
		{LID: lid1.String(), PN: pn1.String(), Active: new(true)}, {LID: pn2.String()},
	}, blocklistContacts(mixed))
	rows := blocklistContacts(&types.Blocklist{Items: []types.BlocklistItem{{LID: lid1, PN: pn1, Active: true}, {LID: lid1, PN: pn2, Active: true}, {LID: pn1}, {LID: pn2}}})
	require.Len(t, rows, 3)
	require.Equal(t, domainUser.BlocklistItem{LID: lid1.String(), Active: new(true)}, rows[0])
}

func TestMyBlocklistValidatesBeforeFetching(t *testing.T) {
	upstream := errors.New("upstream error")
	calls := 0
	service := serviceUser{getBlocklist: func(context.Context) (*types.Blocklist, error) { calls++; return nil, upstream }}
	_, err := service.MyBlocklist(t.Context(), pagination.Request{Limit: 101})
	require.Error(t, err)
	require.Zero(t, calls)
	_, err = service.MyBlocklist(t.Context(), pagination.Request{})
	require.ErrorIs(t, err, upstream)
}
