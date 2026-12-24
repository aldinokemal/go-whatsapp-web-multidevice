package usecase

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainNewsletter "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/newsletter"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"
	domainUser "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/user"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/validations"
	"github.com/disintegration/imaging"
	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

type serviceUser struct {
	newsletterClient        func(context.Context) (subscribedNewsletterClient, error)
	contactStores           func(context.Context) (contactLister, pnLIDMapper, error)
	getBlocklist            func(context.Context) (*types.Blocklist, error)
	getJoinedGroups         func(context.Context) ([]*types.GroupInfo, error)
	chatStorageRepo         chatLookup
	validateJIDFn           func(client *whatsmeow.Client, phone string) (types.JID, error)
	getProfilePictureInfoFn func(ctx context.Context, client *whatsmeow.Client, jid types.JID, params *whatsmeow.GetProfilePictureParams) (*types.ProfilePictureInfo, error)
}

func NewUserService(chatStorageRepo chatLookup) domainUser.IUserUsecase {
	return &serviceUser{
		chatStorageRepo:  chatStorageRepo,
		getJoinedGroups:  fetchJoinedGroups,
		newsletterClient: deviceNewsletterClient,
		contactStores:    deviceContactStores,
		getBlocklist:     fetchBlocklist,
	}
}

func (service serviceUser) validateJID(client *whatsmeow.Client, phone string) (types.JID, error) {
	if service.validateJIDFn != nil {
		return service.validateJIDFn(client, phone)
	}
	return utils.ValidateJidWithLogin(client, phone)
}

func (service serviceUser) getProfilePictureInfo(ctx context.Context, client *whatsmeow.Client, jid types.JID, params *whatsmeow.GetProfilePictureParams) (*types.ProfilePictureInfo, error) {
	if service.getProfilePictureInfoFn != nil {
		return service.getProfilePictureInfoFn(ctx, client, jid, params)
	}
	return client.GetProfilePictureInfo(ctx, jid, params)
}

func (service serviceUser) Info(ctx context.Context, request domainUser.InfoRequest) (response domainUser.InfoResponse, err error) {
	err = validations.ValidateUserInfo(ctx, request)
	if err != nil {
		return response, err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return response, pkgError.ErrWaCLI
	}

	dataWaRecipient, err := service.validateJID(client, request.Phone)
	if err != nil {
		return response, err
	}

	// Parse original input to check if it was a LID
	originalJID, _ := utils.ParseJID(request.Phone)
	wasLID := originalJID.Server == types.HiddenUserServer

	// If input was LID and resolved to phone, include resolved phone
	if wasLID && dataWaRecipient.Server == types.DefaultUserServer {
		response.ResolvedPhone = dataWaRecipient.User
	}

	// If input was phone number, try to get corresponding LID
	if dataWaRecipient.Server == types.DefaultUserServer {
		lid := utils.ResolvePhoneToLID(ctx, dataWaRecipient, client)
		if !lid.IsEmpty() {
			response.ResolvedLID = lid.String()
		}
	}

	resp, err := client.GetUserInfo(ctx, []types.JID{dataWaRecipient})
	if err != nil {
		return response, err
	}

	deviceID := storageDeviceID(ctx)
	response.Data = make([]domainUser.InfoResponseData, 0, len(resp))
	for jid, userInfo := range resp {
		device := make([]domainUser.InfoResponseDataDevice, 0, len(userInfo.Devices))
		for _, j := range userInfo.Devices {
			device = append(device, domainUser.InfoResponseDataDevice{
				User:   j.User,
				Agent:  j.RawAgent,
				Device: utils.GetPlatformName(int(j.Device)),
				Server: j.Server,
				AD:     j.ADString(),
			})
		}

		data := domainUser.InfoResponseData{
			Status:       userInfo.Status,
			PictureID:    userInfo.PictureID,
			Devices:      device,
			VerifiedName: verifiedNameFromUserInfo(userInfo),
		}

		// Try to get name from storage if available (device-scoped to prevent data leak)
		if service.chatStorageRepo != nil && deviceID != "" {
			if chat, err := service.chatStorageRepo.GetChatByDevice(deviceID, jid.String()); err == nil && chat != nil {
				data.Name = chat.Name
			} else if err != nil {
				logrus.Debugf("Could not fetch chat name from storage for %s: %v", jid.String(), err)
			}
		}

		response.Data = append(response.Data, data)
	}

	return response, nil
}

