package usecase

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	domainMessage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/message"
	domainSend "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/mediastore"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/validations"
	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

type markReadFunc func(context.Context, *whatsmeow.Client, []types.MessageID, time.Time, types.JID, types.JID, ...types.ReceiptType) error

type messageLookup interface {
	GetMessageByIDAndDevice(deviceID, id string) (*domainChatStorage.Message, error)
}

type messageStore interface {
	messageLookup
	GetPollDefinition(deviceID, chatJID, pollMessageID string) (*domainChatStorage.PollDefinition, error)
	domainChatStorage.MessageEventStore
	domainChatStorage.MediaUpdater
}

type serviceMessage struct {
	chatStorageRepo messageStore
	pollGroupInfoFn func(context.Context, types.JID) (*types.GroupInfo, error)
	validateJIDFn   func(client *whatsmeow.Client, jid string) (types.JID, error)
	markReadFn      markReadFunc
	sendMessageFn   func(ctx context.Context, client *whatsmeow.Client, recipient types.JID, message *waE2E.Message) (whatsmeow.SendResponse, error)
	sendAppStateFn  func(ctx context.Context, client *whatsmeow.Client, patch appstate.PatchInfo) error
	// sendChannelReactionFn reacts to a channel post; nil uses whatsapp.SendChannelReaction.
	sendChannelReactionFn func(ctx context.Context, client *whatsmeow.Client, channel types.JID, serverID types.MessageServerID, emoji string) (whatsmeow.SendResponse, error)
	// newsletterMessagesFn lists a channel's latest messages; nil uses whatsmeow.
	newsletterMessagesFn func(ctx context.Context, client *whatsmeow.Client, channel types.JID) ([]*types.NewsletterMessage, error)

	// Media download seams; nil uses the real whatsmeow/CDN implementations.
	extractMediaFn         extractMediaFunc
	requestMediaReuploadFn requestMediaReuploadFunc
	fetchReuploadedMediaFn fetchReuploadedMediaFunc
}

func NewMessageService(chatStorageRepo messageStore) domainMessage.IMessageUsecase {
	return &serviceMessage{
		chatStorageRepo: chatStorageRepo,
	}
}

func (service serviceMessage) validateJID(client *whatsmeow.Client, jid string) (types.JID, error) {
	if service.validateJIDFn != nil {
		return service.validateJIDFn(client, jid)
	}
	return utils.ValidateJidWithLogin(client, jid)
}

func (service serviceMessage) sendMessage(ctx context.Context, client *whatsmeow.Client, recipient types.JID, message *waE2E.Message) (whatsmeow.SendResponse, error) {
	if service.sendMessageFn != nil {
		return service.sendMessageFn(ctx, client, recipient, message)
	}
	return client.SendMessage(ctx, recipient, message)
}

func (service serviceMessage) markRead(ctx context.Context, client *whatsmeow.Client, ids []types.MessageID, timestamp time.Time, chat, sender types.JID, receiptTypeExtra ...types.ReceiptType) error {
	if service.markReadFn != nil {
		return service.markReadFn(ctx, client, ids, timestamp, chat, sender, receiptTypeExtra...)
	}
	return client.MarkRead(ctx, ids, timestamp, chat, sender, receiptTypeExtra...)
}

func (service serviceMessage) sendAppState(ctx context.Context, client *whatsmeow.Client, patch appstate.PatchInfo) error {
	if service.sendAppStateFn != nil {
		return service.sendAppStateFn(ctx, client, patch)
	}
	return whatsapp.SendAppState(ctx, client, patch)
}

func (service serviceMessage) deleteStoredMessage(deviceID, messageID, chatJID string) error {
	if deviceID == "" {
		return fmt.Errorf("WhatsApp action succeeded, but local message %s could not be deleted without a device ID", messageID)
	}
	if service.chatStorageRepo == nil {
		return fmt.Errorf("WhatsApp action succeeded, but local message %s could not be deleted without chat storage", messageID)
	}
	if err := service.chatStorageRepo.DeleteMessageByDevice(deviceID, messageID, chatJID); err != nil {
		return fmt.Errorf("WhatsApp action succeeded, but failed to delete local message %s: %w", messageID, err)
	}
	return nil
}

// storedMessageForAction loads the calling device's own copy of a message in
// one chat. Each device stores its own row for a message, and the rows differ:
// the sender's copy is "from me", a recipient's is not, and only a device that
// received the message holds its media keys. A lookup by ID alone can return
// another device's row, so it must never back a user-facing action.
func (service serviceMessage) storedMessageForAction(ctx context.Context, chatJID types.JID, messageID string) (*domainChatStorage.Message, error) {
	if service.chatStorageRepo == nil {
		return nil, nil
	}
	deviceID := storageDeviceID(ctx)
	if deviceID == "" {
		return nil, fmt.Errorf("device identification required")
	}
	return service.chatStorageRepo.GetMessageByIDChatAndDevice(deviceID, chatJID.ToNonAD().String(), messageID)
}

func isUserSenderServer(server string) bool {
	switch server {
	case types.DefaultUserServer, types.HiddenUserServer, types.LegacyUserServer, types.MessengerServer:
		return true
	default:
		return false
	}
}

