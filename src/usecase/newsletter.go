package usecase

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	domainNewsletter "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/newsletter"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/validations"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
)

type newsletterMessageClient interface {
	GetNewsletterMessages(context.Context, types.JID, *whatsmeow.GetNewsletterMessagesParams) ([]*types.NewsletterMessage, error)
	GetNewsletterMessageUpdates(context.Context, types.JID, *whatsmeow.GetNewsletterUpdatesParams) ([]*types.NewsletterMessage, error)
}

func deviceNewsletterMessageClient(ctx context.Context, newsletterID string) (newsletterMessageClient, types.JID, error) {
	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return nil, types.EmptyJID, pkgError.ErrWaCLI
	}
	jid, err := utils.ValidateJidWithLogin(client, newsletterID)
	if err != nil {
		return nil, types.EmptyJID, err
	}
	return client, jid, nil
}

type serviceNewsletter struct {
	messageClient   func(context.Context, string) (newsletterMessageClient, types.JID, error)
	directoryClient func(context.Context) (newsletterMexClient, error)
	listLiveUpdates func(deviceID string) []whatsapp.LiveUpdatesStatus
}

func NewNewsletterService() domainNewsletter.INewsletterUsecase {
	return &serviceNewsletter{
		messageClient:   deviceNewsletterMessageClient,
		directoryClient: deviceDirectoryClient,
		listLiveUpdates: whatsapp.ListNewsletterLiveUpdates,
	}
}

func (service serviceNewsletter) Follow(ctx context.Context, request domainNewsletter.FollowRequest) (err error) {
	if err = validations.ValidateFollowNewsletter(ctx, request); err != nil {
		return err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return pkgError.ErrWaCLI
	}

	JID, err := utils.ValidateJidWithLogin(client, request.NewsletterID)
	if err != nil {
		return err
	}

	return client.FollowNewsletter(ctx, JID)
}

func (service serviceNewsletter) Unfollow(ctx context.Context, request domainNewsletter.UnfollowRequest) (err error) {
	if err = validations.ValidateUnfollowNewsletter(ctx, request); err != nil {
		return err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return pkgError.ErrWaCLI
	}

	JID, err := utils.ValidateJidWithLogin(client, request.NewsletterID)
	if err != nil {
		return err
	}

	return client.UnfollowNewsletter(ctx, JID)
}

func (service serviceNewsletter) Create(ctx context.Context, request domainNewsletter.CreateRequest) (response domainNewsletter.Metadata, err error) {
	request.Name = strings.TrimSpace(request.Name)
	request.Description = strings.TrimSpace(request.Description)
	if err = validations.ValidateCreateNewsletter(ctx, request); err != nil {
		return response, err
	}
	client := whatsapp.ClientFromContext(ctx)
	if err = utils.CheckLogin(client); err != nil {
		return response, err
	}
	metadata, err := client.CreateNewsletter(ctx, whatsmeow.CreateNewsletterParams{
		Name:        request.Name,
		Description: request.Description,
	})
	if err != nil {
		return response, err
	}
	if metadata == nil {
		return response, fmt.Errorf("WhatsApp did not return the created channel")
	}
	return newsletterMetadata(metadata), nil
}

func (service serviceNewsletter) SetMute(ctx context.Context, request domainNewsletter.MuteRequest, mute bool) error {
	if err := validations.ValidateMuteNewsletter(ctx, request); err != nil {
		return err
	}
	client := whatsapp.ClientFromContext(ctx)
	jid, err := utils.ValidateJidWithLoginContext(ctx, client, request.NewsletterID)
	if err != nil {
		return err
	}
	return client.NewsletterToggleMute(ctx, jid, mute)
}