func (service serviceUser) Avatar(ctx context.Context, request domainUser.AvatarRequest) (response domainUser.AvatarResponse, err error) {
	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return response, pkgError.ErrWaCLI
	}

	err = validations.ValidateUserAvatar(ctx, request)
	if err != nil {
		return response, err
	}

	dataWaRecipient, err := service.validateJID(client, request.Phone)
	if err != nil {
		return response, err
	}

	// IsCommunity should only be true for group JIDs (communities)
	// For regular user JIDs (@s.whatsapp.net), force IsCommunity to false to prevent timeout
	isCommunity := request.IsCommunity
	if dataWaRecipient.Server == types.DefaultUserServer {
		isCommunity = false
	}

	avatarCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	pic, err := service.getProfilePictureInfo(avatarCtx, client, dataWaRecipient, &whatsmeow.GetProfilePictureParams{
		Preview:     request.IsPreview,
		IsCommunity: isCommunity,
	})
	if err != nil {
		if avatarCtx.Err() == context.DeadlineExceeded {
			return response, pkgError.ContextError("Error timeout get avatar!")
		}
		// If is_community=true failed, retry with is_community=false as fallback
		if isCommunity {
			avatarCtx2, cancel2 := context.WithTimeout(ctx, 5*time.Second)
			defer cancel2()

			fallbackPic, fallbackErr := service.getProfilePictureInfo(avatarCtx2, client, dataWaRecipient, &whatsmeow.GetProfilePictureParams{
				Preview:     request.IsPreview,
				IsCommunity: false,
			})
			if fallbackErr != nil {
				if avatarCtx2.Err() == context.DeadlineExceeded {
					return response, pkgError.ContextError("Error timeout get avatar!")
				}
				// In whatsmeow, GetProfilePictureInfo notes that community photos should use
				// IsCommunity: true, and that querying them with IsCommunity: false may return
				// 401 (ErrProfilePictureUnauthorized). Passing that fallback error directly
				// through avatarError would expose false-positive 403 AVATAR_HIDDEN signals.
				//
				// To keep AVATAR_HIDDEN and AVATAR_NOT_SET authoritative for caching clients,
				// only classify when both attempts agree on the sentinel. Otherwise, return
				// the fallback error unclassified.
				if errors.Is(err, whatsmeow.ErrProfilePictureNotSet) && errors.Is(fallbackErr, whatsmeow.ErrProfilePictureNotSet) {
					return response, avatarError(fallbackErr)
				}
				if errors.Is(err, whatsmeow.ErrProfilePictureUnauthorized) && errors.Is(fallbackErr, whatsmeow.ErrProfilePictureUnauthorized) {
					return response, avatarError(fallbackErr)
				}
				return response, fallbackErr
			}
			pic = fallbackPic
		} else {
			return response, avatarError(err)
		}
	}

	// A nil picture without an error means "unchanged" (status 304 for a known
	// ExistingID), not "no picture": that one arrives as ErrProfilePictureNotSet
	// and is typed by avatarError. Keep it out of AvatarNotSetError so that
	// caching clients never drop a valid picture.
	if pic == nil {
		return response, errors.New("no avatar found")
	}

	response.URL = pic.URL
	response.ID = pic.ID
	response.Type = pic.Type
	return response, nil
}

// GetJoinedGroups requests participants too and returns a single upstream result.
func fetchJoinedGroups(ctx context.Context) ([]*types.GroupInfo, error) {
	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return nil, pkgError.ErrWaCLI
	}
	utils.MustLogin(client)
	return client.GetJoinedGroups(ctx)
}