func normalizeGroupReadSender(ctx context.Context, client *whatsmeow.Client, rawSender string, messageID string) (types.JID, error) {
	if rawSender == "" {
		return types.JID{}, fmt.Errorf("sender is missing for group message %s", messageID)
	}

	senderJID, err := utils.ParseJID(rawSender)
	if err != nil {
		return types.JID{}, fmt.Errorf("failed to parse sender for message %s: %w", messageID, err)
	}
	senderJID = senderJID.ToNonAD()

	if senderJID.Server == types.HiddenUserServer {
		senderJID = utils.ResolveLIDToPhone(ctx, senderJID, client).ToNonAD()
	}
	if senderJID.User == "" || !isUserSenderServer(senderJID.Server) {
		return types.JID{}, fmt.Errorf("invalid sender JID %s for group message %s", senderJID.String(), messageID)
	}
	return senderJID, nil
}

func (service serviceMessage) MarkAsRead(ctx context.Context, request domainMessage.MarkAsReadRequest) (response domainMessage.GenericResponse, err error) {
	if err = validations.ValidateMarkAsRead(ctx, request); err != nil {
		return response, err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return response, pkgError.ErrWaCLI
	}

	chatJID, err := service.validateJID(client, request.Phone)
	if err != nil {
		return response, err
	}

	senderJID := client.Store.ID.ToNonAD()
	if chatJID.Server == types.GroupServer {
		if service.chatStorageRepo == nil {
			return response, fmt.Errorf("cannot mark message %s as read without chat storage", request.MessageID)
		}

		message, lookupErr := service.chatStorageRepo.GetMessageByIDChatAndDevice(
			storageDeviceID(ctx),
			chatJID.ToNonAD().String(),
			request.MessageID,
		)
		if lookupErr != nil {
			return response, fmt.Errorf("failed to resolve message %s: %w", request.MessageID, lookupErr)
		}
		if message == nil {
			return response, fmt.Errorf(
				"message with ID %s not found for current device and chat %s",
				request.MessageID,
				chatJID.ToNonAD().String(),
			)
		}

		if !message.IsFromMe {
			senderJID, err = normalizeGroupReadSender(ctx, client, message.Sender, request.MessageID)
			if err != nil {
				return response, err
			}
		}
	}

	ids := []types.MessageID{request.MessageID}
	if err = service.markRead(ctx, client, ids, time.Now(), chatJID, senderJID); err != nil {
		return response, err
	}

	logrus.Info(map[string]any{
		"phone":      request.Phone,
		"message_id": request.MessageID,
		"chat":       chatJID.String(),
		"sender":     senderJID.String(),
	})

	response.MessageID = request.MessageID
	response.Status = fmt.Sprintf("Mark as read success %s", request.MessageID)
	return response, nil
}

func (service serviceMessage) MarkAsPlayed(ctx context.Context, request domainMessage.MarkAsPlayedRequest) (response domainMessage.GenericResponse, err error) {
	if err = validations.ValidateMarkAsRead(ctx, request); err != nil {
		return response, err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return response, pkgError.ErrWaCLI
	}

	chatJID, err := service.validateJID(client, request.Phone)
	if err != nil {
		return response, err
	}

	if service.chatStorageRepo == nil {
		return response, fmt.Errorf("cannot mark message %s as played without chat storage", request.MessageID)
	}
	message, err := service.chatStorageRepo.GetMessageByIDAndDevice(storageDeviceID(ctx), request.MessageID)
	if err != nil {
		return response, fmt.Errorf("failed to resolve message %s: %w", request.MessageID, err)
	}
	if message == nil {
		return response, fmt.Errorf("message with ID %s not found for current device", request.MessageID)
	}
	storedChatJID, err := utils.ParseJID(message.ChatJID)
	if err != nil {
		return response, fmt.Errorf("failed to parse chat for message %s: %w", request.MessageID, err)
	}
	if storedChatJID.ToNonAD().String() != chatJID.ToNonAD().String() {
		return response, pkgError.ValidationError(fmt.Sprintf("message %s does not belong to chat %s", request.MessageID, chatJID.ToNonAD().String()))
	}
	if message.MediaType != "audio" && message.MediaType != "ptt" {
		return response, pkgError.ValidationError(fmt.Sprintf("message %s is not an audio message", request.MessageID))
	}
	if message.IsFromMe {
		return response, pkgError.ValidationError(fmt.Sprintf("message %s is not an incoming message", request.MessageID))
	}

	senderJID, err := utils.ParseJID(message.Sender)
	if err != nil {
		return response, fmt.Errorf("failed to parse sender for message %s: %w", request.MessageID, err)
	}
	if chatJID.Server == types.GroupServer && senderJID.User == "" {
		return response, fmt.Errorf("sender is missing for group message %s", request.MessageID)
	}
	if err = service.markRead(
		ctx,
		client,
		[]types.MessageID{request.MessageID},
		time.Now(),
		chatJID,
		senderJID,
		types.ReceiptTypePlayed,
	); err != nil {
		return response, err
	}

	logrus.Info(map[string]any{
		"phone":        request.Phone,
		"message_id":   request.MessageID,
		"chat":         chatJID.String(),
		"sender":       senderJID.String(),
		"receipt_type": types.ReceiptTypePlayed,
	})

	response.MessageID = request.MessageID
	response.Status = fmt.Sprintf("Mark as played success %s", request.MessageID)
	return response, nil
}

