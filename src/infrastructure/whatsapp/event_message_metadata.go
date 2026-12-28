package whatsapp

import (
	"context"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
)

// addMessageMetadataFields adds conversion attribution, media metadata,
// interactive replies and the message's own ContextInfo counters
// to a regular message payload. Absent values are omitted rather than sent
// empty.
func addMessageMetadataFields(ctx context.Context, client *whatsmeow.Client, msg *waE2E.Message, payload map[string]any) {
	if conversion := utils.ExtractConversion(msg); conversion != nil {
		payload["conversion"] = conversion
	}

	if mediaInfo := utils.ExtractMediaMetadata(msg); mediaInfo != nil {
		payload["media_info"] = mediaInfo
	}

	if reply := utils.ExtractInteractiveReply(msg); reply != nil {
		payload["interactive_reply"] = reply
		if _, hasBody := payload["body"]; !hasBody {
			if title, _ := reply["title"].(string); title != "" {
				payload["body"] = title
			}
		}
	}

	ci := utils.ExtractContextInfo(utils.UnwrapMessage(msg))
	if ci == nil {
		return
	}

	if score := ci.GetForwardingScore(); score != 0 {
		payload["forwarding_score"] = score
	}

	if mentions := normalizeMentionedJIDs(ctx, client, ci.GetMentionedJID()); len(mentions) > 0 {
		payload["mentioned_jids"] = mentions
	}

	if expiration := ci.GetExpiration(); expiration != 0 {
		payload["expiration"] = expiration
	}
}

// Project only the fields we deliver. Embedded ContextInfo can include a
// quoted message with its own media keys. Keep explicit zeroes, e.g. latitude.
func putWebhookField[T any](fields map[string]any, key string, value *T) {
	if value != nil {
		fields[key] = *value
	}
}

func webhookCoordinates(lat, lon *float64, accuracy *uint32, speed *float32, heading *uint32) map[string]any {
	fields := make(map[string]any)
	putWebhookField(fields, "latitude", lat)
	putWebhookField(fields, "longitude", lon)
	putWebhookField(fields, "accuracy_in_meters", accuracy)
	putWebhookField(fields, "speed_in_mps", speed)
	putWebhookField(fields, "degrees_clockwise_from_magnetic_north", heading)
	return fields
}

func buildWebhookList(list *waE2E.ListMessage) map[string]any {
	fields := make(map[string]any)
	putWebhookField(fields, "title", list.Title)
	putWebhookField(fields, "description", list.Description)
	putWebhookField(fields, "button_text", list.ButtonText)
	putWebhookField(fields, "footer_text", list.FooterText)
	if list.ListType != nil {
		fields["list_type"] = int32(list.GetListType())
	}
	if len(list.Sections) > 0 {
		sections := make([]map[string]any, 0, len(list.Sections))
		for _, section := range list.Sections {
			rows := make([]utils.BusinessButtonRow, 0, len(section.GetRows()))
			for _, row := range section.GetRows() {
				rows = append(rows, utils.BusinessButtonRow{ID: row.GetRowID(), Title: row.GetTitle(), Description: row.GetDescription()})
			}
			sections = append(sections, map[string]any{"title": section.GetTitle(), "rows": rows})
		}
		fields["sections"] = sections
	}
	if info := list.GetProductListInfo(); info != nil {
		products := make(map[string]any)
		putWebhookField(products, "business_owner_jid", info.BusinessOwnerJID)
		if header := info.GetHeaderImage(); header != nil {
			putWebhookField(products, "header_product_id", header.ProductID)
		}
		sections := make([]map[string]any, 0, len(info.ProductSections))
		for _, section := range info.ProductSections {
			ids := make([]string, 0, len(section.GetProducts()))
			for _, product := range section.GetProducts() {
				ids = append(ids, product.GetProductID())
			}
			sections = append(sections, map[string]any{"title": section.GetTitle(), "product_ids": ids})
		}
		products["product_sections"] = sections
		fields["product_list_info"] = products
	}
	return fields
}

func normalizeMentionedJIDs(ctx context.Context, client *whatsmeow.Client, mentions []string) []string {
	canResolve := client != nil && client.Store != nil && client.Store.LIDs != nil
	var normalized []string
	for _, mention := range mentions {
		if mention == "" {
			continue
		}
		if canResolve {
			if jid, err := types.ParseJID(mention); err == nil && jid.Server == types.HiddenUserServer {
				if resolved := NormalizeJIDFromLID(ctx, jid, client); resolved != jid {
					mention = resolved.ToNonAD().String()
				}
			}
		}
		normalized = append(normalized, mention)
	}
	return normalized
}
