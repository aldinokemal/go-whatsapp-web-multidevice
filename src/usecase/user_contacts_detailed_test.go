package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"
	domainUser "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/user"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow/types"
)

type pnLIDMapperStub struct {
	lids       map[types.JID]types.JID
	err        error
	batchSizes []int
}

func (s *pnLIDMapperStub) GetManyLIDsForPNs(_ context.Context, phones []types.JID) (map[types.JID]types.JID, error) {
	if s.err != nil {
		return nil, s.err
	}
	s.batchSizes = append(s.batchSizes, len(phones))
	found := make(map[types.JID]types.JID)
	for _, pn := range phones {
		if lid, ok := s.lids[pn]; ok {
			found[pn] = lid
		}
	}
	return found, nil
}

func contactListFixture(contacts contactLister, lids pnLIDMapper) serviceUser {
	return serviceUser{contactStores: func(context.Context) (contactLister, pnLIDMapper, error) {
		return contacts, lids, nil
	}}
}

func detailedRows(ctx context.Context, contacts contactLister, lids pnLIDMapper) ([]domainUser.MyListContactsDetailedData, error) {
	response, err := contactListFixture(contacts, lids).MyListContactsDetailed(ctx, pagination.Request{})
	return response.Data, err
}

type failingContactLister struct{}

func (failingContactLister) GetAllContacts(context.Context) (map[types.JID]types.ContactInfo, error) {
	return nil, errors.New("contact store unavailable")
}

func TestDetailedContactsKeepsEveryNameSeparate(t *testing.T) {
	pn := types.NewJID("628123456789", types.DefaultUserServer)
	pnDevice := types.JID{User: "628123456788", Server: types.DefaultUserServer, Device: 3}
	lidOfPN := types.NewJID("100000000001", types.HiddenUserServer)
	lidOnly := types.NewJID("100000000002", types.HiddenUserServer)
	group := types.NewJID("120363000000000001", types.GroupServer)
	newsletter := types.NewJID("120363000000000002", types.NewsletterServer)

	contacts := &chatContactStoreStub{contacts: map[types.JID]types.ContactInfo{
		pn:         {Found: true, FullName: "Alice Example", FirstName: "Alice", PushName: "Ali", BusinessName: "Alice Shop"},
		pnDevice:   {Found: true, PushName: "Bob"},
		lidOnly:    {Found: true, PushName: "Carol"},
		group:      {Found: true, FullName: "Some Group"},
		newsletter: {Found: true, FullName: "Some Channel"},
	}}

	got, err := detailedRows(context.Background(), contacts, &pnLIDMapperStub{lids: map[types.JID]types.JID{pn: lidOfPN}})
	require.NoError(t, err)
	assert.Equal(t, []domainUser.MyListContactsDetailedData{
		{JID: lidOnly.String(), PushName: "Carol"},
		{JID: pnDevice.ToNonAD().String(), PushName: "Bob"},
		{JID: pn.String(), LID: lidOfPN.String(), FullName: "Alice Example", FirstName: "Alice", PushName: "Ali", BusinessName: "Alice Shop"},
	}, got)
}

func TestDetailedContactsCollapsesKeysWithTheSameJID(t *testing.T) {
	bare := types.NewJID("628123456789", types.DefaultUserServer)
	device3 := types.JID{User: "628123456789", Server: types.DefaultUserServer, Device: 3}
	device7 := types.JID{User: "628123456789", Server: types.DefaultUserServer, Device: 7}
	lidDevice2 := types.JID{User: "100000000002", Server: types.HiddenUserServer, Device: 2}
	lidDevice5 := types.JID{User: "100000000002", Server: types.HiddenUserServer, Device: 5}

	contacts := &chatContactStoreStub{contacts: map[types.JID]types.ContactInfo{
		bare:       {Found: true, FullName: "Alice Example"},
		device3:    {Found: true, PushName: "Device 3"},
		device7:    {Found: true, PushName: "Device 7"},
		lidDevice2: {Found: true, PushName: "Carol 2"},
		lidDevice5: {Found: true, PushName: "Carol 5"},
	}}

	for i := 0; i < 20; i++ {
		got, err := detailedRows(context.Background(), contacts, nil)
		require.NoError(t, err)
		assert.Equal(t, []domainUser.MyListContactsDetailedData{
			{JID: lidDevice2.ToNonAD().String(), PushName: "Carol 2"},
			{JID: bare.String(), FullName: "Alice Example"},
		}, got)
	}
}