func (service serviceMessage) PollVote(ctx context.Context, request domainMessage.PollVoteRequest) (domainMessage.GenericResponse, error) {
	var response domainMessage.GenericResponse
	if err := validations.ValidatePollVote(ctx, request); err != nil {
		return response, err
	}
	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return response, pkgError.ErrWaCLI
	}
	device := sentMessageDevice(ctx, client)
	release, ok := device.BeginSend()
	if !ok {
		return response, pkgError.ErrNotLoggedIn
	}
	defer release()
	ctx = whatsapp.ContextWithDevice(ctx, device)
	chat, err := service.validateJID(client, request.Phone)
	if err != nil {
		return response, err
	}
	if chat.Server == types.NewsletterServer {
		return response, pkgError.ValidationError("phone: voting in a channel poll is not supported.")
	}
	key, _, err := service.storedMessageKey(ctx, client, request.Phone, chat, request.MessageID)
	if err != nil {
		return response, err
	}
	chat = utils.FormatJID(key.GetRemoteJID())
	if err := service.checkPollOptions(ctx, client, device.JID(), chat, request); err != nil {
		return response, err
	}

	msg, err := service.buildPollVote(ctx, device, chat, key, request.Options)
	if err != nil {
		return response, err
	}
	sent, err := service.sendMessage(ctx, client, chat, msg)
	if err != nil {
		return response, err
	}
	return domainMessage.GenericResponse{MessageID: sent.ID, Status: "Poll vote sent"}, nil
}

// Scope the builder to one verified poll. A second lookup can pick the
// wrong author when a legacy keyed poll has both phone and LID rows.
type pollVoteSecret struct {
	store.NoopStore
	store.MessageSecretInsert
}

func (p *pollVoteSecret) GetMessageSecret(_ context.Context, chat, sender types.JID, id types.MessageID) ([]byte, types.JID, error) {
	if chat != p.Chat || sender != p.Sender || id != p.ID {
		return nil, types.EmptyJID, whatsmeow.ErrOriginalMessageSecretNotFound
	}
	return p.Secret, p.Sender, nil
}

func (service serviceMessage) buildPollVote(ctx context.Context, device *whatsapp.DeviceInstance, chat types.JID, key *waCommon.MessageKey, options []string) (*waE2E.Message, error) {
	// GOWA normalizes LIDs in history. The secret store retains the original author.
	client := device.GetClient()
	secrets, me := device.PollSecretStore()
	if client == nil || secrets == nil {
		return nil, pkgError.ValidationError("poll secret store unavailable")
	}
	source := types.MessageSource{Chat: chat, IsGroup: chat.Server == types.GroupServer, IsFromMe: key.GetFromMe()}
	sender := chat
	if source.IsFromMe {
		sender = me.ToNonAD()
	} else if source.IsGroup {
		sender = utils.FormatJID(key.GetParticipant())
	}
	secret, original, err := secrets.GetMessageSecret(ctx, chat, sender, key.GetID())
	if err != nil {
		return nil, fmt.Errorf("look up poll sender: %w", err)
	}
	if len(secret) == 0 || original.IsEmpty() {
		return nil, pkgError.ValidationError("poll secret unavailable for this device")
	}
	source.Sender = original.ToNonAD()
	voter := device.LID()
	switch {
	case source.IsGroup && original.Server == types.DefaultUserServer:
		// A phone-addressed poll may predate group migration. GetGroupInfo
		// refreshes the same addressing mode SendMessage uses for the vote.
		getInfo := service.pollGroupInfoFn
		if getInfo == nil {
			getInfo = client.GetGroupInfo
		}
		group, err := getInfo(ctx, chat)
		if err != nil {
			return nil, fmt.Errorf("get poll group addressing mode: %w", err)
		}
		if group == nil || group.JID != chat {
			return nil, fmt.Errorf("could not confirm poll group identity")
		}
		if group.AddressingMode != types.AddressingModeLID {
			voter = me
		}
	case chat.Server == types.DefaultUserServer || chat.Server == types.HiddenUserServer:
		// A direct vote references the original creator via RemoteJID.
		if source.IsFromMe {
			source.Sender = voter.ToNonAD()
		} else {
			source.Chat = source.Sender
		}
	}
	if voter.IsEmpty() {
		return nil, pkgError.ValidationError("poll voter identity unavailable for this device")
	}

	// EncryptPollVote chooses ID for a PN author, even in a now-LID group.
	// This offline builder uses the outgoing identity for either lookup.
	// The poll participant stays unchanged. Only the paired client sends.
	pinned := &pollVoteSecret{MessageSecretInsert: store.MessageSecretInsert{
		Chat: source.Chat, Sender: source.Sender, ID: key.GetID(), Secret: secret,
	}}
	builder := &whatsmeow.Client{Store: &store.Device{ID: &voter, LID: voter, MsgSecrets: pinned}}
	info := &types.MessageInfo{MessageSource: source, ID: key.GetID()}
	msg, err := builder.BuildPollVote(ctx, info, options)
	if err != nil {
		return nil, fmt.Errorf("build poll vote: %w", err)
	}
	return msg, nil
}

