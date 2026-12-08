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
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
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
	"go.mau.fi/whatsmeow/types"
)

type serviceUser struct {
	newsletterClient        func(context.Context) (subscribedNewsletterClient, error)
	contactStores           func(context.Context) (contactLister, pnLIDMapper, error)
	getBlocklist            func(context.Context) (*types.Blocklist, error)
	getJoinedGroups         func(context.Context) ([]*types.GroupInfo, error)
	chatStorageRepo         domainChatStorage.IChatStorageRepository
	validateJIDFn           func(client *whatsmeow.Client, phone string) (types.JID, error)
	getProfilePictureInfoFn func(ctx context.Context, client *whatsmeow.Client, jid types.JID, params *whatsmeow.GetProfilePictureParams) (*types.ProfilePictureInfo, error)
}

var _ domainUser.IUserContactsDetailed = (*serviceUser)(nil)

func NewUserService(chatStorageRepo domainChatStorage.IChatStorageRepository) domainUser.IUserUsecase {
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

	var jids []types.JID
	dataWaRecipient, err := utils.ValidateJidWithLogin(client, request.Phone)
	if err != nil {
		return response, err
	}

	// Parse original input to check if it was a LID
	originalJID, _ := utils.ParseJID(request.Phone)
	wasLID := originalJID.Server == "lid"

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

	jids = append(jids, dataWaRecipient)
	resp, err := client.GetUserInfo(ctx, jids)
	if err != nil {
		return response, err
	}

	// Get device ID for scoped storage lookup
	deviceID := ""
	if inst, ok := whatsapp.DeviceFromContext(ctx); ok && inst != nil {
		deviceID = inst.JID()
		if deviceID == "" {
			deviceID = inst.ID()
		}
	}
	if deviceID == "" && client.Store != nil && client.Store.ID != nil {
		deviceID = client.Store.ID.ToNonAD().String()
	}

	for jid, userInfo := range resp {
		var device []domainUser.InfoResponseDataDevice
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
			Status:    userInfo.Status,
			PictureID: userInfo.PictureID,
			Devices:   device,
		}

		// Try to get name from storage if available (device-scoped to prevent data leak)
		if service.chatStorageRepo != nil && deviceID != "" {
			if chat, err := service.chatStorageRepo.GetChatByDevice(deviceID, jid.String()); err == nil && chat != nil {
				data.Name = chat.Name
			} else if err != nil {
				logrus.Debugf("Could not fetch chat name from storage for %s: %v", jid.String(), err)
			}
		}

		if userInfo.VerifiedName != nil {
			data.VerifiedName = fmt.Sprintf("%v", *userInfo.VerifiedName)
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
	}
	sort.Slice(summaries, func(i, j int) bool {
		a, b := strings.ToLower(summaries[i].Name), strings.ToLower(summaries[j].Name)
		if a == b {
			return summaries[i].JID < summaries[j].JID
		}
		return a < b
	})
	return pagination.Slice(summaries, request.Limit, request.Offset), nil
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
	response.Data = make([]types.NewsletterMetadata, len(page.Data))
	for i, channel := range page.Data {
		response.Data[i] = *channel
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

			detail, err := client.GetNewsletterInfo(detailCtx, channel.ID)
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

	response.GroupAdd = string(resp.GroupAdd)
	response.Status = string(resp.Status)
	response.ReadReceipts = string(resp.ReadReceipts)
	response.Profile = string(resp.Profile)
	return response, nil
}

func (service serviceUser) ChangeAvatar(ctx context.Context, request domainUser.ChangeAvatarRequest) (err error) {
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

	// Read original image. Dimensions are checked before the raster is allocated.
	srcImage, err := decodeAvatarImage(file)
	if err != nil {
		return fmt.Errorf("failed to decode image: %v", err)
	}

	// Get original dimensions
	bounds := srcImage.Bounds()
	width := bounds.Dx()
	height := bounds.Dy()

	// Calculate new dimensions for 1:1 aspect ratio
	size := width
	if height < width {
		size = height
	}
	if size > 640 {
		size = 640
	}

	// Create a square crop from the center
	left := (width - size) / 2
	top := (height - size) / 2
	croppedImage := imaging.Crop(srcImage, image.Rect(left, top, left+size, top+size))

	// Resize if needed
	if size > 640 {
		croppedImage = imaging.Resize(croppedImage, 640, 640, imaging.Lanczos)
	}

	// Convert to bytes
	var buf bytes.Buffer
	err = imaging.Encode(&buf, croppedImage, imaging.JPEG, imaging.JPEGQuality(80))
	if err != nil {
		return fmt.Errorf("failed to encode image: %v", err)
	}

	_, err = client.SetGroupPhoto(ctx, types.JID{}, buf.Bytes())
	if err != nil {
		return err
	}

	return nil
}

// decodeAvatarImage decodes an uploaded avatar only after its header dimensions
// pass the shared pixel budget.
func decodeAvatarImage(r io.Reader) (image.Image, error) {
	img, _, err := utils.DecodeImageWithinBudget(r)
	return img, err
}

func (service serviceUser) ChangePushName(ctx context.Context, request domainUser.ChangePushNameRequest) (err error) {
	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return pkgError.ErrWaCLI
	}
	utils.MustLogin(client)

	err = client.SendAppState(ctx, appstate.BuildSettingPushName(request.PushName))
	if err != nil {
		return err
	}
	return nil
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

	_, response.IsOnWhatsApp, err = utils.ResolveOnWhatsapp(client, jid)
	return response, err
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