func (service serviceNewsletter) GetInfo(ctx context.Context, request domainNewsletter.GetInfoRequest) (response domainNewsletter.Metadata, err error) {
	if err = validations.ValidateGetNewsletterInfo(ctx, request); err != nil {
		return response, err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return response, pkgError.ErrWaCLI
	}

	var metadata *types.NewsletterMetadata
	if invite := strings.TrimSpace(request.Invite); invite != "" {
		utils.MustLogin(client)
		metadata, err = client.GetNewsletterInfoWithInvite(ctx, invite)
	} else {
		var JID types.JID
		JID, err = utils.ValidateJidWithLogin(client, request.NewsletterID)
		if err != nil {
			return response, err
		}
		metadata, err = client.GetNewsletterInfo(ctx, JID)
		if err != nil {
			// WhatsApp refuses viewer metadata (405) for channels the account
			// does not follow; the public metadata is still available.
			metadata, err = fetchNewsletterInfoWithoutViewer(ctx, newsletterMexClientOf(client), JID)
		}
	}
	if err != nil {
		return response, err
	}
	if metadata == nil {
		return response, fmt.Errorf("newsletter not found")
	}

	return newsletterMetadata(metadata), nil
}

func newsletterMetadata(m *types.NewsletterMetadata) domainNewsletter.Metadata {
	thread := &m.ThreadMeta
	out := domainNewsletter.Metadata{ID: m.ID.String()}
	out.State.Type = string(m.State.Type)
	if v := m.ViewerMeta; v != nil {
		out.ViewerMeta = &domainNewsletter.ViewerMetadata{Mute: string(v.Mute), Role: string(v.Role)}
	}

	// WhatsApp uses Unix seconds for creation and microseconds for edits.
	// Missing timestamps are encoded as "0" in both cases.
	if !thread.CreationTime.IsZero() {
		out.ThreadMeta.CreationTime = thread.CreationTime.Unix()
	}
	out.ThreadMeta.InviteCode = thread.InviteCode
	out.ThreadMeta.Name = newsletterText(thread.Name)
	out.ThreadMeta.Description = newsletterText(thread.Description)
	out.ThreadMeta.SubscriberCount = thread.SubscriberCount
	out.ThreadMeta.VerificationState = string(thread.VerificationState)
	out.ThreadMeta.Picture = (*domainNewsletter.Picture)(thread.Picture)
	out.ThreadMeta.Preview = domainNewsletter.Picture(thread.Preview)
	out.ThreadMeta.Settings.ReactionCodes.Value = string(thread.Settings.ReactionCodes.Value)
	return out
}

func newsletterText(text types.NewsletterText) domainNewsletter.Text {
	out := domainNewsletter.Text{ID: text.ID, Text: text.Text}
	if !text.UpdateTime.IsZero() {
		out.UpdateTime = text.UpdateTime.UnixMicro()
	}
	return out
}

func (service serviceNewsletter) GetMessages(ctx context.Context, request domainNewsletter.GetMessagesRequest) (response domainNewsletter.GetMessagesResponse, err error) {
	if err = validations.ValidateGetNewsletterMessages(ctx, &request); err != nil {
		return response, err
	}

	client, jid, err := service.messageClient(ctx, request.NewsletterID)
	if err != nil {
		return response, err
	}

	params := &whatsmeow.GetNewsletterMessagesParams{
		Count:  request.Count,
		Before: request.Before,
	}

	messages, err := client.GetNewsletterMessages(ctx, jid, params)
	if err != nil {
		return response, err
	}

	return newsletterMessagePage(messages, request.Count, request.Before, 0)
}

func (service serviceNewsletter) GetMessageUpdates(ctx context.Context, request domainNewsletter.GetMessageUpdatesRequest) (response domainNewsletter.GetMessagesResponse, err error) {
	if err = validations.ValidateGetNewsletterMessageUpdates(ctx, &request); err != nil {
		return response, err
	}

	client, jid, err := service.messageClient(ctx, request.NewsletterID)
	if err != nil {
		return response, err
	}

	params := &whatsmeow.GetNewsletterUpdatesParams{
		Count: request.Count,
		After: request.After,
	}
	if request.Since > 0 {
		params.Since = time.Unix(request.Since, 0)
	}

	messages, err := client.GetNewsletterMessageUpdates(ctx, jid, params)
	if err != nil {
		return response, err
	}

	return newsletterMessagePage(messages, request.Count, 0, request.After)
}