func (service serviceMessage) checkPollOptions(ctx context.Context, client *whatsmeow.Client, deviceID string, chat types.JID, request domainMessage.PollVoteRequest) error {
	poll, err := service.chatStorageRepo.GetPollDefinition(deviceID, chat.String(), request.MessageID)
	if err == nil && poll == nil {
		// The catalogue and message can have been saved under different aliases.
		alias, lookupErr := counterpartJID(ctx, client.Store.LIDs, chat)
		if lookupErr != nil {
			return lookupErr
		}
		if !alias.IsEmpty() {
			poll, err = service.chatStorageRepo.GetPollDefinition(deviceID, alias.String(), request.MessageID)
		}
	}
	if err != nil {
		return fmt.Errorf("look up poll: %w", err)
	}
	if poll == nil {
		return pkgError.ValidationError("poll not found for current device and chat")
	}
	if poll.SelectableOptionCount > 0 && len(request.Options) > int(poll.SelectableOptionCount) {
		return pkgError.ValidationError("too many options selected for this poll")
	}
	available := make(map[string]bool, len(poll.Options))
	for _, option := range poll.Options {
		available[option.Name] = true
	}
	for _, option := range request.Options {
		if !available[option] {
			return pkgError.ValidationError("poll options must be distinct and match the original names")
		}
		delete(available, option)
	}
	return nil
}

