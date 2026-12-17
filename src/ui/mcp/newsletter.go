package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"strings"

	domainNewsletter "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/newsletter"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"
	mcpg "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

type NewsletterHandler struct {
	newsletterService domainNewsletter.INewsletterUsecase
	resolver          deviceResolver
}

func InitMcpNewsletter(newsletterService domainNewsletter.INewsletterUsecase, resolver deviceResolver) *NewsletterHandler {
	return &NewsletterHandler{newsletterService: newsletterService, resolver: resolver}
}

func (h *NewsletterHandler) AddNewsletterTools(mcpServer *server.MCPServer) {
	tool := mcpg.NewTool("whatsapp_newsletter",
		mcpg.WithDescription("WhatsApp Channels (newsletters): follow, unfollow, create (a channel owned by this account), mute/unmute (notifications), info (by JID or invite link, invite works without following), directory (search/browse public channels), messages (history with view/forward/reaction counts, paginate with before), message_updates (counters only), live_updates_subscribe/live_updates_unsubscribe/live_updates_list (auto-renewed live counter updates delivered as newsletter.message webhooks)."),
		mcpg.WithTitleAnnotation("Channels"),
		mcpg.WithReadOnlyHintAnnotation(false),
		mcpg.WithDestructiveHintAnnotation(false),
		mcpg.WithIdempotentHintAnnotation(false),
		mcpg.WithRawInputSchema(json.RawMessage(newsletterSchema)),
	)
	mcpServer.AddTool(tool, h.handleNewsletter)
}

func (h *NewsletterHandler) handleNewsletter(ctx context.Context, request mcpg.CallToolRequest) (*mcpg.CallToolResult, error) {
	ctx, _, err := resolveDeviceContext(ctx, request, h.resolver)
	if err != nil {
		return mcpg.NewToolResultError(err.Error()), nil
	}

	action, err := request.RequireString("action")
	if err != nil {
		return mcpg.NewToolResultError(err.Error()), nil
	}

	newsletterID := strings.TrimSpace(request.GetString("newsletter_id", ""))

	switch action {
	case "follow":
		if err := h.newsletterService.Follow(ctx, domainNewsletter.FollowRequest{NewsletterID: newsletterID}); err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultText(fmt.Sprintf("Followed newsletter %s", newsletterID)), nil
	case "unfollow":
		if err := h.newsletterService.Unfollow(ctx, domainNewsletter.UnfollowRequest{NewsletterID: newsletterID}); err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultText(fmt.Sprintf("Unfollowed newsletter %s", newsletterID)), nil
	case "create":
		resp, err := h.newsletterService.Create(ctx, domainNewsletter.CreateRequest{
			Name:        request.GetString("name", ""),
			Description: request.GetString("description", ""),
		})
		if err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultStructured(resp, fmt.Sprintf("Created newsletter %s", resp.ID)), nil
	case "mute", "unmute":
		mute := action == "mute"
		if err := h.newsletterService.SetMute(ctx, domainNewsletter.MuteRequest{NewsletterID: newsletterID}, mute); err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		verb := "Muted"
		if !mute {
			verb = "Unmuted"
		}
		return mcpg.NewToolResultText(fmt.Sprintf("%s newsletter %s", verb, newsletterID)), nil
	case "info":
		resp, err := h.newsletterService.GetInfo(ctx, domainNewsletter.GetInfoRequest{
			NewsletterID: newsletterID,
			Invite:       strings.TrimSpace(request.GetString("invite", "")),
		})
		if err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultStructuredOnly(resp), nil
	case "directory":
		resp, err := h.newsletterService.Directory(ctx, domainNewsletter.DirectoryRequest{
			View:         request.GetString("view", ""),
			SearchText:   request.GetString("search_text", ""),
			CountryCodes: request.GetStringSlice("country_codes", nil),
			Categories:   request.GetStringSlice("categories", nil),
			Limit:        request.GetInt("limit", 0),
			Cursor:       request.GetString("cursor", ""),
		})
		if err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultStructuredOnly(resp), nil
	case "messages":
		resp, err := h.newsletterService.GetMessages(ctx, domainNewsletter.GetMessagesRequest{
			NewsletterID: newsletterID,
			Count:        request.GetInt("count", 0),
			Before:       request.GetInt("before", 0),
		})
		if err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultStructuredOnly(resp), nil
	case "message_updates":
		since, err := newsletterUpdateSince(request)
		if err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		resp, err := h.newsletterService.GetMessageUpdates(ctx, domainNewsletter.GetMessageUpdatesRequest{
			NewsletterID: newsletterID,
			Count:        request.GetInt("count", 0),
			After:        request.GetInt("after", 0),
			Since:        since,
		})
		if err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultStructuredOnly(resp), nil
	case "live_updates_subscribe":
		resp, err := h.newsletterService.SubscribeLiveUpdates(ctx, domainNewsletter.LiveUpdatesRequest{NewsletterID: newsletterID})
		if err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultStructured(resp, fmt.Sprintf("Subscribed to live updates of %s (renewed automatically, current grant %ds)", newsletterID, resp.DurationSeconds)), nil
	case "live_updates_unsubscribe":
		if err := h.newsletterService.UnsubscribeLiveUpdates(ctx, domainNewsletter.LiveUpdatesRequest{NewsletterID: newsletterID}); err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultText(fmt.Sprintf("Stopped renewing live updates of %s", newsletterID)), nil
	case "live_updates_list":
		resp, err := h.newsletterService.ListLiveUpdates(ctx, pagination.Request{
			Limit:  request.GetInt("limit", 0),
			Offset: request.GetInt("offset", 0),
		})
		if err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultStructuredOnly(resp), nil
	default:
		return mcpg.NewToolResultError(fmt.Sprintf("unknown newsletter action: %s", action)), nil
	}
}

// Unix seconds are int64 even on the 32-bit builds where mcp-go's GetInt is narrower.
func newsletterUpdateSince(request mcpg.CallToolRequest) (int64, error) {
	var args struct {
		Since json.Number `json:"since"`
	}
	if err := request.BindArguments(&args); err != nil {
		return 0, err
	}
	if args.Since == "" {
		return 0, nil
	}
	if since, err := args.Since.Int64(); err == nil {
		return since, nil
	}

	// JSON Schema also accepts integral decimal and exponent notation.
	approx, err := args.Since.Float64()
	if err == nil && approx == 0 {
		mantissa, _, _ := strings.Cut(strings.ToLower(args.Since.String()), "e")
		if strings.Trim(mantissa, "-0.") == "" {
			return 0, nil
		}
	}
	if err == nil && approx >= 1 && approx <= math.MaxInt64 && len(args.Since) <= 64 {
		if value, ok := new(big.Rat).SetString(args.Since.String()); ok && value.IsInt() && value.Num().IsInt64() {
			return value.Num().Int64(), nil
		}
	}
	return 0, fmt.Errorf("since must be a nonnegative 64-bit integer")
}
