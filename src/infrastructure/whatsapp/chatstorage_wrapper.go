package whatsapp

import (
	"cmp"
	"context"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
)

// deviceChatStorage supplies the event's account for chat operations and
// promotes unmodified methods, including slot-scoped schedules and settings.
type deviceChatStorage struct {
	deviceID string
	device   *DeviceInstance
	domainChatStorage.IChatStorageRepository
}

func newDeviceChatStorage(deviceID string, base domainChatStorage.IChatStorageRepository) domainChatStorage.IChatStorageRepository {
	if base == nil {
		return nil
	}
	return bindChatStorage(&DeviceInstance{id: deviceID}, base)
}

// The device is a read-only snapshot shared by the event and its storage calls.
func bindChatStorage(device *DeviceInstance, base domainChatStorage.IChatStorageRepository) *deviceChatStorage {
	scoped := &deviceChatStorage{deviceID: cmp.Or(device.jid, device.id), device: device, IChatStorageRepository: base}
	device.chatStorageRepo = scoped
	return scoped
}

func (r *deviceChatStorage) withDeviceChat(chat *domainChatStorage.Chat) *domainChatStorage.Chat {
	if chat == nil {
		return nil
	}
	if chat.DeviceID == "" {
		chat.DeviceID = r.deviceID
	}
	return chat
}

