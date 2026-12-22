package whatsapp

import (
	"cmp"
	"context"
	"strings"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

func handleHistorySync(ctx context.Context, evt *events.HistorySync, chatStorageRepo domainChatStorage.IChatStorageRepository, client *whatsmeow.Client) {
	if client == nil || client.Store == nil || client.Store.ID == nil {
		log.Warnf("Skipping history sync handling: WhatsApp client not initialized")
		return
	}

	if chatStorageRepo != nil {
		if err := processHistorySync(ctx, evt.Data, chatStorageRepo, client); err != nil {
			log.Errorf("Failed to process history sync to database: %v", err)
		}
	}
}

// processHistorySync processes history sync data and stores messages in the database
func processHistorySync(ctx context.Context, data *waHistorySync.HistorySync, chatStorageRepo domainChatStorage.IChatStorageRepository, client *whatsmeow.Client) error {
	if data == nil {
		return nil
	}

	syncType := data.GetSyncType()
	log.Infof("Processing history sync type: %s", syncType.String())

	switch syncType {
	case waHistorySync.HistorySync_INITIAL_BOOTSTRAP, waHistorySync.HistorySync_RECENT, waHistorySync.HistorySync_ON_DEMAND:
		// Process conversation messages. ON_DEMAND is the phone's reply to a
		// history sync request built with Client.BuildHistorySyncRequest (older
		// messages fetched on demand, e.g. "load older messages"); it carries
		// conversations in the same shape as INITIAL_BOOTSTRAP/RECENT.
		return processConversationMessages(ctx, data, chatStorageRepo, client)
	case waHistorySync.HistorySync_PUSH_NAME:
		// Process push names to update chat names
		return processPushNames(ctx, data, chatStorageRepo, client)
	default:
		// Other sync types are not needed for message storage
		log.Debugf("Skipping history sync type: %s", syncType.String())
		return nil
	}
}

// processConversationMessages processes and stores conversation messages from history sync
func processConversationMessages(ctx context.Context, data *waHistorySync.HistorySync, chatStorageRepo domainChatStorage.IChatStorageRepository, client *whatsmeow.Client) error {
	conversations := data.GetConversations()
	log.Infof("Processing %d conversations from history sync", len(conversations))

	deviceID := StorageDeviceID(ctx, client)
	lidToPN := historySyncLIDMap(data)

	// The contact store is authoritative for chat names; the conversation's own
	// DisplayName is not. The resolver caches contacts, so build it once.
	chatNameResolver := NewChatDisplayNameResolver(ctx, client)

	for _, conv := range conversations {
		rawChatJID := conv.GetID()
		if rawChatJID == "" {
			continue
		}

		// Parse JID to get proper format
		jid, err := types.ParseJID(rawChatJID)
		if err != nil {
			log.Warnf("Failed to parse JID %s: %v", rawChatJID, err)
			continue
		}

		// Normalize JID (convert @lid to @s.whatsapp.net if possible)
		jid = normalizeHistoryJID(ctx, jid, client, lidToPN)
		chatJID := jid.String()

		chatName := historyChatName(ctx, chatStorageRepo, chatNameResolver, deviceID, jid, conv)

		// Extract ephemeral expiration from conversation
		ephemeralExpiration := conv.GetEphemeralExpiration()

		// Process messages in the conversation
		messages := conv.GetMessages()
		log.Debugf("Processing %d messages for chat %s", len(messages), chatJID)

		// Collect messages and reactions for batch processing
		var messageBatch []*domainChatStorage.Message
		standaloneReactions := make(map[historyReactionKey]*domainChatStorage.Reaction)
		var standaloneOrder []historyReactionKey
		embeddedReactions := make(map[historyReactionKey]*domainChatStorage.Reaction)
		var embeddedOrder []historyReactionKey
		var latestTimestamp time.Time

		for _, histMsg := range messages {
			msg := histMsg.GetMessage()
			messageID := msg.GetKey().GetID()
			if messageID == "" {
				continue
			}
			isFromMe := msg.GetKey().GetFromMe()
			senderJID, sender := historySender(ctx, client, jid, msg)
			if sender == "" {
				log.Warnf("Skipping history message %s in chat %s: sender unavailable", sanitizeLogText(messageID), chatJID)
				continue
			}

			// Convert timestamp from Unix seconds to time.Time
			// WhatsApp history sync timestamps are in seconds, not milliseconds
			timestamp := time.Unix(int64(msg.GetMessageTimestamp()), 0)

			if reaction := utils.UnwrapMessage(msg.GetMessage()).GetReactionMessage(); reaction != nil {
				if senderJID.IsEmpty() {
					log.Warnf("Skipping reaction %s with invalid sender %q", sanitizeLogText(messageID), sender)
					continue
				}

				if targetID := reaction.GetKey().GetID(); targetID != "" {
					reactorJID := normalizeHistoryJID(ctx, senderJID, client, lidToPN).ToNonAD()
					rec := &domainChatStorage.Reaction{
						DeviceID: deviceID, ChatJID: chatJID, MessageID: targetID, ReactorJID: reactorJID.String(),
						IsFromMe: isFromMe, Emoji: reaction.GetText(), Timestamp: timestamp,
					}
					recordLatestHistoryReaction(standaloneReactions, &standaloneOrder, rec)
				}
				if timestamp.After(latestTimestamp) {
					latestTimestamp = timestamp
				}
				continue
			}

			message := &domainChatStorage.Message{
				ID: messageID, ChatJID: chatJID, DeviceID: deviceID, Sender: sender, Timestamp: timestamp,
				IsFromMe: isFromMe, Content: utils.ExtractMessageTextFromProto(msg.GetMessage()),
			}
			messageMetadata(message, msg.GetMessage())
			if message.Content == "" && message.MediaType == "" {
				continue
			}
			if timestamp.After(latestTimestamp) {
				latestTimestamp = timestamp
			}
			messageBatch = append(messageBatch, message)
			if rawReactions := msg.GetReactions(); len(rawReactions) > 0 {
				for _, rec := range historyEmbeddedReactions(ctx, client, deviceID, jid, messageID, timestamp, rawReactions, lidToPN) {
					recordLatestHistoryReaction(embeddedReactions, &embeddedOrder, rec)
				}
			}
		}

		for _, key := range standaloneOrder {
			rec := standaloneReactions[key]
			if err := storeHistoryReactionIfNewer(ctx, chatStorageRepo, rec); err != nil {
				log.Warnf("Failed to store history reaction on %s for chat %s: %v", sanitizeLogText(rec.MessageID), sanitizeLogText(chatJID), err)
			}
		}

		if len(messageBatch) == 0 {
			continue
		}
		chat := &domainChatStorage.Chat{
			DeviceID:            deviceID,
			JID:                 chatJID,
			Name:                chatName,
			LastMessageTime:     latestTimestamp,
			EphemeralExpiration: ephemeralExpiration,
		}

		if data.GetSyncType() != waHistorySync.HistorySync_ON_DEMAND || mergeOnDemandChat(chatStorageRepo, chat) {
			if err := StoreChatWithGroupSubject(ctx, chatStorageRepo, chat); err != nil {
				log.Warnf("Failed to store chat %s: %v", chatJID, err)
				continue
			}
		}

		// Store messages in batch
		if err := chatStorageRepo.StoreMessagesBatch(messageBatch); err != nil {
			log.Warnf("Failed to store messages batch for chat %s: %v", chatJID, err)
		} else {
			log.Debugf("Stored %d messages for chat %s", len(messageBatch), chatJID)
			for _, key := range embeddedOrder {
				rec := embeddedReactions[key]
				// A newer or equal standalone reaction/removal in the same sync wins over an older embedded snapshot.
				if standalone, ok := standaloneReactions[key]; ok && !rec.Timestamp.After(standalone.Timestamp) {
					continue
				}
				if err := storeHistoryReactionIfNewer(ctx, chatStorageRepo, rec); err != nil {
					log.Warnf("Failed to store embedded history reaction on %s for chat %s: %v", sanitizeLogText(rec.MessageID), sanitizeLogText(chatJID), err)
				}
			}
		}
	}

	return nil
}

type historyReactionKey struct {
	messageID  string
	reactorJID string
}

func recordLatestHistoryReaction(dst map[historyReactionKey]*domainChatStorage.Reaction, order *[]historyReactionKey, rec *domainChatStorage.Reaction) {
	key := historyReactionKey{messageID: rec.MessageID, reactorJID: rec.ReactorJID}
	existing, exists := dst[key]
	if !exists {
		*order = append(*order, key)
		dst[key] = rec
		return
	}
	if !rec.Timestamp.Before(existing.Timestamp) {
		dst[key] = rec
	}
}

// storeHistoryReactionIfNewer avoids letting an older historical reaction or
// removal overwrite a strictly newer reaction already stored in the database.
func storeHistoryReactionIfNewer(ctx context.Context, repo domainChatStorage.IChatStorageRepository, reaction *domainChatStorage.Reaction) error {
	existing, err := repo.GetReaction(ctx, reaction)
	if err != nil {
		log.Warnf("Failed to check existing reaction on %s for chat %s: %v", sanitizeLogText(reaction.MessageID), sanitizeLogText(reaction.ChatJID), err)
	} else if existing != nil && existing.Timestamp.After(reaction.Timestamp) {
		return nil
	}
	return repo.StoreReaction(reaction)
}

// historySyncLIDMap extracts @lid -> @s.whatsapp.net mappings shipped inside
// the HistorySync payload itself, covering the window where whatsmeow's async
// LID persistence has not finished writing them to its store yet.
func historySyncLIDMap(data *waHistorySync.HistorySync) map[string]types.JID {
	mappings := data.GetPhoneNumberToLidMappings()
	if len(mappings) == 0 {
		return nil
	}
	out := make(map[string]types.JID, len(mappings))
	for _, m := range mappings {
		if m == nil {
			continue
		}
		lidJID, errL := types.ParseJID(m.GetLidJID())
		pnJID, errP := types.ParseJID(m.GetPnJID())
		if errL != nil || errP != nil || lidJID.User == "" || pnJID.User == "" {
			continue
		}
		if lidJID.Server == types.HiddenUserServer && pnJID.Server == types.DefaultUserServer {
			out[lidJID.ToNonAD().String()] = pnJID.ToNonAD()
		}
	}
	return out
}

func normalizeHistoryJID(ctx context.Context, jid types.JID, client *whatsmeow.Client, lidToPN map[string]types.JID) types.JID {
	if jid.Server == types.HiddenUserServer && len(lidToPN) > 0 {
		if pn, ok := lidToPN[jid.ToNonAD().String()]; ok {
			return pn
		}
	}
	return NormalizeJIDFromLID(ctx, jid, client)
}

func isValidHistoryReactorJID(jid types.JID) bool {
	return jid.User != "" && isPrivateChat(jid)
}

// historyEmbeddedReactions converts WebMessageInfo.Reactions attached to a
// synced message into chatstorage Reaction records. WhatsApp history sync
// primarily embeds historical reactions on the parent WebMessageInfo rather
// than emitting standalone ReactionMessage entries.
func historyEmbeddedReactions(
	ctx context.Context,
	client *whatsmeow.Client,
	deviceID string,
	chat types.JID,
	messageID string,
	fallbackTimestamp time.Time,
	rawReactions []*waWeb.Reaction,
	lidToPN map[string]types.JID,
) []*domainChatStorage.Reaction {
	chatJID := chat.String()
	reactions := make([]*domainChatStorage.Reaction, 0, len(rawReactions))
	for _, raw := range rawReactions {
		if raw == nil || raw.Text == nil {
			continue
		}
		key := raw.GetKey()
		if key == nil || (key.GetID() == "" && !key.GetFromMe() && key.GetParticipant() == "") {
			log.Warnf("Skipping embedded reaction on %s in chat %s: incomplete key", sanitizeLogText(messageID), sanitizeLogText(chatJID))
			continue
		}
		reactorJID, isFromMe := historyReactionSender(ctx, client, chat, key, lidToPN)
		if !isValidHistoryReactorJID(reactorJID) {
			log.Warnf("Skipping embedded reaction on %s in chat %s: reactor unavailable", sanitizeLogText(messageID), sanitizeLogText(chatJID))
			continue
		}
		reactionTS := fallbackTimestamp
		if tsMS := raw.GetSenderTimestampMS(); tsMS > 0 {
			reactionTS = time.UnixMilli(tsMS)
		}
		reactions = append(reactions, &domainChatStorage.Reaction{
			DeviceID:   deviceID,
			ChatJID:    chatJID,
			MessageID:  messageID,
			ReactorJID: reactorJID.ToNonAD().String(),
			IsFromMe:   isFromMe,
			Emoji:      raw.GetText(),
			Timestamp:  reactionTS,
		})
	}
	return reactions
}

func historyReactionSender(ctx context.Context, client *whatsmeow.Client, chat types.JID, key *waCommon.MessageKey, lidToPN map[string]types.JID) (types.JID, bool) {
	if key == nil {
		return types.EmptyJID, false
	}
	if key.GetFromMe() {
		if client == nil || client.Store == nil || client.Store.GetJID().IsEmpty() {
			return types.EmptyJID, true
		}
		return client.Store.GetJID().ToNonAD(), true
	}
	participant := key.GetParticipant()
	if participant == "" {
		if !isValidHistoryReactorJID(chat) {
			return types.EmptyJID, false
		}
		return chat.ToNonAD(), false
	}
	sender, err := types.ParseJID(participant)
	if err != nil || !isValidHistoryReactorJID(sender) {
		return types.EmptyJID, false
	}
	return normalizeHistoryJID(ctx, sender, client, lidToPN).ToNonAD(), false
}

// historySender keeps an unparsable participant as text for history, but
// reactions require a valid sender JID. A group itself is never its sender.
func historySender(ctx context.Context, client *whatsmeow.Client, chat types.JID, msg *waWeb.WebMessageInfo) (types.JID, string) {
	if msg.GetKey().GetFromMe() {
		if client == nil || client.Store.GetJID().IsEmpty() {
			return types.EmptyJID, ""
		}
		own := client.Store.GetJID().ToNonAD()
		return own, own.String()
	}
	// Synced groups often carry participant on WebMessageInfo instead of its key.
	participant := cmp.Or(msg.GetKey().GetParticipant(), msg.GetParticipant())
	if participant == "" {
		if chat.Server == types.GroupServer {
			return types.EmptyJID, ""
		}
		return chat, chat.String()
	}
	sender, err := types.ParseJID(participant)
	if err != nil {
		return types.EmptyJID, participant
	}
	sender = NormalizeJIDFromLID(ctx, sender, client)
	return sender, sender.ToNonAD().String()
}

// Older on-demand batches must preserve current chat metadata. A failed
// lookup skips the chat update while still importing the messages.
func mergeOnDemandChat(repo domainChatStorage.IChatStorageRepository, chat *domainChatStorage.Chat) bool {
	existing, err := repo.GetChatByDevice(chat.DeviceID, chat.JID)
	if err != nil {
		log.Warnf("Failed to load existing chat %s for on-demand merge, keeping stored metadata: %v", chat.JID, err)
		return false
	}
	if existing != nil {
		if existing.LastMessageTime.After(chat.LastMessageTime) {
			chat.LastMessageTime = existing.LastMessageTime
		}
		chat.Archived = existing.Archived
		// A zero expiration in an older batch means the setting was omitted.
		chat.EphemeralExpiration = cmp.Or(chat.EphemeralExpiration, existing.EphemeralExpiration)
	}
	return true
}

func historyChatName(ctx context.Context, repo domainChatStorage.IChatStorageRepository, resolver *ChatDisplayNameResolver, deviceID string, jid types.JID, conv *waHistorySync.Conversation) string {
	chatJID := jid.String()
	displayName := conv.GetDisplayName()
	existing, _ := repo.GetChatByDevice(deviceID, chatJID)
	if isPrivateChat(jid) {
		// A conversation's display name can belong to the account owner. Use
		// it only when neither this device's contacts nor its chat has a name.
		storedName := chatNameFallback(existing, jid, "", "")
		name := resolver.PrivateChatName(ctx, jid, "", storedName)
		if name == "" || name == jid.User || name == chatJID {
			return firstDisplayName(displayName, name)
		}
		return name
	}
	name := chatNameFallback(existing, jid, "", displayName)
	if jid.Server == types.GroupServer {
		// A synced group can carry its subject in Name alone.
		for _, candidate := range []string{name, conv.GetName(), displayName} {
			candidate = strings.TrimSpace(candidate)
			if candidate != "" && candidate != chatJID && candidate != jid.User && candidate != "Group "+jid.User {
				return candidate
			}
		}
		return "Group " + jid.User
	}
	return name
}

// processPushNames processes push names from history sync to update chat names
func processPushNames(ctx context.Context, data *waHistorySync.HistorySync, chatStorageRepo domainChatStorage.IChatStorageRepository, client *whatsmeow.Client) error {
	pushnames := data.GetPushnames()
	log.Infof("Processing %d push names from history sync", len(pushnames))

	deviceID := StorageDeviceID(ctx, client)

	resolver := NewChatDisplayNameResolver(ctx, client)
	for _, pushname := range pushnames {
		rawJIDStr := pushname.GetID()
		name := pushname.GetPushname()

		if rawJIDStr == "" || name == "" {
			continue
		}

		// Parse and normalize JID (convert @lid to @s.whatsapp.net if possible)
		jid, err := types.ParseJID(rawJIDStr)
		if err != nil {
			log.Warnf("Failed to parse JID %s in push names: %v", rawJIDStr, err)
			continue
		}
		jid = NormalizeJIDFromLID(ctx, jid, client)
		jidStr := jid.String()
		name = resolver.PrivateChatName(ctx, jid, name, name)

		// Check if chat exists (device-scoped to avoid cross-device data leak)
		existingChat, err := chatStorageRepo.GetChatByDevice(deviceID, jidStr)
		if err != nil {
			log.Warnf("Failed to check chat existence for %s: %v", jidStr, err)
			continue
		}

		if existingChat == nil {
			// Chat doesn't exist, create it to store the push name
			newChat := &domainChatStorage.Chat{
				DeviceID:        deviceID,
				JID:             jidStr,
				Name:            name,
				LastMessageTime: time.Time{}, // Use zero time so it doesn't bubble up in chat list
			}
			if err := chatStorageRepo.StoreChatContext(ctx, newChat); err != nil {
				log.Warnf("Failed to create chat for %s during pushname sync: %v", jidStr, err)
			} else {
				log.Debugf("Created new chat entry from history sync")
			}
			continue
		}

		// Update chat name if it's different
		if existingChat.Name != name {
			existingChat.Name = name
			if err := chatStorageRepo.StoreChatContext(ctx, existingChat); err != nil {
				log.Warnf("Failed to update chat name for %s: %v", jidStr, err)
			} else {
				log.Debugf("Updated chat name from history sync")
			}
		}
	}

	return nil
}
