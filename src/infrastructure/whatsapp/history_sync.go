package whatsapp

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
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
	if syncType == waHistorySync.HistorySync_FULL && !config.WhatsappFullHistorySync {
		log.Debugf("Skipping FULL history sync because full history is disabled")
		return nil
	}
	log.Infof("Processing history sync type: %s", syncType.String())

	// whatsmeow saves these in the background, so a chat could be read before its
	// phone number is known and stay under its @lid.
	if mappings := data.GetPhoneNumberToLidMappings(); len(mappings) > 0 && client != nil {
		client.DangerousInternals().StoreHistoricalPNLIDMappings(ctx, mappings)
	}

	switch syncType {
	case waHistorySync.HistorySync_INITIAL_BOOTSTRAP, waHistorySync.HistorySync_RECENT,
		waHistorySync.HistorySync_ON_DEMAND, waHistorySync.HistorySync_FULL:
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
	backfill := data.GetSyncType() == waHistorySync.HistorySync_ON_DEMAND || data.GetSyncType() == waHistorySync.HistorySync_FULL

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
		jid = NormalizeJIDFromLID(ctx, jid, client)
		chatJID := jid.String()

		chatName := historyChatName(ctx, chatStorageRepo, chatNameResolver, deviceID, jid, conv)

		// Extract ephemeral expiration from conversation
		ephemeralExpiration := conv.GetEphemeralExpiration()

		// Process messages in the conversation
		messages := conv.GetMessages()
		log.Debugf("Processing %d messages for chat %s", len(messages), chatJID)

		// Collect messages for batch processing
		var messageBatch []*domainChatStorage.Message
		var edits []*domainChatStorage.HistoryEdit
		type reactionKey struct{ messageID, reactor string }
		reactions := make(map[reactionKey]*domainChatStorage.Reaction)
		recordReaction := func(rec *domainChatStorage.Reaction) {
			// Match StoreReaction: later arrivals win a tie unless already removed.
			key := reactionKey{rec.MessageID, rec.ReactorJID}
			if current := reactions[key]; current == nil || rec.Timestamp.After(current.Timestamp) ||
				(rec.Timestamp.Equal(current.Timestamp) && current.Emoji != "") {
				reactions[key] = rec
			}
		}
		var standaloneReactions []*domainChatStorage.Reaction
		var latestTimestamp time.Time

		for _, histMsg := range messages {
			msg := histMsg.GetMessage()
			messageID := msg.GetKey().GetID()
			if messageID == "" {
				continue
			}
			isFromMe := msg.GetKey().GetFromMe()
			rawSender, sender := historySender(ctx, client, jid, msg)
			if sender == "" {
				log.Warnf("Skipping history message %s in chat %s: sender unavailable", sanitizeLogText(messageID), chatJID)
				continue
			}

			// Convert timestamp from Unix seconds to time.Time
			// WhatsApp history sync timestamps are in seconds, not milliseconds
			timestamp := time.Unix(int64(msg.GetMessageTimestamp()), 0)

			// ParseWebMessage replaces the outer ID and discards the edit
			// protocol. Keep both so we can distinguish snapshots from events.
			body := msg.GetMessage()
			unwrapped := events.UnwrapMessage(body)
			if reaction := unwrapped.GetReactionMessage(); reaction != nil {
				if rawSender.IsEmpty() {
					log.Warnf("Skipping reaction %s with invalid sender %q", sanitizeLogText(messageID), sender)
					continue
				}

				if targetID := reaction.GetKey().GetID(); targetID != "" {
					at := senderTimestamp(reaction.GetSenderTimestampMS(), timestamp, senderClockSkew)
					standaloneReactions = append(standaloneReactions, &domainChatStorage.Reaction{
						DeviceID: deviceID, ChatJID: chatJID, MessageID: targetID, ReactorJID: sender,
						IsFromMe: isFromMe, Emoji: reaction.GetText(), Timestamp: at,
					})
				}
				if timestamp.After(latestTimestamp) {
					latestTimestamp = timestamp
				}
				continue
			}

			if secret := unwrapped.GetSecretEncryptedMessage(); secret != nil && secret.GetSecretEncType() == waE2E.SecretEncryptedMessage_MESSAGE_EDIT {
				log.Warnf("Skipping encrypted history edit %s: replacement content unavailable", sanitizeLogText(messageID))
				continue
			}
			protocol := unwrapped.GetProtocolMessage()
			isEdit := protocol.GetType() == waE2E.ProtocolMessage_MESSAGE_EDIT
			if isEdit {
				body = protocol.GetEditedMessage()
				if rawSender.IsEmpty() || body == nil || protocol.GetKey().GetID() == "" {
					continue
				}
			}
			message := &domainChatStorage.Message{
				ID: messageID, ChatJID: chatJID, DeviceID: deviceID, Sender: sender, Timestamp: timestamp,
				IsFromMe: isFromMe, Content: utils.ExtractMessageTextFromProto(body),
			}
			messageMetadata(message, body)
			if message.Content == "" && message.MediaType == "" {
				continue
			}
			if isEdit {
				message.ID = protocol.GetKey().GetID()
				maxAhead := senderClockSkew
				if message.ID == messageID {
					// The snapshot's envelope holds the original send time.
					maxAhead = whatsmeow.EditWindow
				}
				edit := &domainChatStorage.HistoryEdit{
					Message: *message, EventID: messageID, SenderAlias: rawSender.ToNonAD().String(),
					EditedAt: senderTimestamp(protocol.GetTimestampMS(), timestamp, maxAhead),
				}
				edits = append(edits, edit)
				if message.ID != messageID {
					continue // A separate edit is not new chat activity.
				}
			} else {
				messageBatch = append(messageBatch, message)
			}
			if rawReactions := msg.GetReactions(); len(rawReactions) > 0 {
				for _, rec := range historyEmbeddedReactions(ctx, client, deviceID, jid, message.ID, timestamp, rawReactions) {
					recordReaction(rec)
				}
			}
			if timestamp.After(latestTimestamp) {
				latestTimestamp = timestamp
			}
		}

		// Overlay standalone events after embedded snapshots so standalone
		// reactions win equal-timestamp ties while removals remain authoritative.
		for _, rec := range standaloneReactions {
			recordReaction(rec)
		}

		if len(messageBatch) > 0 || len(edits) > 0 {
			chat := &domainChatStorage.Chat{
				DeviceID:            deviceID,
				JID:                 chatJID,
				Name:                chatName,
				LastMessageTime:     latestTimestamp,
				Archived:            conv.GetArchived(),
				EphemeralExpiration: ephemeralExpiration,
				Backfill:            backfill,
				TimerPending:        conv.EphemeralExpiration == nil,
				ArchivePending:      conv.Archived == nil,
			}
			storeHistoryMessages(ctx, chatStorageRepo, chat, messageBatch, edits)
		}

		// Store reactions last so alias updates see same-batch parents. Even
		// if the batch failed, a reaction can target an existing message.
		if len(reactions) > 0 {
			alias := utils.ResolvePhoneToLID(ctx, jid, client).ToNonAD().String()
			for _, reaction := range reactions {
				reaction.ChatAlias = alias
				if err := chatStorageRepo.StoreReaction(reaction); err != nil {
					log.Warnf("Failed to store history reaction for %s: %v", sanitizeLogText(reaction.MessageID), err)
				}
			}
		}
	}

	return nil
}

