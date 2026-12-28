package usecase

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"
	domainUser "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/user"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/validations"
	"go.mau.fi/whatsmeow/types"
)

type contactLister interface {
	GetAllContacts(context.Context) (map[types.JID]types.ContactInfo, error)
}

type pnLIDMapper interface {
	GetManyLIDsForPNs(context.Context, []types.JID) (map[types.JID]types.JID, error)
}

func deviceContactStores(ctx context.Context) (contactLister, pnLIDMapper, error) {
	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return nil, nil, pkgError.ErrWaCLI
	}
	utils.MustLogin(client)
	return client.Store.Contacts, client.Store.LIDs, nil
}

type contactRow struct {
	jid, lid types.JID
	info     types.ContactInfo
}

func (service serviceUser) MyListContacts(ctx context.Context, request pagination.Request) (response domainUser.MyListContactsResponse, err error) {
	page, err := service.contactPage(ctx, request, false)
	if err != nil {
		return response, err
	}
	response.Pagination = page.Pagination
	response.Data = make([]domainUser.MyListContactsResponseData, 0, len(page.Data))
	for _, row := range page.Data {
		response.Data = append(response.Data, domainUser.MyListContactsResponseData{JID: row.jid, Name: contactInfoDisplayName(row.info)})
	}
	return response, nil
}

func (service serviceUser) MyListContactsDetailed(ctx context.Context, request pagination.Request) (response domainUser.MyListContactsDetailedResponse, err error) {
	page, err := service.contactPage(ctx, request, true)
	if err != nil {
		return response, err
	}
	response.Pagination = page.Pagination
	response.Data = make([]domainUser.MyListContactsDetailedData, 0, len(page.Data))
	for _, row := range page.Data {
		response.Data = append(response.Data, domainUser.MyListContactsDetailedData{
			JID:          row.jid.String(),
			LID:          row.lid.String(),
			FullName:     nonBlank(row.info.FullName),
			FirstName:    nonBlank(row.info.FirstName),
			PushName:     nonBlank(row.info.PushName),
			BusinessName: nonBlank(row.info.BusinessName),
		})
	}
	return response, nil
}

func (service serviceUser) contactPage(ctx context.Context, request pagination.Request, peopleOnly bool) (pagination.Page[contactRow], error) {
	if err := validations.ValidatePage(&request.Limit, request.Offset); err != nil {
		return pagination.Page[contactRow]{}, err
	}
	contacts, lids, err := service.contactStores(ctx)
	if err != nil {
		return pagination.Page[contactRow]{}, err
	}
	all, err := contacts.GetAllContacts(ctx)
	if err != nil {
		return pagination.Page[contactRow]{}, err
	}
	chosen := make(map[types.JID]contactRow, len(all))
	hasLID := false
	for key, info := range all {
		jid := key.ToNonAD()
		if jid.Server == types.HiddenUserServer {
			hasLID = true
		}
		// Prefer the bare store key, then the lowest device/agent pair.
		current, ok := chosen[jid]
		if !ok || key.Device < current.jid.Device || (key.Device == current.jid.Device && key.RawAgent < current.jid.RawAgent) {
			chosen[jid] = contactRow{jid: key, info: info}
		}
	}
	if peopleOnly || hasLID {
		if err := mergeContactAliases(ctx, chosen, lids); err != nil {
			return pagination.Page[contactRow]{}, err
		}
	}
	rows := make([]contactRow, 0, len(chosen))
	for jid, row := range chosen {
		if peopleOnly && ((jid.Server != types.DefaultUserServer && jid.Server != types.HiddenUserServer) || jid.IsBot()) {
			continue
		}
		row.jid = jid
		rows = append(rows, row)
	}
	slices.SortFunc(rows, func(a, b contactRow) int { return cmp.Compare(a.jid.String(), b.jid.String()) })
	return pagination.Slice(rows, request.Limit, request.Offset), nil
}

// recordUniqueAlias marks conflicting mappings with EmptyJID so input order cannot pick a winner.
func recordUniqueAlias(aliases map[types.JID]types.JID, key, value types.JID) {
	if previous, ok := aliases[key]; ok && previous != value {
		aliases[key] = types.EmptyJID
	} else {
		aliases[key] = value
	}
}

func mergeContactAliases(ctx context.Context, contacts map[types.JID]contactRow, lids pnLIDMapper) error {
	if lids == nil {
		return nil
	}
	var phones []types.JID
	for jid := range contacts {
		if jid.Server == types.DefaultUserServer {
			phones = append(phones, jid)
		}
	}
	// whatsmeow binds each uncached phone as a separate SQLite parameter.
	owners := make(map[types.JID]types.JID)
	for batch := range slices.Chunk(phones, 500) {
		aliases, err := lids.GetManyLIDsForPNs(ctx, batch)
		if err != nil {
			return err
		}
		for pn, alias := range aliases {
			lid := alias.ToNonAD()
			if lid.User == "" || lid.Server != types.HiddenUserServer {
				continue
			}
			recordUniqueAlias(owners, lid, pn)
		}
	}
	for lid, pn := range owners {
		row, ok := contacts[pn]
		if pn.IsEmpty() || !ok {
			continue
		}
		row.lid = lid
		if alternate, ok := contacts[lid]; ok {
			row.info.FullName = cmp.Or(nonBlank(row.info.FullName), alternate.info.FullName)
			row.info.FirstName = cmp.Or(nonBlank(row.info.FirstName), alternate.info.FirstName)
			row.info.PushName = cmp.Or(nonBlank(row.info.PushName), alternate.info.PushName)
			row.info.BusinessName = cmp.Or(nonBlank(row.info.BusinessName), alternate.info.BusinessName)
			delete(contacts, lid)
		}
		contacts[pn] = row
	}
	return nil
}

func nonBlank(value string) string {
	if strings.TrimSpace(value) == "" {
		return ""
	}
	return value
}