func (service serviceMessage) ReactMessage(ctx context.Context, request domainMessage.ReactionRequest) (response domainMessage.GenericResponse, err error) {
	if err = validations.ValidateReactMessage(ctx, request); err != nil {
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

	if dataWaRecipient.Server == types.NewsletterServer {
		return service.reactToChannelMessage(ctx, client, dataWaRecipient, request)
	}

	// Determine the sender of the original message for BuildReaction.
	// BuildReaction uses BuildMessageKey internally, which correctly sets the
	// Participant field for group chats — required by the WhatsApp protocol.
	// An empty JID means "message was from me".
	senderJID := types.EmptyJID
	// IsFromMe is relative to the receiving device, so another device's copy
	// of the same message cannot determine the reaction's sender.
	message, err := service.storedMessageForAction(ctx, dataWaRecipient, request.MessageID)
	if err != nil {
		return response, fmt.Errorf("failed to resolve reaction target: %w", err)
	} else if message != nil {
		if !message.IsFromMe && message.Sender != "" {
			parsed, parseErr := utils.ParseJID(message.Sender)
			if parseErr == nil {
				senderJID = parsed
			} else {
				logrus.Warnf("Failed to parse sender JID '%s' for reaction: %v", message.Sender, parseErr)
			}
		}
	} else {
		logrus.Debugf("Message %s not found in database, assuming sent by me", request.MessageID)
	}

	// BuildReaction correctly constructs the MessageKey with Participant field
	// for group chats, which is required for the reaction to be delivered.
	msg := client.BuildReaction(dataWaRecipient, senderJID, request.MessageID, request.Emoji)
	ts, err := service.sendMessage(ctx, client, dataWaRecipient, msg)
	if err != nil {
		return response, err
	}

	response.MessageID = ts.ID
	response.Status = fmt.Sprintf("Reaction sent to %s (server timestamp: %s)", request.Phone, ts.Timestamp)
	return response, nil
}

// reactToChannelMessage names the post by its server ID. WhatsApp rejects the
// ordinary reaction message in a channel with error 479.
func (service serviceMessage) reactToChannelMessage(ctx context.Context, client *whatsmeow.Client, channel types.JID, request domainMessage.ReactionRequest) (response domainMessage.GenericResponse, err error) {
	posts, err := service.latestNewsletterMessages(ctx, client, channel)
	if err != nil {
		return response, err
	}
	i := slices.IndexFunc(posts, func(post *types.NewsletterMessage) bool {
		return post != nil && string(post.MessageID) == request.MessageID
	})
	if i < 0 {
		return response, newsletterMessageNotFound(request.MessageID)
	}
	react := whatsapp.SendChannelReaction
	if service.sendChannelReactionFn != nil {
		react = service.sendChannelReactionFn
	}
	ts, err := react(ctx, client, channel, posts[i].MessageServerID, request.Emoji)
	if err != nil {
		return response, err
	}
	response.MessageID = ts.ID
	response.Status = fmt.Sprintf("Reaction sent to %s (server timestamp: %s)", request.Phone, ts.Timestamp)
	return response, nil
}

func (service serviceMessage) RevokeMessage(ctx context.Context, request domainMessage.RevokeRequest) (response domainMessage.GenericResponse, err error) {
	if err = validations.ValidateRevokeMessage(ctx, request); err != nil {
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

	// Resolve the original sender so group admins can revoke other members'
	// messages. BuildRevoke treats types.EmptyJID as "message was from me";
	// any other JID is admin-revoke and requires the bot to be group admin.
	// IsFromMe belongs to a device's copy of the message, so resolve it
	// within the current device and chat before choosing self- or admin-revoke.
	senderJID := types.EmptyJID
	deviceID := storageDeviceID(ctx)
	if service.chatStorageRepo == nil || deviceID == "" {
		return response, fmt.Errorf("cannot revoke without device-scoped chat storage")
	}
	message, lookupErr := service.chatStorageRepo.GetMessageByIDChatAndDevice(
		deviceID,
		dataWaRecipient.ToNonAD().String(),
		request.MessageID,
	)
	if lookupErr != nil {
		return response, fmt.Errorf("failed to resolve revoke target: %w", lookupErr)
	} else if message != nil && !message.IsFromMe && message.Sender != "" {
		parsed, parseErr := utils.ParseJID(message.Sender)
		if parseErr != nil {
			logrus.Warnf("Failed to parse sender JID '%s' for revoke: %v", message.Sender, parseErr)
		} else {
			// Stored senders can still be @lid; whatsmeow's Revoke needs
			// the phone-number form or it rejects the request at the wire.
			senderJID = whatsapp.NormalizeJIDFromLID(ctx, parsed, client)
		}
	}

	ts, err := service.sendMessage(ctx, client, dataWaRecipient, client.BuildRevoke(dataWaRecipient, senderJID, request.MessageID))
	if err != nil {
		return response, err
	}
	if err := service.deleteStoredMessage(deviceID, request.MessageID, dataWaRecipient.ToNonAD().String()); err != nil {
		return response, err
	}

	response.MessageID = ts.ID
	response.Status = fmt.Sprintf("Revoke success %s (server timestamp: %s)", request.Phone, ts.Timestamp)
	return response, nil
}

func (service serviceMessage) DeleteMessage(ctx context.Context, request domainMessage.DeleteRequest) (err error) {
	if err = validations.ValidateDeleteMessage(ctx, request); err != nil {
		return err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return pkgError.ErrWaCLI
	}

	dataWaRecipient, err := service.validateJID(client, request.Phone)
	if err != nil {
		return err
	}

	key, target, err := service.storedMessageKey(ctx, client, request.Phone, dataWaRecipient, request.MessageID)
	if err != nil {
		return err
	}
	isFromMe, participant := "0", key.GetParticipant()
	if key.GetFromMe() {
		isFromMe = "1"
	}
	if participant == "" {
		participant = "0"
	}

	patchInfo := appstate.PatchInfo{
		Type: appstate.WAPatchRegularHigh,
		Mutations: []appstate.MutationInfo{{
			Index:   []string{appstate.IndexDeleteMessageForMe, key.GetRemoteJID(), request.MessageID, isFromMe, participant},
			Version: 3,
			Value: &waSyncAction.SyncActionValue{
				DeleteMessageForMeAction: &waSyncAction.DeleteMessageForMeAction{
					DeleteMedia:      proto.Bool(true),
					MessageTimestamp: proto.Int64(target.Timestamp.Unix()),
				},
			},
		}},
	}

	if err = service.sendAppState(ctx, client, patchInfo); err != nil {
		return err
	}
	return service.deleteStoredMessage(target.DeviceID, request.MessageID, key.GetRemoteJID())
}

// updateStoredMessage mirrors an edit sent through the API into local chat
// storage, the same way deleteStoredMessage does for a revoke or delete.
//
// An edit that ARRIVES from another device is already applied: CreateMessage
// spots the MESSAGE_EDIT protocol message and calls storeEditedMessage. An edit
// we send ourselves is never echoed back to us, so nothing applied it, and the
// stored copy keeps the text as first sent — indefinitely.
//
// That matters beyond the chat viewer, because mergeReplyContext builds a
// reply's quoted context from the stored copy. Quoting a message that was edited
// therefore sends the recipient the PRE-EDIT text, so the quote can show wording
// the message no longer contains.
//
// The edit is replayed in the ProtocolMessage shape CreateMessage already
// recognises, so it runs through the existing, tested edit path (content update
// plus a message_edits history row) rather than a second implementation that
// could drift from it. It replays the content that was sent, so a row created
// for a message missing from storage gets that content's type and media.
//
// This is an adapter for local storage, not a claim of equivalence with a
// dispatched event. whatsmeow's ParseWebMessage unwraps MESSAGE_EDIT before a
// history-synced edit is handled (Info.ID becomes the target id and Message
// becomes the edited content); only the live receive path leaves the
// ProtocolMessage intact.
func (service serviceMessage) updateStoredMessage(
	ctx context.Context,
	client *whatsmeow.Client,
	messageID string,
	recipient types.JID,
	edited *waE2E.Message,
	editEventID string,
	editedAt time.Time,
) error {
	if service.chatStorageRepo == nil {
		return fmt.Errorf("WhatsApp action succeeded, but local message %s could not be updated without chat storage", messageID)
	}

	senderJID := types.EmptyJID
	if client != nil && client.Store != nil && client.Store.ID != nil {
		senderJID = *client.Store.ID
	}

	evt := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Chat:     recipient,
				Sender:   senderJID,
				IsFromMe: true,
			},
			ID:        editEventID,
			Timestamp: editedAt,
		},
		Message: &waE2E.Message{
			ProtocolMessage: &waE2E.ProtocolMessage{
				Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(),
				Key: &waCommon.MessageKey{
					ID:        proto.String(messageID),
					RemoteJID: proto.String(recipient.String()),
					FromMe:    proto.Bool(true),
				},
				EditedMessage: edited,
			},
		},
	}

	if err := whatsapp.StoreMessageEvent(ctx, service.chatStorageRepo, evt); err != nil {
		return fmt.Errorf("WhatsApp action succeeded, but failed to update local message %s: %w", messageID, err)
	}
	return nil
}