func storeHistoryMessages(ctx context.Context, repo domainChatStorage.IChatStorageRepository, chat *domainChatStorage.Chat, messages []*domainChatStorage.Message, edits []*domainChatStorage.HistoryEdit) {
	if !chat.LastMessageTime.IsZero() {
		if err := StoreChatWithGroupSubject(ctx, repo, chat); err != nil {
			log.Warnf("Failed to store chat %s: %v", chat.JID, err)
			return
		}
	}
	if len(messages) > 0 {
		if err := repo.StoreMessagesBatch(messages); err != nil {
			log.Warnf("Failed to store messages batch for chat %s: %v", chat.JID, err)
			return
		}
		log.Debugf("Stored %d messages for chat %s", len(messages), chat.JID)
	}

	// History can arrive newest first. Store originals before their edits.
	slices.SortStableFunc(edits, func(a, b *domainChatStorage.HistoryEdit) int {
		return a.EditedAt.Compare(b.EditedAt)
	})
	for _, edit := range edits {
		if err := repo.StoreHistoryEdit(ctx, edit); err != nil {
			log.Warnf("Failed to store history edit %s: %v", sanitizeLogText(edit.EventID), err)
		}
	}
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
) []*domainChatStorage.Reaction {
	chatJID := chat.String()
	reactions := make([]*domainChatStorage.Reaction, 0, len(rawReactions))
	for _, raw := range rawReactions {
		if raw == nil {
			continue
		}
		key := raw.GetKey()
		if key == nil || (key.GetID() == "" && !key.GetFromMe() && key.GetParticipant() == "") {
			log.Warnf("Skipping embedded reaction on %s in chat %s: incomplete key", sanitizeLogText(messageID), sanitizeLogText(chatJID))
			continue
		}
		reactorJID, isFromMe := historyReactionSender(ctx, client, chat, key)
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

func historyReactionSender(ctx context.Context, client *whatsmeow.Client, chat types.JID, key *waCommon.MessageKey) (types.JID, bool) {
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
	if err != nil {
		return types.EmptyJID, false
	}
	if sender.Server == types.LegacyUserServer {
		sender.Server = types.DefaultUserServer
	}
	if !isValidHistoryReactorJID(sender) {
		return types.EmptyJID, false
	}
	return NormalizeJIDFromLID(ctx, sender, client).ToNonAD(), false
}

// historySender returns the original JID for author checks and the normalized
// sender for storage. Only ordinary messages may keep an unparsable participant.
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
		return chat, chat.ToNonAD().String()
	}
	sender, err := types.ParseJID(participant)
	if err != nil {
		return types.EmptyJID, participant
	}
	return sender, NormalizeJIDFromLID(ctx, sender, client).ToNonAD().String()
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

		if existingChat == nil && jid.Server == types.HiddenUserServer {
			// Later messages can use the phone chat. whatsmeow keeps the name in contacts.
			continue
		}
		if existingChat == nil {
			// Chat doesn't exist, create it to store the push name
			newChat := &domainChatStorage.Chat{
				DeviceID:        deviceID,
				JID:             jidStr,
				Name:            name,
				TimerPending:    true,
				ArchivePending:  true,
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
			existingChat.TimerPending, existingChat.ArchivePending = true, true
			if err := chatStorageRepo.StoreChatContext(ctx, existingChat); err != nil {
				log.Warnf("Failed to update chat name for %s: %v", jidStr, err)
			} else {
				log.Debugf("Updated chat name from history sync")
			}
		}
	}

	return nil
}