func (service serviceUser) MyListGroups(ctx context.Context, request domainUser.MyListGroupsRequest) (domainUser.MyListGroupsResponse, error) {
	if err := validations.ValidatePage(&request.Limit, request.Offset); err != nil {
		return domainUser.MyListGroupsResponse{}, err
	}
	groups, err := service.getJoinedGroups(ctx)
	if err != nil {
		return domainUser.MyListGroupsResponse{}, err
	}

	search := strings.ToLower(strings.TrimSpace(request.Search))
	summaries := make([]domainUser.GroupSummary, 0, len(groups))
	members := make(map[string][]types.GroupParticipant, len(groups))
	for _, group := range groups {
		if group == nil {
			continue
		}
		jid := group.JID.String()
		if search != "" && !strings.Contains(strings.ToLower(group.Name), search) && !strings.Contains(strings.ToLower(jid), search) {
			continue
		}
		count := group.ParticipantCount
		if count <= 0 {
			count = len(group.Participants)
		}
		summaries = append(summaries, domainUser.GroupSummary{
			JID: jid, Name: group.Name, ParticipantCount: count, CreatedAt: group.GroupCreated,
		})
		members[jid] = group.Participants
	}
	sort.Slice(summaries, func(i, j int) bool {
		a, b := strings.ToLower(summaries[i].Name), strings.ToLower(summaries[j].Name)
		if a == b {
			return summaries[i].JID < summaries[j].JID
		}
		return a < b
	})
	page := pagination.Slice(summaries, request.Limit, request.Offset)
	if request.Participants {
		client := whatsapp.ClientFromContext(ctx)
		for i := range page.Data {
			page.Data[i].Participants = groupParticipantRows(ctx, client, members[page.Data[i].JID])
		}
	}
	return page, nil
}

type subscribedNewsletterClient interface {
	GetSubscribedNewsletters(context.Context) ([]*types.NewsletterMetadata, error)
	GetNewsletterInfo(context.Context, types.JID) (*types.NewsletterMetadata, error)
}

func deviceNewsletterClient(ctx context.Context) (subscribedNewsletterClient, error) {
	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return nil, pkgError.ErrWaCLI
	}
	utils.MustLogin(client)
	return client, nil
}

func (service serviceUser) MyListNewsletter(ctx context.Context, request pagination.Request) (response domainUser.MyListNewsletterResponse, err error) {
	if err := validations.ValidatePage(&request.Limit, request.Offset); err != nil {
		return response, err
	}
	client, err := service.newsletterClient(ctx)
	if err != nil {
		return response, err
	}
	newsletters, err := client.GetSubscribedNewsletters(ctx)
	if err != nil {
		return response, err
	}

	ordered := make([]*types.NewsletterMetadata, 0, len(newsletters))
	for _, channel := range newsletters {
		if channel != nil {
			ordered = append(ordered, channel)
		}
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].ID.String() < ordered[j].ID.String() })
	page := pagination.Slice(ordered, request.Limit, request.Offset)
	response.Pagination = page.Pagination
	response.Data = make([]domainNewsletter.Metadata, len(page.Data))
	for i, channel := range page.Data {
		response.Data[i] = newsletterMetadata(channel)
	}

	// WhatsApp may omit subscriber counts from its bulk response. Enrich only
	// the selected rows and retain the base metadata if a detail lookup fails.
	const (
		newsletterDetailParallelism = 5
		newsletterDetailTimeout     = 5 * time.Second
	)
	sem := make(chan struct{}, newsletterDetailParallelism)
	var wg sync.WaitGroup
	for i := range response.Data {
		channel := &response.Data[i]
		if channel.ThreadMeta.SubscriberCount > 0 {
			continue
		}
		sem <- struct{}{}
		if ctx.Err() != nil {
			<-sem
			break
		}
		wg.Go(func() {
			defer func() { <-sem }()
			detailCtx, cancel := context.WithTimeout(ctx, newsletterDetailTimeout)
			defer cancel()

			detail, err := client.GetNewsletterInfo(detailCtx, page.Data[i].ID)
			if err != nil {
				logrus.Debugf("Could not fetch newsletter detail for %s: %v", channel.ID, err)
				return
			}
			if detail != nil {
				channel.ThreadMeta.SubscriberCount = detail.ThreadMeta.SubscriberCount
			}
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return domainUser.MyListNewsletterResponse{}, err
	}
	return response, nil
}

func (service serviceUser) MyPrivacySetting(ctx context.Context) (response domainUser.MyPrivacySettingResponse, err error) {
	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return response, pkgError.ErrWaCLI
	}
	utils.MustLogin(client)

	resp, err := client.TryFetchPrivacySettings(ctx, true)
	if err != nil {
		return
	}

	return privacySettingsResponse(resp), nil
}