// Event mapping resolves the partition and LID lookups from its context. Retain
// the client that owns this wrapper even if the live slot has since re-paired.
func (r *deviceChatStorage) storageContext(ctx context.Context) context.Context {
	if device, _ := DeviceFromContext(ctx); device == r.device {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return ContextWithDevice(ctx, r.device)
}

func (r *deviceChatStorage) StoreChat(chat *domainChatStorage.Chat) error {
	return r.IChatStorageRepository.StoreChat(r.withDeviceChat(chat))
}

func (r *deviceChatStorage) StoreChatContext(ctx context.Context, chat *domainChatStorage.Chat) error {
	return r.IChatStorageRepository.StoreChatContext(ctx, r.withDeviceChat(chat))
}

func (r *deviceChatStorage) UpdateGroupSubject(deviceID, groupJID, subject string) (bool, error) {
	return r.IChatStorageRepository.UpdateGroupSubject(cmp.Or(deviceID, r.deviceID), groupJID, subject)
}

func (r *deviceChatStorage) FillGroupSubject(deviceID, groupJID, subject string) error {
	return r.IChatStorageRepository.FillGroupSubject(cmp.Or(deviceID, r.deviceID), groupJID, subject)
}

func (r *deviceChatStorage) GetChatByDevice(deviceID, jid string) (*domainChatStorage.Chat, error) {
	return r.IChatStorageRepository.GetChatByDevice(cmp.Or(deviceID, r.deviceID), jid)
}

func (r *deviceChatStorage) GetChatByDeviceContext(ctx context.Context, deviceID, jid string) (*domainChatStorage.Chat, error) {
	return r.IChatStorageRepository.GetChatByDeviceContext(ctx, cmp.Or(deviceID, r.deviceID), jid)
}

func (r *deviceChatStorage) GetPrivateChatNames(deviceID string) (map[string]string, error) {
	return r.IChatStorageRepository.GetPrivateChatNames(cmp.Or(deviceID, r.deviceID))
}

// A caller may reuse the same filter with several devices.
func (r *deviceChatStorage) scopedChatFilter(filter *domainChatStorage.ChatFilter) *domainChatStorage.ChatFilter {
	if filter == nil {
		return &domainChatStorage.ChatFilter{DeviceID: r.deviceID}
	}
	scoped := *filter
	scoped.DeviceID = cmp.Or(filter.DeviceID, r.deviceID)
	return &scoped
}

func (r *deviceChatStorage) GetChats(filter *domainChatStorage.ChatFilter) ([]*domainChatStorage.Chat, error) {
	return r.IChatStorageRepository.GetChats(r.scopedChatFilter(filter))
}

func (r *deviceChatStorage) GetFilteredChatCount(filter *domainChatStorage.ChatFilter) (int64, error) {
	return r.IChatStorageRepository.GetFilteredChatCount(r.scopedChatFilter(filter))
}

func (r *deviceChatStorage) UpdateMessageMedia(deviceID, chatJID, messageID string, media domainChatStorage.MessageMedia) error {
	return r.IChatStorageRepository.UpdateMessageMedia(cmp.Or(deviceID, r.deviceID), chatJID, messageID, media)
}

func (r *deviceChatStorage) GetMessageByIDAndDevice(deviceID, id string) (*domainChatStorage.Message, error) {
	return r.IChatStorageRepository.GetMessageByIDAndDevice(cmp.Or(deviceID, r.deviceID), id)
}

func (r *deviceChatStorage) GetMessageByIDChatAndDevice(deviceID, chatJID, id string) (*domainChatStorage.Message, error) {
	return r.IChatStorageRepository.GetMessageByIDChatAndDevice(cmp.Or(deviceID, r.deviceID), chatJID, id)
}

func (r *deviceChatStorage) scopedMessageFilter(filter *domainChatStorage.MessageFilter) *domainChatStorage.MessageFilter {
	if filter == nil || filter.DeviceID != "" {
		return filter
	}
	scoped := *filter
	scoped.DeviceID = r.deviceID
	return &scoped
}

func (r *deviceChatStorage) GetMessages(filter *domainChatStorage.MessageFilter) ([]*domainChatStorage.Message, error) {
	return r.IChatStorageRepository.GetMessages(r.scopedMessageFilter(filter))
}

func (r *deviceChatStorage) GetFilteredMessageCount(filter *domainChatStorage.MessageFilter) (int64, error) {
	return r.IChatStorageRepository.GetFilteredMessageCount(r.scopedMessageFilter(filter))
}

func (r *deviceChatStorage) GetOldestMessageByDevice(deviceID, chatJID string) (*domainChatStorage.Message, error) {
	return r.IChatStorageRepository.GetOldestMessageByDevice(cmp.Or(deviceID, r.deviceID), chatJID)
}

func (r *deviceChatStorage) GetNewestMessageAnchor(ctx context.Context, deviceID string, chatJIDs ...string) (*domainChatStorage.Message, error) {
	return r.IChatStorageRepository.GetNewestMessageAnchor(ctx, cmp.Or(deviceID, r.deviceID), chatJIDs...)
}

func (r *deviceChatStorage) GetCallRecords(filter *domainChatStorage.CallRecordFilter) ([]*domainChatStorage.Message, int64, error) {
	if filter != nil && filter.DeviceID == "" {
		scoped := *filter
		scoped.DeviceID = r.deviceID
		filter = &scoped
	}
	return r.IChatStorageRepository.GetCallRecords(filter)
}

func (r *deviceChatStorage) UpsertChatwootMessageLink(link *domainChatStorage.ChatwootMessageLink) error {
	if link != nil && link.DeviceID == "" {
		link.DeviceID = r.deviceID
	}
	return r.IChatStorageRepository.UpsertChatwootMessageLink(link)
}

func (r *deviceChatStorage) GetChatwootMessageLinkByWhatsAppID(deviceID, waMessageID string) (*domainChatStorage.ChatwootMessageLink, error) {
	return r.IChatStorageRepository.GetChatwootMessageLinkByWhatsAppID(cmp.Or(deviceID, r.deviceID), waMessageID)
}

func (r *deviceChatStorage) ListChatwootMessageLinksByChatwootID(deviceID string, chatwootMessageID int) ([]*domainChatStorage.ChatwootMessageLink, error) {
	return r.IChatStorageRepository.ListChatwootMessageLinksByChatwootID(cmp.Or(deviceID, r.deviceID), chatwootMessageID)
}

func (r *deviceChatStorage) GetChatwootMessageLinkForReply(filter domainChatStorage.ChatwootReplyLinkFilter) (*domainChatStorage.ChatwootMessageLink, error) {
	if filter.DeviceID == "" {
		filter.DeviceID = r.deviceID
	}
	return r.IChatStorageRepository.GetChatwootMessageLinkForReply(filter)
}

func (r *deviceChatStorage) GetLatestUnreadChatwootMessageLinkByChat(deviceID, waChatJID string) (*domainChatStorage.ChatwootMessageLink, error) {
	return r.IChatStorageRepository.GetLatestUnreadChatwootMessageLinkByChat(cmp.Or(deviceID, r.deviceID), waChatJID)
}

func (r *deviceChatStorage) GetLatestOutgoingChatwootMessageLinkByChat(deviceID, waChatJID string, configID int64, accountID, inboxID int) (*domainChatStorage.ChatwootMessageLink, error) {
	return latestDeliveredChatwootReply(r.IChatStorageRepository, deviceID, waChatJID, configID, accountID, inboxID)
}

func latestDeliveredChatwootReply(repo domainChatStorage.IChatStorageRepository, deviceID, chatJID string, configID int64, accountID, inboxID int) (*domainChatStorage.ChatwootMessageLink, error) {
	lookup, ok := repo.(domainChatStorage.DeliveredReplyLookup)
	if !ok {
		return nil, nil
	}
	return lookup.GetLatestOutgoingChatwootMessageLinkByChat(deviceID, chatJID, configID, accountID, inboxID)
}

func (r *deviceChatStorage) EnqueueChatwootForwardEvent(event *domainChatStorage.ChatwootForwardEvent) error {
	if event != nil && event.DeviceID == "" {
		event.DeviceID = r.deviceID
	}
	return r.IChatStorageRepository.EnqueueChatwootForwardEvent(event)
}

func (r *deviceChatStorage) UpsertPollDefinition(definition *domainChatStorage.PollDefinition) error {
	if definition != nil && definition.DeviceID == "" {
		definition.DeviceID = r.deviceID
	}
	return r.IChatStorageRepository.UpsertPollDefinition(definition)
}

func (r *deviceChatStorage) GetPollDefinition(deviceID, chatJID, pollMessageID string) (*domainChatStorage.PollDefinition, error) {
	return r.IChatStorageRepository.GetPollDefinition(cmp.Or(deviceID, r.deviceID), chatJID, pollMessageID)
}

func (r *deviceChatStorage) GetPollDefinitionByIDAndDevice(deviceID, pollMessageID string) (*domainChatStorage.PollDefinition, error) {
	return r.IChatStorageRepository.GetPollDefinitionByIDAndDevice(cmp.Or(deviceID, r.deviceID), pollMessageID)
}

func (r *deviceChatStorage) AppendPollOption(deviceID, chatJID, pollMessageID string, option domainChatStorage.PollOption) error {
	return r.IChatStorageRepository.AppendPollOption(cmp.Or(deviceID, r.deviceID), chatJID, pollMessageID, option)
}
