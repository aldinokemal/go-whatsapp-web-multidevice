package whatsapp

import (
	"cmp"
	"context"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// deviceChatStorage wraps a base repository and injects device_id into operations
// to keep chat/message separation per device without importing chatstorage to avoid cycles.
type deviceChatStorage struct {
	deviceID string
	device   *DeviceInstance
	base     domainChatStorage.IChatStorageRepository
}

func newDeviceChatStorage(deviceID string, base domainChatStorage.IChatStorageRepository) domainChatStorage.IChatStorageRepository {
	if base == nil {
		return nil
	}
	return bindChatStorage(&DeviceInstance{id: deviceID}, base)
}

// The device is a read-only snapshot shared by the event and its storage calls.
func bindChatStorage(device *DeviceInstance, base domainChatStorage.IChatStorageRepository) *deviceChatStorage {
	scoped := &deviceChatStorage{deviceID: cmp.Or(device.jid, device.id), device: device, base: base}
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

// SQLite resolves both the partition and LID lookups from its context. Retain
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

func (r *deviceChatStorage) CreateMessage(ctx context.Context, evt *events.Message) error {
	return r.base.CreateMessage(r.storageContext(ctx), evt)
}

func (r *deviceChatStorage) CreateReaction(ctx context.Context, evt *events.Message) error {
	return r.base.CreateReaction(r.storageContext(ctx), evt)
}

func (r *deviceChatStorage) GetReactionForEvent(ctx context.Context, evt *events.Message) (*domainChatStorage.Reaction, error) {
	return r.base.GetReactionForEvent(r.storageContext(ctx), evt)
}

func (r *deviceChatStorage) CreateIncomingCallRecord(ctx context.Context, evt *events.CallOffer, autoRejected bool) error {
	return r.base.CreateIncomingCallRecord(r.storageContext(ctx), evt, autoRejected)
}

func (r *deviceChatStorage) StoreChat(chat *domainChatStorage.Chat) error {
	return r.base.StoreChat(r.withDeviceChat(chat))
}

func (r *deviceChatStorage) UpdateGroupSubject(deviceID, groupJID, subject string) (bool, error) {
	if deviceID == "" {
		deviceID = r.deviceID
	}
	return r.base.UpdateGroupSubject(deviceID, groupJID, subject)
}

func (r *deviceChatStorage) FillGroupSubject(deviceID, groupJID, subject string) error {
	if deviceID == "" {
		deviceID = r.deviceID
	}
	return r.base.FillGroupSubject(deviceID, groupJID, subject)
}

func (r *deviceChatStorage) GetChat(jid string) (*domainChatStorage.Chat, error) {
	return r.base.GetChatByDevice(r.deviceID, jid)
}

func (r *deviceChatStorage) GetChatByDevice(deviceID, jid string) (*domainChatStorage.Chat, error) {
	return r.base.GetChatByDevice(deviceID, jid)
}

func (r *deviceChatStorage) GetPrivateChatNames(deviceID string) (map[string]string, error) {
	if deviceID == "" {
		deviceID = r.deviceID
	}
	return r.base.GetPrivateChatNames(deviceID)
}

func (r *deviceChatStorage) GetChats(filter *domainChatStorage.ChatFilter) ([]*domainChatStorage.Chat, error) {
	if filter != nil && filter.DeviceID == "" {
		filter.DeviceID = r.deviceID
	}
	return r.base.GetChats(filter)
}

func (r *deviceChatStorage) DeleteChat(jid string) error {
	return r.base.DeleteChatByDevice(r.deviceID, jid)
}

func (r *deviceChatStorage) DeleteChatByDevice(deviceID, jid string) error {
	return r.base.DeleteChatByDevice(deviceID, jid)
}

func (r *deviceChatStorage) StoreMessage(message *domainChatStorage.Message) error {
	return r.base.StoreMessage(message)
}

func (r *deviceChatStorage) StoreMessageEdit(edit *domainChatStorage.MessageEdit) error {
	if edit != nil && edit.DeviceID == "" {
		edit.DeviceID = r.deviceID
	}
	return r.base.StoreMessageEdit(edit)
}

func (r *deviceChatStorage) StoreMessagesBatch(messages []*domainChatStorage.Message) error {
	return r.base.StoreMessagesBatch(messages)
}

func (r *deviceChatStorage) UpdateMessageMedia(deviceID, chatJID, messageID string, media domainChatStorage.MessageMedia) error {
	if deviceID == "" {
		deviceID = r.deviceID
	}
	return r.base.UpdateMessageMedia(deviceID, chatJID, messageID, media)
}

// GetMessageByID is scoped to this device, like every other read on the
// wrapper: the base lookup by ID alone can return another device's row.
func (r *deviceChatStorage) GetMessageByID(id string) (*domainChatStorage.Message, error) {
	return r.base.GetMessageByIDAndDevice(r.deviceID, id)
}

func (r *deviceChatStorage) GetMessageByIDAndDevice(deviceID, id string) (*domainChatStorage.Message, error) {
	targetDeviceID := deviceID
	if targetDeviceID == "" {
		targetDeviceID = r.deviceID
	}
	return r.base.GetMessageByIDAndDevice(targetDeviceID, id)
}

func (r *deviceChatStorage) GetMessageByIDChatAndDevice(deviceID, chatJID, id string) (*domainChatStorage.Message, error) {
	targetDeviceID := deviceID
	if targetDeviceID == "" {
		targetDeviceID = r.deviceID
	}
	return r.base.GetMessageByIDChatAndDevice(targetDeviceID, chatJID, id)
}

func (r *deviceChatStorage) GetMessageEdits(originalMessageID, deviceID string) ([]*domainChatStorage.MessageEdit, error) {
	targetDeviceID := deviceID
	if targetDeviceID == "" {
		targetDeviceID = r.deviceID
	}
	return r.base.GetMessageEdits(originalMessageID, targetDeviceID)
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
	return r.base.GetMessages(r.scopedMessageFilter(filter))
}

func (r *deviceChatStorage) GetFilteredMessageCount(filter *domainChatStorage.MessageFilter) (int64, error) {
	return r.base.GetFilteredMessageCount(r.scopedMessageFilter(filter))
}

func (r *deviceChatStorage) GetOldestMessageByDevice(deviceID, chatJID string) (*domainChatStorage.Message, error) {
	targetDeviceID := deviceID
	if targetDeviceID == "" {
		targetDeviceID = r.deviceID
	}
	return r.base.GetOldestMessageByDevice(targetDeviceID, chatJID)
}

func (r *deviceChatStorage) GetNewestMessageAnchor(ctx context.Context, deviceID string, chatJIDs ...string) (*domainChatStorage.Message, error) {
	if deviceID == "" {
		deviceID = r.deviceID
	}
	return r.base.GetNewestMessageAnchor(ctx, deviceID, chatJIDs...)
}

func (r *deviceChatStorage) SearchMessages(deviceID, chatJID, searchText string, limit int) ([]*domainChatStorage.Message, error) {
	targetDeviceID := deviceID
	if targetDeviceID == "" {
		targetDeviceID = r.deviceID
	}
	return r.base.SearchMessages(targetDeviceID, chatJID, searchText, limit)
}

func (r *deviceChatStorage) GetCallRecords(filter *domainChatStorage.CallRecordFilter) ([]*domainChatStorage.Message, int64, error) {
	if filter != nil && filter.DeviceID == "" {
		filter.DeviceID = r.deviceID
	}
	return r.base.GetCallRecords(filter)
}

func (r *deviceChatStorage) DeleteMessage(id, chatJID string) error {
	return r.base.DeleteMessageByDevice(r.deviceID, id, chatJID)
}

func (r *deviceChatStorage) DeleteMessageByDevice(deviceID, id, chatJID string) error {
	return r.base.DeleteMessageByDevice(deviceID, id, chatJID)
}

func (r *deviceChatStorage) UpsertChatwootMessageLink(link *domainChatStorage.ChatwootMessageLink) error {
	if link != nil && link.DeviceID == "" {
		link.DeviceID = r.deviceID
	}
	return r.base.UpsertChatwootMessageLink(link)
}

func (r *deviceChatStorage) GetChatwootMessageLinkByWhatsAppID(deviceID, waMessageID string) (*domainChatStorage.ChatwootMessageLink, error) {
	targetDeviceID := deviceID
	if targetDeviceID == "" {
		targetDeviceID = r.deviceID
	}
	return r.base.GetChatwootMessageLinkByWhatsAppID(targetDeviceID, waMessageID)
}

func (r *deviceChatStorage) ListChatwootMessageLinksByChatwootID(deviceID string, chatwootMessageID int) ([]*domainChatStorage.ChatwootMessageLink, error) {
	targetDeviceID := deviceID
	if targetDeviceID == "" {
		targetDeviceID = r.deviceID
	}
	return r.base.ListChatwootMessageLinksByChatwootID(targetDeviceID, chatwootMessageID)
}

func (r *deviceChatStorage) GetChatwootMessageLinkForReply(filter domainChatStorage.ChatwootReplyLinkFilter) (*domainChatStorage.ChatwootMessageLink, error) {
	if filter.DeviceID == "" {
		filter.DeviceID = r.deviceID
	}
	return r.base.GetChatwootMessageLinkForReply(filter)
}

func (r *deviceChatStorage) GetLatestChatwootMessageLinkByConversation(conversationID, accountID int, allowLegacyZero bool, configID int64) (*domainChatStorage.ChatwootMessageLink, error) {
	return r.base.GetLatestChatwootMessageLinkByConversation(conversationID, accountID, allowLegacyZero, configID)
}

func (r *deviceChatStorage) BackfillChatwootMessageLinkAccount(accountID int) (int64, error) {
	return r.base.BackfillChatwootMessageLinkAccount(accountID)
}

func (r *deviceChatStorage) CountChatwootMessageLinksByConfig(configID int64) (int, error) {
	return r.base.CountChatwootMessageLinksByConfig(configID)
}

func (r *deviceChatStorage) DeleteChatwootMessageLinksByConfig(configID int64) error {
	return r.base.DeleteChatwootMessageLinksByConfig(configID)
}

func (r *deviceChatStorage) SaveChatwootDeviceConfig(cfg *domainChatStorage.ChatwootDeviceConfig) error {
	return r.base.SaveChatwootDeviceConfig(cfg)
}

func (r *deviceChatStorage) UpdateChatwootDeviceConfigJID(deviceID, deviceJID string) (bool, error) {
	return r.base.UpdateChatwootDeviceConfigJID(deviceID, deviceJID)
}

func (r *deviceChatStorage) GetChatwootDeviceConfig(deviceID string) (*domainChatStorage.ChatwootDeviceConfig, error) {
	return r.base.GetChatwootDeviceConfig(deviceID)
}

func (r *deviceChatStorage) GetChatwootDeviceConfigByIdentifier(identifier string) (*domainChatStorage.ChatwootDeviceConfig, error) {
	return r.base.GetChatwootDeviceConfigByIdentifier(identifier)
}

func (r *deviceChatStorage) GetChatwootDeviceConfigByInbox(accountID, inboxID int) (*domainChatStorage.ChatwootDeviceConfig, error) {
	return r.base.GetChatwootDeviceConfigByInbox(accountID, inboxID)
}

func (r *deviceChatStorage) ListChatwootDeviceConfigs() ([]*domainChatStorage.ChatwootDeviceConfig, error) {
	return r.base.ListChatwootDeviceConfigs()
}

func (r *deviceChatStorage) ListChatwootDeviceConfigsPage(ctx context.Context, request pagination.Request) (pagination.Page[*domainChatStorage.ChatwootDeviceConfig], error) {
	return r.base.ListChatwootDeviceConfigsPage(ctx, request)
}

func (r *deviceChatStorage) DeleteChatwootDeviceConfig(deviceID string) error {
	return r.base.DeleteChatwootDeviceConfig(deviceID)
}

func (r *deviceChatStorage) CountChatwootDeviceConfigs() (int, error) {
	return r.base.CountChatwootDeviceConfigs()
}

func (r *deviceChatStorage) GetLatestUnreadChatwootMessageLinkByChat(deviceID, waChatJID string) (*domainChatStorage.ChatwootMessageLink, error) {
	targetDeviceID := deviceID
	if targetDeviceID == "" {
		targetDeviceID = r.deviceID
	}
	return r.base.GetLatestUnreadChatwootMessageLinkByChat(targetDeviceID, waChatJID)
}

func (r *deviceChatStorage) GetLatestOutgoingChatwootMessageLinkByChat(deviceID, waChatJID string, configID int64, accountID, inboxID int) (*domainChatStorage.ChatwootMessageLink, error) {
	return latestDeliveredChatwootReply(r.base, deviceID, waChatJID, configID, accountID, inboxID)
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
	return r.base.EnqueueChatwootForwardEvent(event)
}

func (r *deviceChatStorage) ListDueChatwootForwardEvents(now time.Time, limit int) ([]*domainChatStorage.ChatwootForwardEvent, error) {
	return r.base.ListDueChatwootForwardEvents(now, limit)
}

func (r *deviceChatStorage) MarkChatwootForwardEventFailed(id int64, lastError string, nextAttemptAt time.Time) error {
	return r.base.MarkChatwootForwardEventFailed(id, lastError, nextAttemptAt)
}

func (r *deviceChatStorage) MarkChatwootForwardEventDone(id int64) error {
	return r.base.MarkChatwootForwardEventDone(id)
}

// Scheduled sends are keyed by the registry slot alias, which r.deviceID (a
// storage JID once logged in) is not, so these pass device IDs through as-is.
func (r *deviceChatStorage) CreateScheduledSend(job *domainChatStorage.ScheduledSend) error {
	return r.base.CreateScheduledSend(job)
}

func (r *deviceChatStorage) ListScheduledSends(filter domainChatStorage.ScheduledSendFilter) ([]*domainChatStorage.ScheduledSend, error) {
	return r.base.ListScheduledSends(filter)
}

func (r *deviceChatStorage) CountScheduledSends(filter domainChatStorage.ScheduledSendFilter) (int, error) {
	return r.base.CountScheduledSends(filter)
}

func (r *deviceChatStorage) GetScheduledSend(deviceID, id string) (*domainChatStorage.ScheduledSend, error) {
	return r.base.GetScheduledSend(deviceID, id)
}

func (r *deviceChatStorage) ClaimNextScheduledSend(now, leaseUntil time.Time, leaseToken string) (*domainChatStorage.ScheduledSend, error) {
	return r.base.ClaimNextScheduledSend(now, leaseUntil, leaseToken)
}

func (r *deviceChatStorage) ClaimExpiredScheduledSend(now, leaseUntil time.Time, leaseToken string) (*domainChatStorage.ScheduledSend, error) {
	return r.base.ClaimExpiredScheduledSend(now, leaseUntil, leaseToken)
}

func (r *deviceChatStorage) ListScheduledSendIDs() ([]string, error) {
	return r.base.ListScheduledSendIDs()
}

func (r *deviceChatStorage) SetScheduledSendPendingAttempt(id, leaseToken, messageID string, pollSecret []byte, now time.Time) (bool, error) {
	return r.base.SetScheduledSendPendingAttempt(id, leaseToken, messageID, pollSecret, now)
}

func (r *deviceChatStorage) ClearScheduledSendPendingMessageID(deviceID, id string) error {
	return r.base.ClearScheduledSendPendingMessageID(deviceID, id)
}

func (r *deviceChatStorage) RetryScheduledSend(id, leaseToken, lastError string, attempts int, nextRunAt time.Time) error {
	return r.base.RetryScheduledSend(id, leaseToken, lastError, attempts, nextRunAt)
}

func (r *deviceChatStorage) CompleteScheduledSend(id, leaseToken, status, lastMessageID string, occurrenceCount int, nextRunAt *time.Time) error {
	return r.base.CompleteScheduledSend(id, leaseToken, status, lastMessageID, occurrenceCount, nextRunAt)
}

func (r *deviceChatStorage) FailScheduledSend(id, leaseToken, lastError string) error {
	return r.base.FailScheduledSend(id, leaseToken, lastError)
}

func (r *deviceChatStorage) SetScheduledSendStatus(deviceID, id string, from []string, status string, nextRunAt *time.Time) (bool, error) {
	return r.base.SetScheduledSendStatus(deviceID, id, from, status, nextRunAt)
}

func (r *deviceChatStorage) StoreSentMessageWithContext(ctx context.Context, messageID string, senderJID string, recipientJID string, content string, timestamp time.Time, msg *waE2E.Message) error {
	return r.base.StoreSentMessageWithContext(r.storageContext(ctx), messageID, senderJID, recipientJID, content, timestamp, msg)
}

func (r *deviceChatStorage) UpsertPollDefinition(definition *domainChatStorage.PollDefinition) error {
	if definition != nil && definition.DeviceID == "" {
		definition.DeviceID = r.deviceID
	}
	return r.base.UpsertPollDefinition(definition)
}

func (r *deviceChatStorage) GetPollDefinition(deviceID, chatJID, pollMessageID string) (*domainChatStorage.PollDefinition, error) {
	targetDeviceID := deviceID
	if targetDeviceID == "" {
		targetDeviceID = r.deviceID
	}
	return r.base.GetPollDefinition(targetDeviceID, chatJID, pollMessageID)
}

func (r *deviceChatStorage) GetPollDefinitionByIDAndDevice(deviceID, pollMessageID string) (*domainChatStorage.PollDefinition, error) {
	targetDeviceID := deviceID
	if targetDeviceID == "" {
		targetDeviceID = r.deviceID
	}
	return r.base.GetPollDefinitionByIDAndDevice(targetDeviceID, pollMessageID)
}

func (r *deviceChatStorage) AppendPollOption(deviceID, chatJID, pollMessageID string, option domainChatStorage.PollOption) error {
	targetDeviceID := deviceID
	if targetDeviceID == "" {
		targetDeviceID = r.deviceID
	}
	return r.base.AppendPollOption(targetDeviceID, chatJID, pollMessageID, option)
}

func (r *deviceChatStorage) GetChatMessageCount(chatJID string) (int64, error) {
	return r.base.GetChatMessageCountByDevice(r.deviceID, chatJID)
}

func (r *deviceChatStorage) GetChatMessageCountByDevice(deviceID, chatJID string) (int64, error) {
	return r.base.GetChatMessageCountByDevice(deviceID, chatJID)
}

func (r *deviceChatStorage) GetTotalMessageCount() (int64, error) {
	return r.base.GetTotalMessageCount()
}

func (r *deviceChatStorage) GetTotalChatCount() (int64, error) {
	return r.base.GetTotalChatCount()
}

func (r *deviceChatStorage) GetFilteredChatCount(filter *domainChatStorage.ChatFilter) (int64, error) {
	if filter != nil && filter.DeviceID == "" {
		filter.DeviceID = r.deviceID
	}
	return r.base.GetFilteredChatCount(filter)
}

func (r *deviceChatStorage) GetChatNameWithPushName(jid types.JID, chatJID string, senderUser string, pushName string) string {
	return r.base.GetChatNameWithPushNameByDevice(r.deviceID, jid, chatJID, senderUser, pushName)
}

func (r *deviceChatStorage) GetChatNameWithPushNameByDevice(deviceID string, jid types.JID, chatJID string, senderUser string, pushName string) string {
	return r.base.GetChatNameWithPushNameByDevice(deviceID, jid, chatJID, senderUser, pushName)
}

func (r *deviceChatStorage) GetStorageStatistics() (chatCount int64, messageCount int64, err error) {
	return r.base.GetStorageStatistics()
}

func (r *deviceChatStorage) TruncateAllChats() error {
	return r.base.TruncateAllChats()
}

func (r *deviceChatStorage) TruncateAllDataWithLogging(logPrefix string) error {
	return r.base.TruncateAllDataWithLogging(logPrefix)
}

func (r *deviceChatStorage) InitializeSchema() error {
	return r.base.InitializeSchema()
}

func (r *deviceChatStorage) DeleteDeviceData(deviceID string) error {
	if r.base == nil {
		return nil
	}
	target := deviceID
	if target == "" {
		target = r.deviceID
	}
	return r.base.DeleteDeviceData(target)
}

func (r *deviceChatStorage) SaveDeviceRecord(record *domainChatStorage.DeviceRecord) error {
	return r.base.SaveDeviceRecord(record)
}

func (r *deviceChatStorage) ListDeviceRecords() ([]*domainChatStorage.DeviceRecord, error) {
	return r.base.ListDeviceRecords()
}

// GetDeviceRecord delegates to the base repository.
func (r *deviceChatStorage) GetDeviceRecord(deviceID string) (*domainChatStorage.DeviceRecord, error) {
	return r.base.GetDeviceRecord(deviceID)
}

// GetDeviceRecordByJID fetches a device record by its JID.
func (r *deviceChatStorage) GetDeviceRecordByJID(jid string) (*domainChatStorage.DeviceRecord, error) {
	return r.base.GetDeviceRecordByJID(jid)
}

// DeleteDeviceRecord delegates to the base repository.
func (r *deviceChatStorage) DeleteDeviceRecord(deviceID string) error {
	return r.base.DeleteDeviceRecord(deviceID)
}

// SetDeviceWebhookURL sets or clears the webhook URL for a device.
// Pass a nil webhookURL to clear the device-specific webhook (falls back to global).
// Pass a non-nil string pointer to set a device-specific webhook override.
func (r *deviceChatStorage) SetDeviceWebhookURL(deviceID string, webhookURL *string) error {
	return r.base.SetDeviceWebhookURL(deviceID, webhookURL)
}

// GetDeviceWebhookURL retrieves the configured webhook URL for a device.
// Returns nil if no device-specific webhook is set (caller should use global).
func (r *deviceChatStorage) GetDeviceWebhookURL(deviceID string) (*string, error) {
	return r.base.GetDeviceWebhookURL(deviceID)
}

// SetDeviceWebhookConfig sets the complete webhook configuration for a device.
func (r *deviceChatStorage) SetDeviceWebhookConfig(deviceID string, config *domainChatStorage.DeviceWebhookConfig) error {
	return r.base.SetDeviceWebhookConfig(deviceID, config)
}

// GetDeviceWebhookConfig retrieves the complete webhook configuration for a device.
func (r *deviceChatStorage) GetDeviceWebhookConfig(ctx context.Context, deviceID string) (*domainChatStorage.DeviceWebhookConfig, error) {
	return r.base.GetDeviceWebhookConfig(ctx, deviceID)
}

// SetDeviceProxyURL stores the device's outbound proxy.
func (r *deviceChatStorage) SetDeviceProxyURL(deviceID, proxyURL string) error {
	return r.base.SetDeviceProxyURL(deviceID, proxyURL)
}

// GetDeviceProxyURL returns the device's own proxy, or "".
func (r *deviceChatStorage) GetDeviceProxyURL(deviceID string) (string, error) {
	return r.base.GetDeviceProxyURL(deviceID)
}