func privacySettingsResponse(settings *types.PrivacySettings) domainUser.MyPrivacySettingResponse {
	return domainUser.MyPrivacySettingResponse{
		GroupAdd:     string(settings.GroupAdd),
		LastSeen:     string(settings.LastSeen),
		Status:       string(settings.Status),
		Profile:      string(settings.Profile),
		ReadReceipts: string(settings.ReadReceipts),
		Online:       string(settings.Online),
		CallAdd:      string(settings.CallAdd),
		Messages:     string(settings.Messages),
		Defense:      string(settings.Defense),
		Stickers:     string(settings.Stickers),
	}
}

func (service serviceUser) ChangePrivacySetting(ctx context.Context, request domainUser.ChangePrivacySettingRequest) (response domainUser.MyPrivacySettingResponse, err error) {
	if err = validations.ValidateChangePrivacySetting(ctx, request); err != nil {
		return response, err
	}
	client := whatsapp.ClientFromContext(ctx)
	if err = utils.CheckLogin(client); err != nil {
		return response, err
	}
	// whatsmeow caches the value past this request, and a form body's strings alias fiber's reused buffer.
	value := types.PrivacySetting(strings.Clone(request.Value))
	if _, err = client.SetPrivacySetting(ctx, validations.PrivacySettings[request.Setting].Type, value); err != nil {
		return response, err
	}
	// SetPrivacySetting leaves messages, defense and stickers stale in its result and cache, so read every setting back.
	settings, err := client.TryFetchPrivacySettings(ctx, true)
	if err != nil {
		return response, fmt.Errorf("privacy setting changed, but reading the settings back failed: %w", err)
	}
	return privacySettingsResponse(settings), nil
}

func (service serviceUser) ChangeAvatar(ctx context.Context, request domainUser.ChangeAvatarRequest) (err error) {
	if err := validations.ValidateChangeAvatar(ctx, request); err != nil {
		return err
	}
	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return pkgError.ErrWaCLI
	}
	utils.MustLogin(client)

	file, err := request.Avatar.Open()
	if err != nil {
		return err
	}
	defer file.Close()

	avatar, err := decodeAvatarImage(file)
	if err != nil {
		return pkgError.ValidationError("avatar: invalid or oversized image.")
	}

	var buf bytes.Buffer
	err = imaging.Encode(&buf, avatar, imaging.JPEG, imaging.JPEGQuality(80))
	if err != nil {
		return fmt.Errorf("failed to encode image: %v", err)
	}

	_, err = client.SetGroupPhoto(ctx, types.JID{}, buf.Bytes())
	return err
}

// RemoveAvatar deletes this account's profile photo. whatsmeow targets the own
// profile when the JID is empty and removes the picture when the bytes are nil.
func (service serviceUser) RemoveAvatar(ctx context.Context) error {
	client := whatsapp.ClientFromContext(ctx)
	if err := utils.CheckLogin(client); err != nil {
		return err
	}
	_, err := client.SetGroupPhoto(ctx, types.JID{}, nil)
	return err
}

