package usecase

import (
	"context"
	"sort"
	"strings"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"
	domainUser "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/user"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/validations"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

func fetchBlocklist(ctx context.Context) (*types.Blocklist, error) {
	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return nil, pkgError.ErrWaCLI
	}
	utils.MustLogin(client)
	return client.GetBlocklist(ctx, "")
}

func (service serviceUser) MyBlocklist(ctx context.Context, request pagination.Request) (domainUser.MyBlocklistResponse, error) {
	if err := validations.ValidatePage(&request.Limit, request.Offset); err != nil {
		return domainUser.MyBlocklistResponse{}, err
	}
	list, err := service.getBlocklist(ctx)
	if err != nil {
		return domainUser.MyBlocklistResponse{}, err
	}
	return pagination.Slice(blocklistContacts(list), request.Limit, request.Offset), nil
}

func blocklistContacts(list *types.Blocklist) []domainUser.BlocklistItem {
	if list == nil {
		return nil
	}
	fallbackPNs := make(map[types.JID]types.JID)
	activePNs := make(map[types.JID]types.JID)
	activeLIDs := make(map[types.JID]types.JID)
	for _, item := range list.Items {
		jid, pn := item.LID.ToNonAD(), item.PN.ToNonAD()
		if !pn.IsEmpty() {
			// parseBlocklist treats only active LID/PN pairs as a mapping.
			if item.Active && jid.Server == types.HiddenUserServer && pn.Server == types.DefaultUserServer {
				recordUniqueAlias(activeLIDs, pn, jid)
				recordUniqueAlias(activePNs, jid, pn)
			} else {
				recordUniqueAlias(fallbackPNs, jid, pn)
			}
		}
	}

	active := make(map[types.JID]bool, len(list.Items))
	for _, item := range list.Items {
		jid := item.LID.ToNonAD()
		if lid := activeLIDs[jid]; !lid.IsEmpty() && activePNs[lid] == jid {
			jid = lid
		}
		active[jid] = active[jid] || item.Active
	}
	rows := make([]domainUser.BlocklistItem, 0, len(active))
	for jid, isActive := range active {
		pn, hasActivePair := activePNs[jid]
		if !hasActivePair {
			pn = fallbackPNs[jid]
		}
		rows = append(rows, blocklistRow(types.BlocklistItem{LID: jid, PN: pn, Active: isActive}))
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].LID < rows[j].LID })
	return rows
}

func (service serviceUser) Block(ctx context.Context, request domainUser.BlockRequest) (domainUser.BlocklistResponse, error) {
	return service.updateBlocklist(ctx, request, events.BlocklistChangeActionBlock)
}

func (service serviceUser) Unblock(ctx context.Context, request domainUser.BlockRequest) (domainUser.BlocklistResponse, error) {
	return service.updateBlocklist(ctx, request, events.BlocklistChangeActionUnblock)
}

func (service serviceUser) updateBlocklist(ctx context.Context, request domainUser.BlockRequest, action events.BlocklistChangeAction) (response domainUser.BlocklistResponse, err error) {
	if err = validations.ValidateBlock(ctx, request); err != nil {
		return response, err
	}
	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return response, pkgError.ErrWaCLI
	}

	var jid types.JID
	if lid, ok := strings.CutSuffix(request.Phone, "@lid"); ok {
		utils.MustLogin(client)
		jid = types.NewJID(lid, types.HiddenUserServer)
	} else {
		jid, err = utils.ValidateJidWithLogin(client, request.Phone)
		if err != nil {
			return response, err
		}
	}

	list, err := client.UpdateBlocklist(ctx, jid, action, "")
	if err != nil {
		return response, err
	}
	return toBlocklistResponse(list), nil
}

func toBlocklistResponse(list *types.Blocklist) domainUser.BlocklistResponse {
	response := domainUser.BlocklistResponse{Data: []domainUser.BlocklistItem{}}
	if list == nil {
		return response
	}
	for _, item := range list.Items {
		response.Data = append(response.Data, blocklistRow(item))
	}
	return response
}

func blocklistRow(item types.BlocklistItem) domainUser.BlocklistItem {
	row := domainUser.BlocklistItem{LID: item.LID.String()}
	// whatsmeow also returns false when the server omits the active attribute.
	if item.Active {
		row.Active = new(true)
	}
	if !item.PN.IsEmpty() {
		row.PN = item.PN.String()
	}
	return row
}
