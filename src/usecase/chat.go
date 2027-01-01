package usecase

import (
	"context"
	"fmt"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"
	"strings"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChat "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chat"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/validations"
	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

type chatLookup interface {
	GetChatByDevice(deviceID, jid string) (*domainChatStorage.Chat, error)
}

type chatStore interface {
	chatLookup
	domainChatStorage.LabelStore
	StoreChat(*domainChatStorage.Chat) error
	GetPrivateChatNames(deviceID string) (map[string]string, error)
	GetChats(*domainChatStorage.ChatFilter) ([]*domainChatStorage.Chat, error)
	GetFilteredChatCount(*domainChatStorage.ChatFilter) (int64, error)
	GetMessages(*domainChatStorage.MessageFilter) ([]*domainChatStorage.Message, error)
	GetFilteredMessageCount(*domainChatStorage.MessageFilter) (int64, error)
	GetOldestMessageByDevice(deviceID, chatJID string) (*domainChatStorage.Message, error)
	GetNewestMessageAnchor(ctx context.Context, deviceID string, chatJIDs ...string) (*domainChatStorage.Message, error)
	UpdateChatTimer(deviceID, chatJID, alias string, seconds uint32) error
	DeleteChatByDevice(deviceID string, through, storedBefore time.Time, chatJIDs ...string) error
}

type serviceChat struct {
	chatStorageRepo chatStore
}

func NewChatService(chatStorageRepo chatStore) domainChat.IChatUsecase {
	return &serviceChat{
		chatStorageRepo: chatStorageRepo,
	}
}

func (service serviceChat) ListChats(ctx context.Context, request domainChat.ListChatsRequest) (response domainChat.ListChatsResponse, err error) {
	if err = validations.ValidateListChats(ctx, &request); err != nil {
		return response, err
	}

	// An empty device filter would list every device's chats.
	deviceID := storageDeviceID(ctx)
	if deviceID == "" {
		return response, pkgError.DeviceStateError("device identification required")
	}

	client := whatsapp.ClientFromContext(ctx)
	chatDisplayNameResolver := whatsapp.NewChatDisplayNameResolver(ctx, client)

	// Create filter from request
	filter := &domainChatStorage.ChatFilter{
		DeviceID:   deviceID,
		Limit:      request.Limit,
		Offset:     request.Offset,
		SearchName: request.Search,
		HasMedia:   request.HasMedia,
		IsArchived: request.Archived,
		LabelID:    request.LabelID,
	}

	if request.Search != "" && client != nil && client.Store != nil && client.Store.Contacts != nil {
		names, err := service.chatStorageRepo.GetPrivateChatNames(deviceID)
		if err != nil {
			return response, err
		}
		filter.ContactNames = chatDisplayNameResolver.SearchNames(ctx, names)
	}

	// Get chats from storage
	chats, err := service.chatStorageRepo.GetChats(filter)
	if err != nil {
		logrus.WithError(err).Error("Failed to get chats from storage")
		return response, err
	}

	// Get total count for pagination (with same filters for accuracy)
	totalCount, err := service.chatStorageRepo.GetFilteredChatCount(filter)
	if err != nil {
		logrus.WithError(err).Error("Failed to get total chat count")
		return response, err
	}

	// Filtering by label and returning IDs are independent. Older Go SDKs
	// reject the labels field even on a single row in a paginated response.
	var labels map[string][]string
	if request.IncludeLabels && len(chats) > 0 {
		jids := make([]string, 0, len(chats))
		for _, chat := range chats {
			jids = append(jids, chat.JID)
		}
		labels, err = service.chatStorageRepo.ListChatLabels(deviceID, jids)
		if err != nil {
			return response, err
		}
	}

	// Convert entities to domain objects
	chatInfos := make([]domainChat.ChatInfo, 0, len(chats))
	for _, chat := range chats {
		chatInfo := domainChat.ChatInfo{
			JID:                 chat.JID,
			Name:                chatDisplayNameResolver.Resolve(ctx, chat.JID, chat.Name),
			LastMessageTime:     formatTimestamp(chat.LastMessageTime),
			EphemeralExpiration: chat.EphemeralExpiration,
			CreatedAt:           formatTimestamp(chat.CreatedAt),
			UpdatedAt:           formatTimestamp(chat.UpdatedAt),
			Archived:            chat.Archived,
			Labels:              labels[chat.JID],
		}
		chatInfos = append(chatInfos, chatInfo)
	}

	response.Pagination = pagination.Metadata{
		Limit:  request.Limit,
		Offset: request.Offset,
		Total:  int(totalCount),
	}

	response.Data = chatInfos

	logrus.WithFields(logrus.Fields{
		"total_chats": len(chatInfos),
		"limit":       request.Limit,
		"offset":      request.Offset,
	}).Info("Listed chats successfully")

	return response, nil
}

func (service serviceChat) GetChatMessages(ctx context.Context, request domainChat.GetChatMessagesRequest) (response domainChat.GetChatMessagesResponse, err error) {
	if err = validations.ValidateGetChatMessages(ctx, &request); err != nil {
		return response, err
	}

	deviceID := storageDeviceID(ctx)
	if deviceID == "" {
		return response, pkgError.DeviceStateError("device identification required")
	}

	client := whatsapp.ClientFromContext(ctx)
	chatDisplayNameResolver := whatsapp.NewChatDisplayNameResolver(ctx, client)

	chat, err := service.chatStorageRepo.GetChatByDevice(deviceID, request.ChatJID)
	if err != nil {
		logrus.WithError(err).WithField("chat_jid", request.ChatJID).Error("Failed to get chat info")
		return response, err
	}
	var labels []string
	if request.IncludeLabels {
		byChat, err := service.chatStorageRepo.ListChatLabels(deviceID, []string{request.ChatJID})
		if err != nil {
			return response, err
		}
		labels = byChat[request.ChatJID]
	}
	if chat == nil {
		// The chat row has not been persisted for this device yet — e.g. a
		// conversation that has only just started, or messages received
		// before the chat record was upserted. Returning an error here makes
		// the endpoint respond with HTTP 500 for what is really an empty
		// chat, so callers that poll a not-yet-stored conversation get a
		// hard failure instead of an empty list. Treat it as "no messages
		// yet" and return a valid empty response instead.
		response.Data = make([]domainChat.MessageInfo, 0)
		response.Pagination = pagination.Metadata{
			Limit:  request.Limit,
			Offset: request.Offset,
			Total:  0,
		}
		// Keep the timestamp fields valid for SDK date-time decoders.
		zero := formatTimestamp(time.Time{})
		response.ChatInfo = domainChat.ChatInfo{
			JID:             request.ChatJID,
			Name:            chatDisplayNameResolver.Resolve(ctx, request.ChatJID, ""),
			LastMessageTime: zero,
			CreatedAt:       zero,
			UpdatedAt:       zero,
			Labels:          labels,
		}
		return response, nil
	}

	// Create message filter from request
	filter := &domainChatStorage.MessageFilter{
		DeviceID:  deviceID,
		Search:    request.Search,
		ChatJID:   request.ChatJID,
		Limit:     request.Limit,
		Offset:    request.Offset,
		MediaOnly: request.MediaOnly,
		IsFromMe:  request.IsFromMe,
	}

	// Parse time filters if provided
	if request.StartTime != nil && *request.StartTime != "" {
		startTime, err := time.Parse(time.RFC3339, *request.StartTime)
		if err != nil {
			return response, fmt.Errorf("invalid start_time format: %v", err)
		}
		filter.StartTime = &startTime
	}

	if request.EndTime != nil && *request.EndTime != "" {
		endTime, err := time.Parse(time.RFC3339, *request.EndTime)
		if err != nil {
			return response, fmt.Errorf("invalid end_time format: %v", err)
		}
		filter.EndTime = &endTime
	}

	if client != nil && client.Store != nil {
		filter.ReactionChatAlias = reactionChatAlias(ctx, client.Store.LIDs, request.ChatJID)
	}
	messages, err := service.chatStorageRepo.GetMessages(filter)
	if err != nil {
		logrus.WithError(err).WithField("chat_jid", request.ChatJID).Error("Failed to get messages")
		return response, err
	}

	totalCount, err := service.chatStorageRepo.GetFilteredMessageCount(filter)
	if err != nil {
		logrus.WithError(err).WithField("chat_jid", request.ChatJID).Error("Failed to get message count")
		return response, err
	}

	// Convert entities to domain objects
	deviceDisplayName := ""
	if instance, ok := whatsapp.DeviceFromContext(ctx); ok && instance != nil {
		deviceDisplayName = instance.DisplayName()
	}
	senderDisplayNameCache := whatsapp.NewSenderDisplayNameCache(
		whatsapp.NewSenderDisplayNameResolver(client, deviceDisplayName),
	)

	messageInfos := make([]domainChat.MessageInfo, 0, len(messages))
	for _, message := range messages {
		messageInfo := domainChat.MessageInfo{
			ID:                message.ID,
			ChatJID:           message.ChatJID,
			SenderJID:         message.Sender,
			SenderDisplayName: senderDisplayNameCache.Resolve(ctx, message.Sender, message.IsFromMe, ""),
			Content:           message.Content,
			Timestamp:         formatTimestamp(message.Timestamp),
			IsFromMe:          message.IsFromMe,
			MediaType:         message.MediaType,
			CallMetadata:      message.CallMetadata,
			ContextMetadata:   message.ContextMetadata,
			ReferralMetadata:  message.ReferralMetadata,
			Filename:          message.Filename,
			URL:               message.URL,
			FileLength:        message.FileLength,
			CreatedAt:         formatTimestamp(message.CreatedAt),
			UpdatedAt:         formatTimestamp(message.UpdatedAt),
		}
		if len(message.Reactions) > 0 {
			messageInfo.Reactions = make([]domainChat.ReactionInfo, 0, len(message.Reactions))
			for _, reaction := range message.Reactions {
				messageInfo.Reactions = append(messageInfo.Reactions, domainChat.ReactionInfo{
					Emoji:             reaction.Emoji,
					SenderJID:         reaction.ReactorJID,
					SenderDisplayName: senderDisplayNameCache.Resolve(ctx, reaction.ReactorJID, reaction.IsFromMe, ""),
					IsFromMe:          reaction.IsFromMe,
					Timestamp:         formatTimestamp(reaction.Timestamp),
				})
			}
		}
		messageInfos = append(messageInfos, messageInfo)
	}

	// Create chat info for response
	chatInfo := domainChat.ChatInfo{
		JID:                 chat.JID,
		Name:                chatDisplayNameResolver.Resolve(ctx, chat.JID, chat.Name),
		LastMessageTime:     formatTimestamp(chat.LastMessageTime),
		EphemeralExpiration: chat.EphemeralExpiration,
		CreatedAt:           formatTimestamp(chat.CreatedAt),
		UpdatedAt:           formatTimestamp(chat.UpdatedAt),
		Archived:            chat.Archived,
		Labels:              labels,
	}

	response.Pagination = pagination.Metadata{
		Limit:  request.Limit,
		Offset: request.Offset,
		Total:  int(totalCount),
	}

	response.Data = messageInfos
	response.ChatInfo = chatInfo

	logrus.WithFields(logrus.Fields{
		"chat_jid":       request.ChatJID,
		"total_messages": len(messageInfos),
		"limit":          request.Limit,
		"offset":         request.Offset,
	}).Info("Retrieved chat messages successfully")

	return response, nil
}

// All user-facing chat reads and writes use the same identity as event storage.
func storageDeviceID(ctx context.Context) string {
	return whatsapp.StorageDeviceID(ctx, whatsapp.ClientFromContext(ctx))
}

// chatKeys orders the keys a request's stored chat is looked up under. A chat saved
// under @lid keeps that key, and sending creates the phone row without its timer, so
// an @lid request reads its own row first. Any other spelling reads the JID WhatsApp
// registered first, since a row under the typed spelling is stale.
func chatKeys(requested string, resolved types.JID) []string {
	if strings.HasSuffix(requested, "@"+types.HiddenUserServer) {
		return []string{requested, resolved.String()}
	}
	return []string{resolved.String(), requested}
}

// storedChat returns the device's chat under the first key that has one. A failed
// read ends the lookup, since a later key's row is the stale one.
func storedChat(repo chatLookup, deviceID string, keys ...string) *domainChatStorage.Chat {
	for _, key := range keys {
		chat, err := repo.GetChatByDevice(deviceID, key)
		if err != nil {
			return nil
		}
		if chat != nil {
			return chat
		}
	}
	return nil
}

func (service serviceChat) PinChat(ctx context.Context, request domainChat.PinChatRequest) (response domainChat.PinChatResponse, err error) {
	if err = validations.ValidatePinChat(ctx, &request); err != nil {
		return response, err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return response, pkgError.ErrWaCLI
	}

	// Validate JID and ensure connection
	targetJID, err := utils.ValidateJidWithLogin(client, request.ChatJID)
	if err != nil {
		return response, err
	}

	// Build pin patch using whatsmeow's BuildPin
	patchInfo := appstate.BuildPin(targetJID, request.Pinned)

	// Send app state update
	if err = whatsapp.SendAppState(ctx, client, patchInfo); err != nil {
		logrus.WithError(err).WithFields(logrus.Fields{
			"chat_jid": request.ChatJID,
			"pinned":   request.Pinned,
		}).Error("Failed to send pin chat app state")
		return response, err
	}

	// Build response
	response.Status = "success"
	response.ChatJID = request.ChatJID
	response.Pinned = request.Pinned

	if request.Pinned {
		response.Message = "Chat pinned successfully"
	} else {
		response.Message = "Chat unpinned successfully"
	}

	logrus.WithFields(logrus.Fields{
		"chat_jid": request.ChatJID,
		"pinned":   request.Pinned,
	}).Info("Chat pin operation completed successfully")

	return response, nil
}

func (service serviceChat) SetDisappearingTimer(ctx context.Context, request domainChat.SetDisappearingTimerRequest) (response domainChat.SetDisappearingTimerResponse, err error) {
	if err = validations.ValidateSetDisappearingTimer(ctx, &request); err != nil {
		return response, err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return response, pkgError.ErrWaCLI
	}

	// Validate JID and ensure connection
	targetJID, err := utils.ValidateJidWithLogin(client, request.ChatJID)
	if err != nil {
		return response, err
	}

	deviceID := storageDeviceID(ctx)
	alias, lookupErr := counterpartJID(ctx, client.Store.LIDs, targetJID.ToNonAD())
	if lookupErr != nil {
		logrus.WithError(lookupErr).Warn("Could not look up chat alias for disappearing timer")
	}

	// Set disappearing timer using whatsmeow
	if err = client.SetDisappearingTimer(ctx, targetJID, time.Duration(request.TimerSeconds)*time.Second, time.Now()); err != nil {
		logrus.WithError(err).WithFields(logrus.Fields{
			"chat_jid":      request.ChatJID,
			"timer_seconds": request.TimerSeconds,
		}).Error("Failed to set disappearing timer")
		return response, err
	}

	// WhatsApp already accepted the timer. A storage error must not trigger another send.
	if err := service.chatStorageRepo.UpdateChatTimer(deviceID, targetJID.ToNonAD().String(), alias.ToNonAD().String(), request.TimerSeconds); err != nil {
		logrus.WithError(err).Warn("Could not store disappearing timer")
	}

	// Build response
	response.Status = "success"
	response.ChatJID = request.ChatJID
	response.TimerSeconds = request.TimerSeconds

	if request.TimerSeconds == 0 {
		response.Message = "Disappearing messages disabled"
	} else {
		response.Message = fmt.Sprintf("Disappearing messages set to %d seconds", request.TimerSeconds)
	}

	logrus.WithFields(logrus.Fields{
		"chat_jid":      request.ChatJID,
		"timer_seconds": request.TimerSeconds,
	}).Info("Disappearing timer set successfully")

	return response, nil
}

func (service serviceChat) ArchiveChat(ctx context.Context, request domainChat.ArchiveChatRequest) (response domainChat.ArchiveChatResponse, err error) {
	if err = validations.ValidateArchiveChat(ctx, &request); err != nil {
		return response, err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return response, pkgError.ErrWaCLI
	}

	// Validate JID and ensure connection
	targetJID, err := utils.ValidateJidWithLogin(client, request.ChatJID)
	if err != nil {
		return response, err
	}

	// Build archive patch using whatsmeow's BuildArchive
	patchInfo := appstate.BuildArchive(targetJID, request.Archived, time.Now(), nil)

	// Send app state update
	if err = whatsapp.SendAppState(ctx, client, patchInfo); err != nil {
		logrus.WithError(err).WithFields(logrus.Fields{
			"chat_jid": request.ChatJID,
			"archived": request.Archived,
		}).Error("Failed to send archive chat app state")
		return response, err
	}

	// Build response
	response.Status = "success"
	response.ChatJID = request.ChatJID
	response.Archived = request.Archived

	if request.Archived {
		response.Message = "Chat archived successfully"
	} else {
		response.Message = "Chat unarchived successfully"
	}

	// Update local storage immediately for consistency
	if existingChat := storedChat(service.chatStorageRepo, storageDeviceID(ctx), chatKeys(request.ChatJID, targetJID)...); existingChat != nil {
		existingChat.Archived = request.Archived
		existingChat.TimerPending = true
		_ = service.chatStorageRepo.StoreChat(existingChat)
	}

	logrus.WithFields(logrus.Fields{
		"chat_jid": request.ChatJID,
		"archived": request.Archived,
	}).Info("Chat archive operation completed successfully")

	return response, nil
}

// DeleteChat uses the requested chat identity, without a fresh registration
// lookup that could redirect a destructive action to a different number.
func (service serviceChat) DeleteChat(ctx context.Context, request domainChat.DeleteChatRequest) error {
	if err := validations.ValidateDeleteChat(ctx, request); err != nil {
		return err
	}
	client := whatsapp.ClientFromContext(ctx)
	if err := utils.CheckLogin(client); err != nil {
		return err
	}
	device := sentMessageDevice(ctx, client)
	release, ok := device.BeginSend()
	if !ok {
		return pkgError.ErrNotLoggedIn
	}
	defer release()
	return service.sendDeleteChat(whatsapp.ContextWithDevice(ctx, device), client.Store.LIDs, appStateSenderFor(client), utils.FormatJID(request.ChatJID))
}

func (service serviceChat) sendDeleteChat(ctx context.Context, lids store.LIDStore, send appStateSender, target types.JID) error {
	deviceID := storageDeviceID(ctx)
	if deviceID == "" || service.chatStorageRepo == nil {
		return domainChatStorage.ErrMissingDeviceContext
	}
	keys := []string{target.String()}
	other, err := counterpartJID(ctx, lids, target)
	if err != nil {
		return err
	}
	if !other.IsEmpty() {
		keys = append(keys, other.ToNonAD().String())
	}
	storedBefore := time.Now()
	through, lastKey, err := service.lastMessageKey(ctx, deviceID, target, keys...)
	if err != nil {
		return err
	}
	if through.IsZero() {
		through = storedBefore
	}
	if err := send(ctx, appstate.BuildDeleteChat(target, through, lastKey, false)); err != nil {
		return err
	}
	if err := service.chatStorageRepo.DeleteChatByDevice(deviceID, through, storedBefore, keys...); err != nil {
		return fmt.Errorf("WhatsApp accepted chat deletion but local cleanup failed: %w", err)
	}
	return nil
}

// MarkChatAsRead marks a chat as read or unread through an app state patch,
// like "Mark as read" and "Mark as unread" in WhatsApp. It sends no read
// receipts.
func (service serviceChat) MarkChatAsRead(ctx context.Context, request domainChat.MarkChatAsReadRequest) (response domainChat.MarkChatAsReadResponse, err error) {
	if err = validations.ValidateMarkChatAsRead(ctx, &request); err != nil {
		return response, err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return response, pkgError.ErrWaCLI
	}

	// Validate JID and ensure connection
	targetJID, err := utils.ValidateJidWithLogin(client, request.ChatJID)
	if err != nil {
		return response, err
	}

	read := *request.Read

	var lids store.LIDStore
	if client.Store != nil {
		lids = client.Store.LIDs
	}
	if err = service.sendMarkChatAsRead(ctx, lids, appStateSenderFor(client), request.ChatJID, targetJID, read); err != nil {
		return response, err
	}

	// Build response
	response.Status = "success"
	response.ChatJID = request.ChatJID
	response.Read = read

	if read {
		response.Message = "Chat marked as read successfully"
	} else {
		response.Message = "Chat marked as unread successfully"
	}

	logrus.WithFields(logrus.Fields{
		"chat_jid": request.ChatJID,
		"read":     read,
	}).Info("Chat read state operation completed successfully")

	return response, nil
}

// appStateSender sends an app state patch; outside tests it is
// whatsapp.SendAppState, or a send without the conflict resend for label edits.
type appStateSender func(context.Context, appstate.PatchInfo) error

func appStateSenderFor(client *whatsmeow.Client) appStateSender {
	return func(ctx context.Context, patch appstate.PatchInfo) error {
		return whatsapp.SendAppState(ctx, client, patch)
	}
}

// sendMarkChatAsRead builds the read or unread patch for a chat and sends it.
// Nothing is sent when the chat's LID mapping or its last stored message cannot
// be looked up, since an incomplete lookup could name an older message as the end
// of the range.
func (service serviceChat) sendMarkChatAsRead(ctx context.Context, lids store.LIDStore, send appStateSender, requested string, target types.JID, read bool) error {
	// The message range names the newest message the flag applies to. Without
	// a stored message, BuildMarkChatAsRead falls back to the current time.
	// Rows of the same chat can sit under its phone JID and its LID.
	target = target.ToNonAD()
	keys := chatKeys(requested, target)
	if parsed := utils.FormatJID(requested); !parsed.IsEmpty() {
		keys = append(keys, parsed.String())
	}
	other, err := counterpartJID(ctx, lids, target)
	if err != nil {
		logrus.WithError(err).WithField("chat_jid", requested).Error("Failed to look up the chat's LID mapping")
		return err
	}
	if !other.IsEmpty() {
		keys = append(keys, other.String())
	}
	lastTimestamp, lastKey, err := service.lastMessageKey(ctx, storageDeviceID(ctx), target, keys...)
	if err != nil {
		logrus.WithError(err).WithField("chat_jid", requested).Error("Failed to look up the last stored message")
		return err
	}
	patchInfo := appstate.BuildMarkChatAsRead(target, read, lastTimestamp, lastKey)

	if err = send(ctx, patchInfo); err != nil {
		logrus.WithError(err).WithFields(logrus.Fields{
			"chat_jid": requested,
			"read":     read,
		}).Error("Failed to send mark chat as read app state")
		return err
	}
	return nil
}

// Both chat copies can survive history sync, but they share one reaction.
// Without a verified mapping, show only reactions on the requested chat.
func reactionChatAlias(ctx context.Context, lids store.LIDStore, key string) string {
	jid, err := types.ParseJID(key)
	if err != nil || jid.User == "" || jid.ToNonAD().String() != key {
		return ""
	}
	other, err := counterpartJID(ctx, lids, jid)
	if err != nil || other.User == "" {
		return ""
	}
	return other.ToNonAD().String()
}

// counterpartJID returns the other key a user chat can be stored under: the LID
// of a phone JID, or the phone JID of a LID. Unlike utils.ResolvePhoneToLID and
// utils.ResolveLIDToPhone it keeps a failed lookup apart from a missing
// mapping: a chat that is not a user chat or has no mapping returns an empty
// JID and no error, and a failed lookup returns the error.
func counterpartJID(ctx context.Context, lids store.LIDStore, jid types.JID) (types.JID, error) {
	if lids == nil {
		return types.JID{}, nil
	}
	switch jid.Server {
	case types.DefaultUserServer:
		lid, err := lids.GetLIDForPN(ctx, jid)
		if err != nil {
			return types.JID{}, fmt.Errorf("look up LID for %s: %w", jid.String(), err)
		}
		return lid, nil
	case types.HiddenUserServer:
		phone, err := lids.GetPNForLID(ctx, jid)
		if err != nil {
			return types.JID{}, fmt.Errorf("look up phone number for %s: %w", jid.String(), err)
		}
		return phone, nil
	default:
		return types.JID{}, nil
	}
}

// lastMessageKey returns the timestamp and key of the newest stored message of
// a chat across all the keys it may be stored under. It returns a zero time and
// a nil key when the device or the chat has no stored message. A group status is
// not part of the conversation, so it only contributes its time.
func (service serviceChat) lastMessageKey(ctx context.Context, deviceID string, target types.JID, keys ...string) (time.Time, *waCommon.MessageKey, error) {
	if deviceID == "" || service.chatStorageRepo == nil {
		return time.Time{}, nil, nil
	}
	newest, err := service.chatStorageRepo.GetNewestMessageAnchor(ctx, deviceID, keys...)
	if err != nil {
		return time.Time{}, nil, err
	}
	if newest == nil {
		return time.Time{}, nil, nil
	}
	if utils.IsGroupStatusMetadata(newest.ContextMetadata) {
		return newest.Timestamp, nil, nil
	}

	messageKey := &waCommon.MessageKey{
		RemoteJID: proto.String(target.String()),
		FromMe:    proto.Bool(newest.IsFromMe),
		ID:        proto.String(newest.ID),
	}
	if !newest.IsFromMe && target.Server != types.DefaultUserServer && target.Server != types.HiddenUserServer && target.Server != types.MessengerServer {
		participant := utils.FormatJID(newest.Sender)
		// Legacy group rows can contain the group itself instead of the sender.
		if participant.User == "" || !isUserSenderServer(participant.Server) {
			return newest.Timestamp, nil, nil
		}
		messageKey.Participant = proto.String(participant.String())
	}
	return newest.Timestamp, messageKey, nil
}

func (service serviceChat) MuteChat(ctx context.Context, request domainChat.MuteChatRequest) (response domainChat.MuteChatResponse, err error) {
	if err = validations.ValidateMuteChat(ctx, &request); err != nil {
		return response, err
	}

	client := whatsapp.ClientFromContext(ctx)
	targetJID, err := utils.ValidateJidWithLoginContext(ctx, client, request.ChatJID)
	if err != nil {
		return response, err
	}

	muted := *request.Muted
	duration := time.Duration(request.DurationSeconds) * time.Second
	patchInfo, mutedUntil := buildMuteChatPatch(targetJID, muted, duration, time.Now())
	if err = whatsapp.SendAppState(ctx, client, patchInfo); err != nil {
		logrus.WithError(err).WithFields(logrus.Fields{
			"chat_jid": request.ChatJID,
			"muted":    muted,
		}).Error("Failed to send mute chat app state")
		return response, err
	}

	response.Status = "success"
	response.ChatJID = request.ChatJID
	response.Muted = muted
	if mutedUntil != nil {
		response.DurationSeconds = request.DurationSeconds
		response.MutedUntil = mutedUntil.UTC().Format(time.RFC3339)
	}

	if muted {
		response.Message = "Chat muted successfully"
	} else {
		response.Message = "Chat unmuted successfully"
	}

	return response, nil
}

// Use the same deadline for the WhatsApp patch and the API response.
func buildMuteChatPatch(target types.JID, muted bool, duration time.Duration, now time.Time) (appstate.PatchInfo, *time.Time) {
	// The mute is keyed by the conversation, never by one of its devices.
	target = target.ToNonAD()
	if !muted || duration <= 0 {
		return appstate.BuildMuteAbs(target, muted, nil), nil
	}
	until := now.Add(duration)
	return appstate.BuildMuteAbs(target, true, new(until.UnixMilli())), &until
}

// RequestChatHistory asks the phone for older messages of a chat (what
// WhatsApp Web does when you scroll up / "load older messages"). It anchors
// the request at the oldest message currently stored for that chat and sends
// a HISTORY_SYNC_ON_DEMAND peer message via whatsmeow's
// BuildHistorySyncRequest. The phone answers asynchronously with a
// *events.HistorySync (ON_DEMAND), which the existing history-sync handler
// persists into chat storage the same way it does for the initial bootstrap.
func (service serviceChat) RequestChatHistory(ctx context.Context, request domainChat.RequestChatHistoryRequest) (response domainChat.RequestChatHistoryResponse, err error) {
	if err = validations.ValidateRequestChatHistory(ctx, &request); err != nil {
		return response, err
	}

	deviceID := storageDeviceID(ctx)
	if deviceID == "" {
		return response, pkgError.DeviceStateError("device identification required")
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return response, pkgError.ErrWaCLI
	}

	// Resolve the anchor before touching the network: a chat with no stored
	// messages has nothing for the phone to anchor an on-demand sync on, so
	// fail fast on that instead of requiring a live connection first.
	// Stored rows use the full JID, so normalize a bare or +-prefixed number offline.
	lookupJID := request.ChatJID
	if parsed, parseErr := utils.ParseJID(request.ChatJID); parseErr == nil {
		lookupJID = parsed.String()
	}
	oldest, err := service.chatStorageRepo.GetOldestMessageByDevice(deviceID, lookupJID)
	if err != nil {
		logrus.WithError(err).WithField("chat_jid", request.ChatJID).Error("Failed to look up oldest stored message")
		return response, err
	}
	if oldest == nil {
		return response, pkgError.ValidationError("chat has no stored messages yet; nothing to anchor the history sync request on")
	}

	// Validate JID and ensure connection
	targetJID, err := utils.ValidateJidWithLogin(client, request.ChatJID)
	if err != nil {
		return response, err
	}

	// BuildHistorySyncRequest reads only Chat, ID, IsFromMe and Timestamp.
	anchor := &types.MessageInfo{
		MessageSource: types.MessageSource{
			Chat:     targetJID,
			IsFromMe: oldest.IsFromMe,
		},
		ID:        oldest.ID,
		Timestamp: oldest.Timestamp,
	}

	historyRequest := client.BuildHistorySyncRequest(anchor, request.Count)
	if _, err = client.SendPeerMessage(ctx, historyRequest); err != nil {
		logrus.WithError(err).WithFields(logrus.Fields{
			"chat_jid": request.ChatJID,
			"count":    request.Count,
		}).Error("Failed to send on-demand history sync request")
		return response, err
	}

	response.Status = "requested"
	response.ChatJID = request.ChatJID
	response.RequestedCount = request.Count
	response.AnchorMessageID = oldest.ID
	response.AnchorTimestamp = formatTimestamp(oldest.Timestamp)

	logrus.WithFields(logrus.Fields{
		"chat_jid":          request.ChatJID,
		"requested_count":   request.Count,
		"anchor_message_id": oldest.ID,
	}).Info("Requested on-demand chat history successfully")

	return response, nil
}

// formatTimestamp renders a response timestamp as RFC3339 in config.AppLocation.
// A zero time keeps its UTC form instead of turning into a local-mean-time offset.
func formatTimestamp(t time.Time) string {
	if t.IsZero() {
		return t.Format(time.RFC3339)
	}
	return t.In(config.AppLocation).Format(time.RFC3339)
}