// Keep the full centered square, scaling it down only when necessary.
func decodeAvatarImage(r io.Reader) (image.Image, error) {
	img, _, err := utils.DecodeImageWithinBudget(r)
	if err != nil {
		return nil, err
	}
	size := min(img.Bounds().Dx(), img.Bounds().Dy(), 640)
	return imaging.Fill(img, size, size, imaging.Center, imaging.Lanczos), nil
}

func (service serviceUser) ChangeAbout(ctx context.Context, request domainUser.ChangeAboutRequest) error {
	request.About = strings.TrimSpace(request.About)
	if err := validations.ValidateChangeAbout(ctx, request); err != nil {
		return err
	}
	client := whatsapp.ClientFromContext(ctx)
	if err := utils.CheckLogin(client); err != nil {
		return err
	}
	return client.SetStatusMessage(ctx, types.SetStatusInput{Text: &request.About})
}

func (service serviceUser) ChangePushName(ctx context.Context, request domainUser.ChangePushNameRequest) (err error) {
	if err := validations.ValidateChangePushName(ctx, request); err != nil {
		return err
	}
	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return pkgError.ErrWaCLI
	}
	utils.MustLogin(client)

	return client.SendAppState(ctx, appstate.BuildSettingPushName(request.PushName))
}

func (service serviceUser) IsOnWhatsApp(ctx context.Context, request domainUser.CheckRequest) (response domainUser.CheckResponse, err error) {
	jid, err := utils.ParsePhoneJID(request.Phone)
	if err != nil {
		return response, pkgError.InvalidJID(err.Error())
	}
	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return response, pkgError.ErrWaCLI
	}
	utils.MustLogin(client)

	_, response.IsOnWhatsApp, err = utils.ResolveOnWhatsapp(ctx, client, jid)
	return response, err
}

// LID returns a contact's LID and phone JID. A phone number this server has not
// seen is looked up like a send recipient, which also stores its LID. WhatsApp
// offers no lookup from a LID, so a LID resolves only from the stored pairs.
func (service serviceUser) LID(ctx context.Context, request domainUser.LIDRequest) (response domainUser.LIDResponse, err error) {
	request.Phone = strings.TrimSpace(request.Phone) // a raw + in a query string arrives as a space
	if err = validations.ValidateLIDLookup(ctx, request); err != nil {
		return response, err
	}
	client := whatsapp.ClientFromContext(ctx)
	if err = utils.CheckLogin(client); err != nil {
		return response, err
	}
	return lookupLID(ctx, client.Store.LIDs, client, utils.FormatJID(request.Phone))
}

func lookupLID(ctx context.Context, lids store.LIDStore, lookup recipientLookup, jid types.JID) (response domainUser.LIDResponse, err error) {
	// registeredRecipient ignores store errors to keep sends going; here they could end as a false 404.
	if _, err = counterpartJID(ctx, lids, jid); err != nil {
		return response, err
	}
	jid, err = registeredRecipient(ctx, lids, lookup, jid)
	if errors.Is(err, whatsmeow.ErrRecipientNotOnWhatsApp) {
		return response, pkgError.ErrLIDNotFound
	} else if err != nil {
		return response, err
	}
	other, err := counterpartJID(ctx, lids, jid)
	if err != nil {
		return response, err
	}
	if other.IsEmpty() && jid.Server == types.DefaultUserServer {
		// The number lookup can answer without a LID. whatsmeow's send then reads it from the user info.
		info, err := lookup.GetUserInfo(ctx, []types.JID{jid})
		if err != nil {
			return response, err
		}
		other = info[jid].LID
	}
	if other.IsEmpty() {
		return response, pkgError.ErrLIDNotFound
	}
	if jid.Server == types.HiddenUserServer {
		return domainUser.LIDResponse{LID: jid.String(), PN: other.String()}, nil
	}
	return domainUser.LIDResponse{LID: other.String(), PN: jid.String()}, nil
}