func (service serviceNewsletter) SubscribeLiveUpdates(ctx context.Context, request domainNewsletter.LiveUpdatesRequest) (response domainNewsletter.LiveUpdatesSubscription, err error) {
	if err = validations.ValidateNewsletterLiveUpdates(ctx, request); err != nil {
		return response, err
	}

	instance, err := liveUpdatesDevice(ctx)
	if err != nil {
		return response, err
	}

	JID, err := utils.ValidateJidWithLogin(instance.GetClient(), request.NewsletterID)
	if err != nil {
		return response, err
	}

	status, err := whatsapp.SubscribeNewsletterLiveUpdates(ctx, instance, JID)
	if err != nil {
		return response, err
	}

	return liveUpdatesStatusToDomain(status), nil
}

func (service serviceNewsletter) UnsubscribeLiveUpdates(ctx context.Context, request domainNewsletter.LiveUpdatesRequest) (err error) {
	if err = validations.ValidateNewsletterLiveUpdates(ctx, request); err != nil {
		return err
	}

	instance, err := liveUpdatesDevice(ctx)
	if err != nil {
		return err
	}

	JID, err := types.ParseJID(request.NewsletterID)
	if err != nil {
		return pkgError.ValidationError("newsletter_id: invalid JID.")
	}

	if !whatsapp.UnsubscribeNewsletterLiveUpdates(instance.ID(), JID) {
		return pkgError.ValidationError(fmt.Sprintf("newsletter_id: no live updates subscription for %s.", JID))
	}
	return nil
}

func (service serviceNewsletter) ListLiveUpdates(ctx context.Context, request pagination.Request) (response domainNewsletter.ListLiveUpdatesResponse, err error) {
	if err = validations.ValidatePage(&request.Limit, request.Offset); err != nil {
		return response, err
	}
	instance, err := liveUpdatesDevice(ctx)
	if err != nil {
		return response, err
	}

	page := pagination.Slice(service.listLiveUpdates(instance.ID()), request.Limit, request.Offset)
	response.Pagination = page.Pagination
	response.Data = make([]domainNewsletter.LiveUpdatesSubscription, 0, len(page.Data))
	for _, status := range page.Data {
		response.Data = append(response.Data, liveUpdatesStatusToDomain(status))
	}
	return response, nil
}

// liveUpdatesDevice requires an explicit device: subscriptions are renewed in
// the background per device, so the global-client fallback cannot be used.
func liveUpdatesDevice(ctx context.Context) (*whatsapp.DeviceInstance, error) {
	instance, ok := whatsapp.DeviceFromContext(ctx)
	if !ok || instance == nil || instance.GetClient() == nil {
		return nil, pkgError.ErrWaCLI
	}
	return instance, nil
}

func liveUpdatesStatusToDomain(status whatsapp.LiveUpdatesStatus) domainNewsletter.LiveUpdatesSubscription {
	return domainNewsletter.LiveUpdatesSubscription{
		NewsletterID:    status.NewsletterJID.String(),
		DurationSeconds: int(status.Duration / time.Second),
		ExpiresAt:       formatTimestamp(status.ExpiresAt),
		RenewedAt:       formatTimestamp(status.RenewedAt),
		LastError:       status.LastError,
	}
}

// The upstream response contains server IDs but no next-page token or end flag.
// Keep its row order and use the outermost ID, even on a short, nonempty page.
func newsletterMessagePage(messages []*types.NewsletterMessage, count, before, after int) (domainNewsletter.GetMessagesResponse, error) {
	var page domainNewsletter.GetMessagesResponse
	if len(messages) > count {
		return page, fmt.Errorf("newsletter response exceeds requested count %d", count)
	}
	seen := make(map[int]struct{}, len(messages))
	for _, message := range messages {
		if message == nil || message.MessageServerID <= 0 {
			return domainNewsletter.GetMessagesResponse{}, fmt.Errorf("newsletter response contains a message without a positive server_id")
		}
		id := message.MessageServerID
		if (before > 0 && id >= before) || (after > 0 && id <= after) {
			return domainNewsletter.GetMessagesResponse{}, fmt.Errorf("newsletter server_id %d falls outside the requested page", id)
		}
		if _, exists := seen[id]; exists {
			return domainNewsletter.GetMessagesResponse{}, fmt.Errorf("duplicate newsletter server_id %d", id)
		}
		seen[id] = struct{}{}
		if after > 0 {
			page.NextAfter = max(page.NextAfter, id)
		} else if page.NextBefore == 0 || id < page.NextBefore {
			page.NextBefore = id
		}
	}
	page.Data = newsletterMessagesToDomain(messages)
	return page, nil
}