func TestDetailedContactsSkipsBots(t *testing.T) {
	person := types.NewJID("628123456789", types.DefaultUserServer)
	metaAIDevice := types.MetaAIJID
	metaAIDevice.Device = 2

	botLID := types.NewJID("1000001234", types.HiddenUserServer)
	contacts := &chatContactStoreStub{contacts: map[types.JID]types.ContactInfo{
		botLID:             {Found: true, PushName: "Linked bot"},
		person:             {Found: true, PushName: "Alice"},
		types.MetaAIJID:    {Found: true, FullName: "Meta AI"},
		metaAIDevice:       {Found: true, PushName: "Meta AI device"},
		types.NewMetaAIJID: {Found: true, FullName: "Meta AI (bot server)"},
	}}

	got, err := detailedRows(context.Background(), contacts, &pnLIDMapperStub{lids: map[types.JID]types.JID{types.MetaAIJID: botLID}})
	require.NoError(t, err)
	assert.Equal(t, []domainUser.MyListContactsDetailedData{
		{JID: person.String(), PushName: "Alice"},
	}, got)
}

func TestDetailedContactsDropsBlankNames(t *testing.T) {
	pn := types.NewJID("628123456789", types.DefaultUserServer)
	got, err := detailedRows(context.Background(),
		&chatContactStoreStub{contacts: map[types.JID]types.ContactInfo{pn: {FullName: "   ", PushName: "\t", FirstName: " Al "}}},
		&pnLIDMapperStub{})
	require.NoError(t, err)
	assert.Equal(t, []domainUser.MyListContactsDetailedData{{JID: pn.String(), FirstName: " Al "}}, got)
}

func TestDetailedContactsEmptyStoreReturnsEmptySlice(t *testing.T) {
	got, err := detailedRows(context.Background(), &chatContactStoreStub{}, nil)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Empty(t, got)

	response, err := contactListFixture(&chatContactStoreStub{}, nil).MyListContactsDetailed(t.Context(), pagination.Request{})
	require.NoError(t, err)
	raw, err := json.Marshal(response)
	require.NoError(t, err)
	assert.JSONEq(t, `{"data":[],"pagination":{"limit":25,"offset":0,"total":0}}`, string(raw))
}

func TestDetailedContactsPropagatesLIDStoreErrors(t *testing.T) {
	pn := types.NewJID("628123456789", types.DefaultUserServer)
	storeError := errors.New("lid store unavailable")
	_, err := detailedRows(t.Context(),
		&chatContactStoreStub{contacts: map[types.JID]types.ContactInfo{pn: {PushName: "Ali"}}},
		&pnLIDMapperStub{err: storeError})
	require.ErrorIs(t, err, storeError)
}

func TestDetailedContactsPropagatesContactStoreError(t *testing.T) {
	_, err := detailedRows(context.Background(), failingContactLister{}, nil)
	assert.Error(t, err, "a contact store failure must not look like an empty contact list")
}

func TestMyListContactsDetailedJSONOmitsEmptyOptionalFields(t *testing.T) {
	pn := types.NewJID("628123456789", types.DefaultUserServer)
	rows, err := detailedRows(t.Context(), &chatContactStoreStub{contacts: map[types.JID]types.ContactInfo{pn: {PushName: "Ali"}}}, nil)
	require.NoError(t, err)
	raw, err := json.Marshal(rows)
	require.NoError(t, err)
	assert.JSONEq(t, `[{"jid":"628123456789@s.whatsapp.net","push_name":"Ali"}]`, string(raw))
}

func TestMyListContactsDetailedRequiresTheDeviceClient(t *testing.T) {
	ctx := whatsapp.ContextWithDevice(context.Background(), whatsapp.NewDeviceInstance("device-a", nil, nil))
	_, err := NewUserService(nil).(domainUser.IUserContactsDetailed).MyListContactsDetailed(ctx, pagination.Request{})
	assert.ErrorIs(t, err, pkgError.ErrWaCLI)
}