func (service serviceUser) SubscribePresence(ctx context.Context, request domainUser.SubscribePresenceRequest) (response domainUser.SubscribePresenceResponse, err error) {
	if err = validations.ValidateSubscribePresence(ctx, request); err != nil {
		return response, err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return response, pkgError.ErrWaCLI
	}
	utils.MustLogin(client)

	utils.SanitizePhone(&request.Phone)

	dataWaRecipient, err := utils.ValidateJidWithLogin(client, request.Phone)
	if err != nil {
		return response, err
	}

	// Presence subscription is only valid for individual users; reject group /
	// newsletter JIDs (e.g. caused by over-length phone inputs) instead of
	// returning a false success.
	if dataWaRecipient.Server != types.DefaultUserServer {
		return response, pkgError.InvalidJID(fmt.Sprintf(
			"presence subscription requires a user phone number, got non-user JID %s",
			dataWaRecipient.ToNonAD().String()))
	}

	if err = client.SubscribePresence(ctx, dataWaRecipient); err != nil {
		return response, err
	}

	// whatsmeow requires this client to be marked as available (online) to
	// receive presence updates for other users. Do not override the operator's
	// configured presence-on-connect value — surface the requirement instead.
	if config.WhatsappPresenceOnConnect != "available" {
		logrus.Warnf("presence subscription: client presence-on-connect is %q; "+
			"contact presence updates require the account to be available on connect or at runtime "+
			"(note: marking the device available suppresses phone notifications)", config.WhatsappPresenceOnConnect)
	}

	response.Subscribed = true
	response.JID = dataWaRecipient.ToNonAD().String()

	return response, nil
}

func (service serviceUser) BusinessProfile(ctx context.Context, request domainUser.BusinessProfileRequest) (response domainUser.BusinessProfileResponse, err error) {
	err = validations.ValidateBusinessProfile(ctx, request)
	if err != nil {
		return response, err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return response, pkgError.ErrWaCLI
	}

	dataWaRecipient, err := utils.ValidateJidWithLogin(client, request.Phone)
	if err != nil {
		return response, err
	}

	profile, err := client.GetBusinessProfile(ctx, dataWaRecipient)
	if err != nil {
		return response, err
	}

	// Convert profile to response format
	response.JID = dataWaRecipient.String()
	response.Email = profile.Email
	response.Address = profile.Address

	// Convert categories
	for _, category := range profile.Categories {
		response.Categories = append(response.Categories, domainUser.BusinessProfileCategory{
			ID:   category.ID,
			Name: category.Name,
		})
	}

	// Convert profile options
	if profile.ProfileOptions != nil {
		response.ProfileOptions = make(map[string]string)
		for key, value := range profile.ProfileOptions {
			response.ProfileOptions[key] = value
		}
	}

	response.BusinessHoursTimeZone = profile.BusinessHoursTimeZone

	// Convert business hours
	for _, hours := range profile.BusinessHours {
		response.BusinessHours = append(response.BusinessHours, domainUser.BusinessProfileHoursConfig{
			DayOfWeek: hours.DayOfWeek,
			Mode:      hours.Mode,
			OpenTime:  utils.FormatBusinessHourTime(hours.OpenTime),
			CloseTime: utils.FormatBusinessHourTime(hours.CloseTime),
		})
	}

	return response, nil
}

// avatarError types the two whatsmeow outcomes that clients must tell apart.
// Both used to surface as the same 500, and a client that cached avatars could
// only guess from the message text whether the picture was gone or merely
// hidden from this account. The messages are kept verbatim so that clients
// matching on text keep working.
func avatarError(err error) error {
	switch {
	case errors.Is(err, whatsmeow.ErrProfilePictureNotSet):
		return pkgError.AvatarNotSetError(err.Error())
	case errors.Is(err, whatsmeow.ErrProfilePictureUnauthorized):
		return pkgError.AvatarHiddenError(err.Error())
	default:
		return err
	}
}