// UpdateMessage implements message.IMessageService. It edits a sent message;
// with MediaType set, it replaces that image or document's caption instead of
// sending a text edit, and refuses a MediaType that differs from the stored
// copy's type.
func (service serviceMessage) UpdateMessage(ctx context.Context, request domainMessage.UpdateMessageRequest) (response domainMessage.GenericResponse, err error) {
	if err = validations.ValidateUpdateMessage(ctx, request); err != nil {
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

	// WhatsApp ignores a caption edit of another message type, so only a stored
	// copy of the requested type is updated. With no stored copy the type cannot
	// be checked: the edit is sent, and storage gets no row whose type is a guess.
	uncachedCaptionEdit := false
	if request.MediaType != "" {
		stored, err := service.storedMessageForAction(ctx, dataWaRecipient, request.MessageID)
		if err != nil {
			return response, fmt.Errorf("failed to resolve message %s: %w", request.MessageID, err)
		}
		uncachedCaptionEdit = stored == nil
		if stored != nil && stored.MediaType != request.MediaType {
			storedType := stored.MediaType
			if storedType == "" {
				storedType = "text"
			}
			return response, pkgError.ValidationError(fmt.Sprintf("media_type: message %s is %s, not %s.", request.MessageID, storedType, request.MediaType))
		}
	}

	text := request.Message
	link := strings.TrimSpace(request.Link)
	var msg *waE2E.Message
	switch {
	case link != "":
		if !containsLinkToken(text, link) {
			text = buildLinkMessageText(text, link)
		}
		msg, err = buildLinkPreviewMessage(ctx, client, dataWaRecipient, text, domainSend.LinkRequest{Link: link})
	case dataWaRecipient.Server == types.NewsletterServer:
		msg, err = service.newsletterEdit(ctx, client, dataWaRecipient, request.MessageID, text)
	// WhatsApp applies a caption edit only when it carries the media message's own
	// type; a Conversation edit of an image or document is accepted and then ignored.
	case request.MediaType == "image":
		msg = &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Caption: proto.String(text)}}
	case request.MediaType == "document":
		msg = &waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{Caption: proto.String(text)}}
	default:
		msg = &waE2E.Message{Conversation: proto.String(text)}
	}
	if err != nil {
		return response, err
	}
	edit := client.BuildEdit(dataWaRecipient, request.MessageID, msg)
	if dataWaRecipient.Server == types.NewsletterServer {
		// shortcut: whatsmeow takes a channel edit's stanza type from the unwrapped
		// edit, which holds only the ProtocolMessage and reads as "text", so a media
		// edit fails with error 479. Copying the content beside it gives the stanza
		// the content's type; sendNewsletter still sends only the inner content.
		// Remove once the pinned whatsmeow includes tulir/whatsmeow#1300.
		proto.Merge(edit.GetEditedMessage().GetMessage(), msg)
	}
	ts, err := service.sendMessage(ctx, client, dataWaRecipient, edit)
	if err != nil {
		return response, err
	}

	if !uncachedCaptionEdit {
		if err := service.updateStoredMessage(ctx, client, request.MessageID, dataWaRecipient.ToNonAD(), msg, ts.ID, ts.Timestamp); err != nil {
			return response, err
		}
	}

	response.MessageID = ts.ID
	response.Status = fmt.Sprintf("Update message success %s (server timestamp: %s)", request.Phone, ts.Timestamp)
	return response, nil
}

// newsletterLookback is how many of a channel's latest messages an edit or
// reaction searches for its target. It is the largest page GOWA requests elsewhere.
const newsletterLookback = 100

func (service serviceMessage) latestNewsletterMessages(ctx context.Context, client *whatsmeow.Client, channel types.JID) (messages []*types.NewsletterMessage, err error) {
	if service.newsletterMessagesFn != nil {
		messages, err = service.newsletterMessagesFn(ctx, client, channel)
	} else {
		messages, err = client.GetNewsletterMessages(ctx, channel, &whatsmeow.GetNewsletterMessagesParams{Count: newsletterLookback})
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get channel messages: %w", err)
	}
	return messages, nil
}

func newsletterMessageNotFound(messageID string) error {
	return pkgError.ValidationError(fmt.Sprintf("message_id: %s is not among the channel's latest %d messages.", messageID, newsletterLookback))
}

// newsletterEdit returns the content of a channel edit. whatsmeow sends it as a
// plaintext stanza with edit="3", the target's ID and no edit key, and WhatsApp
// replaces the whole post with it: a caption-only ImageMessage drops the image
// and a Conversation turns an image or link preview into plain text. The edit
// copies the original from the channel and replaces only its text or caption.
func (service serviceMessage) newsletterEdit(ctx context.Context, client *whatsmeow.Client, channel types.JID, messageID, text string) (*waE2E.Message, error) {
	messages, err := service.latestNewsletterMessages(ctx, client, channel)
	if err != nil {
		return nil, err
	}
	for _, original := range messages {
		if original == nil || string(original.MessageID) != messageID || original.Message == nil {
			continue
		}
		msg := proto.Clone(original.Message).(*waE2E.Message)
		switch {
		case msg.Conversation != nil:
			msg.Conversation = proto.String(text)
		case msg.ExtendedTextMessage != nil:
			// A preview whose URL is no longer in the text would show a stale card.
			if matched := msg.ExtendedTextMessage.GetMatchedText(); matched != "" && !containsLinkToken(text, matched) {
				return &waE2E.Message{Conversation: proto.String(text)}, nil
			}
			msg.ExtendedTextMessage.Text = proto.String(text)
		case msg.ImageMessage != nil:
			msg.ImageMessage.Caption = proto.String(text)
		case msg.VideoMessage != nil:
			msg.VideoMessage.Caption = proto.String(text)
		case msg.DocumentMessage != nil:
			msg.DocumentMessage.Caption = proto.String(text)
		default:
			return nil, pkgError.ValidationError(fmt.Sprintf("message_id: channel message %s has no text or caption to edit.", messageID))
		}
		return msg, nil
	}
	return nil, newsletterMessageNotFound(messageID)
}