func TestContactsMergeOnlyVerifiedAliases(t *testing.T) {
	pn := types.NewJID("61", types.DefaultUserServer)
	lid := types.NewJID("112", types.HiddenUserServer)
	unmapped := types.NewJID("61", types.HiddenUserServer)
	group := types.NewJID("11", types.GroupServer)
	contacts := &chatContactStoreStub{contacts: map[types.JID]types.ContactInfo{
		pn: {FullName: "Saved", PushName: " "}, lid: {FullName: "Alternate", PushName: "Nickname", BusinessName: "Company"},
		unmapped: {PushName: "Saved"}, group: {FullName: "Team chat"},
	}}
	service := contactListFixture(contacts, &pnLIDMapperStub{lids: map[types.JID]types.JID{pn: lid}})
	basic, err := service.MyListContacts(t.Context(), pagination.Request{})
	require.NoError(t, err)
	require.Equal(t, 3, basic.Pagination.Total)
	require.Equal(t, []domainUser.MyListContactsResponseData{
		{JID: group, Name: "Team chat"}, {JID: unmapped, Name: "Saved"}, {JID: pn, Name: "Saved"},
	}, basic.Data)
	detail, err := service.MyListContactsDetailed(t.Context(), pagination.Request{})
	require.NoError(t, err)
	require.Equal(t, 2, detail.Pagination.Total)
	require.Equal(t, []domainUser.MyListContactsDetailedData{
		{JID: unmapped.String(), PushName: "Saved"},
		{JID: pn.String(), LID: lid.String(), FullName: "Saved", PushName: "Nickname", BusinessName: "Company"},
	}, detail.Data)
}

func TestContactsKeepAmbiguousMappingsSeparate(t *testing.T) {
	first := types.NewJID("1", types.DefaultUserServer)
	second := types.NewJID("2", types.DefaultUserServer)
	lid := types.NewJID("3", types.HiddenUserServer)
	contacts := &chatContactStoreStub{contacts: map[types.JID]types.ContactInfo{first: {}, second: {}, lid: {PushName: "Independent"}}}
	rows, err := detailedRows(t.Context(), contacts, &pnLIDMapperStub{lids: map[types.JID]types.JID{first: lid, second: lid}})
	require.NoError(t, err)
	require.Equal(t, []domainUser.MyListContactsDetailedData{{JID: first.String()}, {JID: second.String()}, {JID: lid.String(), PushName: "Independent"}}, rows)
}

func TestContactsBatchAliasesBeforeComputingTotal(t *testing.T) {
	contacts := &chatContactStoreStub{contacts: make(map[types.JID]types.ContactInfo)}
	lids := &pnLIDMapperStub{lids: make(map[types.JID]types.JID)}
	for i := 0; i < 501; i++ {
		pn := types.NewJID(fmt.Sprintf("62%04d", i), types.DefaultUserServer)
		lid := types.NewJID(fmt.Sprintf("99%04d", i), types.HiddenUserServer)
		contacts.contacts[pn] = types.ContactInfo{}
		contacts.contacts[lid] = types.ContactInfo{}
		lids.lids[pn] = lid
	}
	page, err := contactListFixture(contacts, lids).MyListContactsDetailed(t.Context(), pagination.Request{Offset: 500})
	require.NoError(t, err)
	require.Equal(t, []int{500, 1}, lids.batchSizes)
	require.Equal(t, 501, page.Pagination.Total)
	require.Equal(t, []domainUser.MyListContactsDetailedData{{JID: "620500@s.whatsapp.net", LID: "990500@lid"}}, page.Data)
}

func TestBasicContactsWithoutLIDRowsSkipAliasLookup(t *testing.T) {
	pn := types.NewJID("628123", types.DefaultUserServer)
	svc := contactListFixture(&chatContactStoreStub{contacts: map[types.JID]types.ContactInfo{pn: {PushName: "Ali"}}}, &pnLIDMapperStub{err: errors.New("unexpected lookup")})
	page, err := svc.MyListContacts(t.Context(), pagination.Request{})
	require.NoError(t, err)
	require.Equal(t, []domainUser.MyListContactsResponseData{{JID: pn, Name: "Ali"}}, page.Data)
}