func newsletterMessagesToDomain(messages []*types.NewsletterMessage) []domainNewsletter.Message {
	result := make([]domainNewsletter.Message, 0, len(messages))
	for _, msg := range messages {
		if msg == nil {
			continue
		}
		// Counter updates carry a server ID but can omit the message ID, type,
		// and timestamp. Leave missing timestamps empty.
		timestamp := ""
		if !msg.Timestamp.IsZero() {
			timestamp = formatTimestamp(msg.Timestamp)
		}
		result = append(result, domainNewsletter.Message{
			ServerID:       int(msg.MessageServerID),
			MessageID:      string(msg.MessageID),
			Type:           msg.Type,
			Timestamp:      timestamp,
			ViewsCount:     msg.ViewsCount,
			ForwardsCount:  msg.ForwardsCount,
			ReactionCounts: msg.ReactionCounts,
			Text:           utils.ExtractMessageTextFromProto(msg.Message),
		})
	}
	return result
}

func (service serviceNewsletter) DownloadMedia(ctx context.Context, request domainNewsletter.DownloadMediaRequest) (response domainNewsletter.DownloadMediaResponse, err error) {
	if err = validations.ValidateDownloadNewsletterMedia(ctx, request); err != nil {
		return response, err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return response, pkgError.ErrWaCLI
	}

	JID, err := utils.ValidateJidWithLogin(client, request.NewsletterID)
	if err != nil {
		return response, err
	}

	messages, err := client.GetNewsletterMessages(ctx, JID, &whatsmeow.GetNewsletterMessagesParams{
		Count:  1,
		Before: types.MessageServerID(request.ServerID + 1),
	})
	if err != nil {
		return response, fmt.Errorf("failed to get newsletter message: %w", err)
	}

	message, err := findNewsletterMessage(messages, request.ServerID)
	if err != nil {
		return response, err
	}

	downloadable, mediaType, err := newsletterDownloadableMedia(message.Message)
	if err != nil {
		return response, fmt.Errorf("newsletter message %d does not contain downloadable media", request.ServerID)
	}

	dateDir, err := mediaDownloadDir(JID.String(), message.Timestamp)
	if err != nil {
		return response, err
	}

	extractedMedia, err := utils.ExtractMedia(ctx, client, dateDir, downloadable)
	if err != nil {
		return response, fmt.Errorf("failed to download newsletter media: %w", err)
	}

	response.ServerID = request.ServerID
	response.MessageID = string(message.MessageID)
	response.Status = fmt.Sprintf("Media downloaded successfully to %s", extractedMedia.MediaPath)
	response.MediaType = mediaType
	response.MimeType = extractedMedia.MimeType
	response.Filename = filepath.Base(extractedMedia.MediaPath)
	response.FilePath = extractedMedia.MediaPath
	response.FileSize = extractedMedia.FileSize

	return response, nil
}

func findNewsletterMessage(messages []*types.NewsletterMessage, serverID int) (*types.NewsletterMessage, error) {
	for _, message := range messages {
		if message != nil && int(message.MessageServerID) == serverID {
			return message, nil
		}
	}

	return nil, fmt.Errorf("newsletter message with server ID %d not found", serverID)
}

func newsletterDownloadableMedia(message *waE2E.Message) (whatsmeow.DownloadableMessage, string, error) {
	if message != nil {
		switch {
		case message.GetImageMessage() != nil:
			return message.GetImageMessage(), "image", nil
		case message.GetVideoMessage() != nil:
			return message.GetVideoMessage(), "video", nil
		case message.GetPtvMessage() != nil:
			return message.GetPtvMessage(), "video_note", nil
		case message.GetAudioMessage() != nil:
			return message.GetAudioMessage(), "audio", nil
		case message.GetDocumentMessage() != nil:
			return message.GetDocumentMessage(), "document", nil
		case message.GetStickerMessage() != nil:
			return message.GetStickerMessage(), "sticker", nil
		}
	}

	return nil, "", fmt.Errorf("newsletter message does not contain downloadable media")
}