// containsLinkToken reports whether link already appears in text as a complete
// URL. The match must start at the beginning of text, after whitespace, or after
// an opening bracket or quote that does not continue another URL token, and must
// end at the end of text, at whitespace, or at trailing punctuation followed by
// the end of text or whitespace. Prose and markdown such as
// "Visit (https://example.com)." or "[label](https://example.com)" count as
// present; https://example.com.evil and https://evil.test/(https://example.com)
// do not. This accepts prose such as "Visit (https://example.com)." while a
// longer URL that merely starts with link (https://example.com.evil) does not
// count as present.
func containsLinkToken(text, link string) bool {
	if link == "" {
		return false
	}
	for offset := 0; ; {
		idx := strings.Index(text[offset:], link)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(link)
		if linkStartsAtBoundary(text, start) && linkEndsAtBoundary(text, end) {
			return true
		}
		offset = start + 1
	}
}

func linkStartsAtBoundary(text string, start int) bool {
	prefix := text[:start]
	if prefix == "" {
		return true
	}
	r, _ := utf8.DecodeLastRuneInString(prefix)
	if unicode.IsSpace(r) {
		return true
	}
	before := strings.TrimRight(prefix, "([{<\"'“‘")
	if before == prefix {
		// Directly attached to other text (e.g. "?u=" in a query string).
		return false
	}
	// Wrapped in an opening bracket or quote: accept prose and markdown such as
	// "See(link)" or "[label](link)", but not a wrapper that continues another
	// URL token such as "https://evil.test/(link)".
	fields := strings.Fields(before)
	if len(fields) == 0 || unicode.IsSpace(lastRune(before)) {
		return true
	}
	return !strings.Contains(fields[len(fields)-1], "://")
}

func lastRune(s string) rune {
	r, _ := utf8.DecodeLastRuneInString(s)
	return r
}

func linkEndsAtBoundary(text string, end int) bool {
	rest := strings.TrimLeft(text[end:], ".,;:!?)]}>\"'”’")
	if rest == "" {
		return true
	}
	r, _ := utf8.DecodeRuneInString(rest)
	return unicode.IsSpace(r)
}

// StarMessage implements message.IMessageService.
func (service serviceMessage) StarMessage(ctx context.Context, request domainMessage.StarRequest) (err error) {
	if err = validations.ValidateStarMessage(ctx, request); err != nil {
		return err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return pkgError.ErrWaCLI
	}

	chatJID, err := service.validateJID(client, request.Phone)
	if err != nil {
		return err
	}
	key, _, err := service.storedMessageKey(ctx, client, request.Phone, chatJID, request.MessageID)
	if err != nil {
		return err
	}

	// BuildStar emits "0" for an absent participant when sender == chat.
	chat := utils.FormatJID(key.GetRemoteJID())
	sender := chat
	if participant := key.GetParticipant(); participant != "" {
		sender = utils.FormatJID(participant)
	}
	return service.sendAppState(ctx, client, appstate.BuildStar(chat, sender, request.MessageID, key.GetFromMe(), request.IsStarred))
}

// storedMessageKey resolves a pin, star or delete-for-me against the same device,
// chat and sender that received the message. Only incoming group messages need a participant.
func (service serviceMessage) storedMessageKey(ctx context.Context, client *whatsmeow.Client, phone string, chatJID types.JID, messageID string) (*waCommon.MessageKey, *domainChatStorage.Message, error) {
	chatJID = chatJID.ToNonAD()
	if service.chatStorageRepo == nil {
		return nil, nil, fmt.Errorf("cannot resolve a message target without chat storage")
	}
	// A chat may have stored messages under its LID before its phone mapping was known.
	storedChat := chatJID
	if requested := utils.FormatJID(phone); requested.Server == types.HiddenUserServer {
		storedChat = requested
	}
	target, err := service.storedMessageForAction(ctx, storedChat, messageID)
	if err == nil && target == nil {
		if storedChat == chatJID {
			storedChat = utils.ResolvePhoneToLID(ctx, chatJID, client).ToNonAD()
		} else {
			storedChat = chatJID
		}
		if !storedChat.IsEmpty() {
			target, err = service.storedMessageForAction(ctx, storedChat, messageID)
		}
	}
	if err != nil {
		return nil, nil, fmt.Errorf("failed to resolve message target: %w", err)
	}
	if target == nil {
		return nil, nil, pkgError.ValidationError("message not found for current device and chat")
	}

	sender := types.EmptyJID // BuildMessageKey interprets an empty sender as an outgoing message.
	if !target.IsFromMe {
		sender, err = utils.ParseJID(target.Sender)
		if err != nil || sender.User == "" || strings.Trim(sender.User, "0123456789") != "" ||
			strings.Count(target.Sender, "@") > 1 || !isUserSenderServer(sender.Server) {
			return nil, nil, fmt.Errorf("invalid sender for incoming message %s", messageID)
		}
	}
	key := client.BuildMessageKey(storedChat, sender, messageID)
	if key.GetFromMe() != target.IsFromMe {
		return nil, nil, fmt.Errorf("sender conflicts with stored message direction for %s", messageID)
	}
	return key, target, nil
}

// PinMessage sends a pin or unpin request for a message stored for this device and chat.
func (service serviceMessage) PinMessage(ctx context.Context, request domainMessage.PinRequest) (response domainMessage.GenericResponse, err error) {
	if err = validations.ValidatePinMessage(ctx, request); err != nil {
		return response, err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return response, pkgError.ErrWaCLI
	}
	chatJID, err := service.validateJID(client, request.Phone)
	if err != nil {
		return response, err
	}
	chatJID = chatJID.ToNonAD()
	key, _, err := service.storedMessageKey(ctx, client, request.Phone, chatJID, request.MessageID)
	if err != nil {
		return response, err
	}

	action := "Unpin"
	pinType := waE2E.PinInChatMessage_UNPIN_FOR_ALL
	duration := uint32(0)
	if request.IsPinned {
		action = "Pin"
		pinType = waE2E.PinInChatMessage_PIN_FOR_ALL
		duration = domainMessage.PinDuration7Days
		if request.Duration != nil {
			duration = *request.Duration
		}
	}
	msg := &waE2E.Message{
		PinInChatMessage: &waE2E.PinInChatMessage{
			Key:               key,
			Type:              pinType.Enum(),
			SenderTimestampMS: proto.Int64(time.Now().UnixMilli()),
		},
		MessageContextInfo: &waE2E.MessageContextInfo{MessageAddOnDurationInSecs: proto.Uint32(duration)},
	}
	ack, err := service.sendMessage(ctx, client, chatJID, msg)
	if err != nil {
		return response, err
	}
	response.MessageID = request.MessageID
	response.Status = fmt.Sprintf("%s request sent for message %s (server timestamp: %s)", action, request.MessageID, ack.Timestamp)
	return response, nil
}

func mediaDownloadDir(jid string, timestamp time.Time) (string, error) {
	dir := filepath.Join(config.PathMedia, utils.ExtractPhoneNumber(jid), timestamp.Format("2006-01-02"))
	if mediastore.Remote == nil {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return "", fmt.Errorf("failed to create media directory: %w", err)
		}
	}
	return dir, nil
}

// DownloadMedia implements message.IMessageService.
func (service serviceMessage) DownloadMedia(ctx context.Context, request domainMessage.DownloadMediaRequest) (response domainMessage.DownloadMediaResponse, err error) {
	if err = validations.ValidateDownloadMedia(ctx, request); err != nil {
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

	// Query the message from chat storage. The row holds the media keys, so
	// it must be this device's own copy in the requested chat: a message that
	// only another device received is "not found" here.
	if service.chatStorageRepo == nil {
		return response, fmt.Errorf("cannot download media for message %s without chat storage", request.MessageID)
	}
	message, err := service.storedMessageForAction(ctx, dataWaRecipient, request.MessageID)
	if err != nil {
		return response, fmt.Errorf("message not found: %v", err)
	}

	if message == nil {
		return response, fmt.Errorf("message with ID %s not found in chat %s for current device", request.MessageID, dataWaRecipient.String())
	}

	directPath := utils.ResolveMediaDirectPath(message.DirectPath, message.URL)

	// Check if message has media
	if message.MediaType == "" || directPath == "" {
		return response, fmt.Errorf("message %s does not contain downloadable media", request.MessageID)
	}

	if request.Inline {
		if message.FileLength > utils.InlineMediaMaxBytes {
			return response, utils.InlineMediaSizeError(message.MediaType, message.FileLength, false)
		}
		ctx = utils.WithInlineMediaLimit(ctx, message.MediaType)
	}

	dateDir, err := mediaDownloadDir(message.ChatJID, message.Timestamp)
	if err != nil {
		return response, err
	}

	downloadableMsg, err := utils.BuildStoredDownloadableMessage(message, directPath)
	if err != nil {
		return response, err
	}

	// Download the media; media expired on the server is re-requested from the phone.
	extractedMedia, err := service.extractMedia(ctx, client, dateDir, downloadableMsg)
	if utils.IsExpiredMediaError(err) {
		extractedMedia, err = service.recoverExpiredMedia(ctx, client, message, dateDir, err)
	}
	if err != nil {
		return response, fmt.Errorf("failed to download media: %w", err)
	}

	// Build response
	response.MessageID = request.MessageID
	response.Status = fmt.Sprintf("Media downloaded successfully to %s", extractedMedia.MediaPath)
	response.MediaType = message.MediaType
	response.MIMEType = extractedMedia.MimeType
	response.Filename = filepath.Base(extractedMedia.MediaPath)
	response.FilePath = extractedMedia.MediaPath
	response.FileSize = extractedMedia.FileSize

	logrus.Info(map[string]any{
		"message_id": request.MessageID,
		"phone":      request.Phone,
		"chat":       dataWaRecipient.String(),
		"media_type": response.MediaType,
		"file_path":  response.FilePath,
		"file_size":  response.FileSize,
	})

	return response, nil
}
