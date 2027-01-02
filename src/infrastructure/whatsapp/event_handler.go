package whatsapp

import (
	"context"
	"strings"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	domainDevice "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/device"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatwoot"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/metrics"
	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// handleClientEvent is the main event handler for WhatsApp events, scoped to a device instance.
func handleClientEvent(ctx context.Context, instance *DeviceInstance, client *whatsmeow.Client, rawEvt any) {
	device := instance.snapshotForEvent(client, rawEvt)
	if device == nil {
		return
	}

	// Ensure downstream handlers see the device context (used for device-scoped storage).
	ctx = ContextWithDevice(ctx, device)
	chatStorageRepo := device.GetChatStorage()

	switch evt := rawEvt.(type) {
	case *events.DeleteForMe:
		handleDeleteForMe(ctx, evt, chatStorageRepo, device.JID(), client)
	case *events.AppStateSyncError:
		scheduleAppStateRecovery(ctx, instance.ID(), client, evt, resyncAppState)
	case *events.AppStateSyncComplete:
		notifyAppStateRecovered(client, evt)
		handleAppStateSyncComplete(ctx, client, evt)
		if evt.Name == appstate.WAPatchRegular {
			scheduleLabelSync(ctx, client, chatStorageRepo, true)
		}
	case *events.PairSuccess:
		// whatsmeow has saved the session, but Connected may follow a restart.
		// Bind the companion to its named slot before announcing login.
		persistDeviceSession(instance, client)
		MarkLabelsStale(evt.ID.ToNonAD().String())
		instance.ClearPasskeyState()
		payload := pairedPayload(evt)
		payload["sequence"] = loginSequence.Add(1)
		forwardDeviceEvent(ctx, EventTypeDevicePaired, instance, payload)
		broadcastDeviceEvent("LOGIN_SUCCESS", "Device paired successfully", instance.ID(), nil)
	case *events.PairPasskeyRequest:
		handlePairPasskeyRequest(instance, evt)
	case *events.PairPasskeyConfirmation:
		handlePairPasskeyConfirmation(instance, evt)
	case *events.PairPasskeyError:
		handlePairPasskeyError(instance, evt)
	case *events.LoggedOut:
		instance.VoiceCalls(client).close()
		handleLoggedOut(ctx, instance, device, evt)
	case *events.TemporaryBan:
		handleTemporaryBan(ctx, device, evt)
	case *events.NotifyAccountReachoutTimelock:
		handleReachoutTimelock(ctx, device, evt)
	case *events.Connected:
		handleConnectionEvents(ctx, client, instance)
		scheduleGroupBackfill(ctx, client, chatStorageRepo)
		scheduleLabelSync(ctx, client, chatStorageRepo, false)
		newsletterLiveUpdates.renewDevice(instance.ID())
		forwardDeviceEvent(ctx, EventTypeDeviceConnected, instance, map[string]any{})
	case *events.Disconnected:
		instance.VoiceCalls(client).Disconnect()
		// whatsmeow emits this for an unexpected close; it retries only a paired client.
		forwardDeviceEvent(ctx, EventTypeDeviceDisconnected, instance, disconnectedPayload(disconnectConnectionLost, reconnectsByItself(client)))
	case *events.ConnectFailure:
		logrus.Warnf("[CONNECT_FAILURE] Device %s: %d %s", instance.ID(), int(evt.Reason), evt.Message)
		forwardDeviceEvent(ctx, EventTypeDeviceDisconnected, instance, connectFailurePayload(evt))
	case *events.ClientOutdated:
		logrus.Errorf("[CLIENT_OUTDATED] Device %s: WhatsApp rejected this client version; update GOWA", instance.ID())
		forwardDeviceEvent(ctx, EventTypeDeviceDisconnected, instance, disconnectedPayload(disconnectClientOutdated, false))
	case *events.PushNameSetting:
		handleConnectionEvents(ctx, client, instance)
	case *events.StreamReplaced:
		instance.VoiceCalls(client).Disconnect()
		handleStreamReplaced(ctx, instance)
	case *events.Message:
		if !evt.Info.IsFromMe {
			metrics.Inc(metrics.MessagesReceived, "device_id", instance.ID())
		}
		handleMessage(ctx, evt, chatStorageRepo, client)
	case *events.UndecryptableMessage:
		handleUndecryptableMessage(ctx, evt, client)
	case *events.MediaRetry:
		handleMediaRetry(ctx, client, evt)
	case *events.Receipt:
		handleReceipt(ctx, evt, device.JID(), client)
	case *events.Archive:
		handleArchiveEvent(ctx, evt, device.JID(), chatStorageRepo, client)
	case *events.Presence:
		handlePresence(ctx, evt, device.JID(), client)
	case *events.ChatPresence:
		handleChatPresence(ctx, evt, device.JID(), client)
	case *events.HistorySync:
		handleHistorySync(ctx, evt, chatStorageRepo, client)
	case *events.AppState:
		storeLabelAppState(ctx, evt, chatStorageRepo, client)
		handleAppState(ctx, evt, device.JID(), client)
	case *events.GroupInfo:
		handleGroupInfo(ctx, evt, device.JID(), client)
	case *events.Picture:
		handleGroupPicture(ctx, evt, device.JID(), client)
	case *events.JoinedGroup:
		rememberJoinedGroup(chatStorageRepo, device.JID(), &evt.GroupInfo)
		handleJoinedGroup(ctx, evt, device.JID(), client)
	case *events.NewsletterJoin:
		handleNewsletterJoin(ctx, evt, device.JID(), client)
	case *events.NewsletterLeave:
		handleNewsletterLeave(ctx, evt, device.JID(), client)
	case *events.NewsletterLiveUpdate:
		handleNewsletterLiveUpdate(ctx, evt, device.JID(), client)
	case *events.NewsletterMuteChange:
		handleNewsletterMuteChange(ctx, evt, device.JID(), client)
	case *events.CallOffer:
		if calls := instance.VoiceCalls(client); calls != nil {
			if status, err := calls.Status(); err == nil && status.State == "ringing" && status.CallID == evt.CallID {
				message := "Incoming voice call"
				if status.Video {
					message = "Incoming video call"
				}
				broadcastDeviceEvent("CALL_INCOMING", message, instance.ID(), nil)
			}
		}
		handleCallOffer(ctx, evt, chatStorageRepo, device.JID(), client)
	case *events.CallAccept:
		handleCallState(ctx, EventTypeCallAccept, evt.BasicCallMeta, callAcceptExtra(evt), device.JID(), client)
	case *events.CallReject:
		handleCallState(ctx, EventTypeCallReject, evt.BasicCallMeta, callRejectExtra(evt), device.JID(), client)
	case *events.CallTerminate:
		handleCallState(ctx, EventTypeCallTerminate, evt.BasicCallMeta, callTerminateExtra(evt), device.JID(), client)
	}

	instance.UpdateStateFromClient()
}

// handleUndecryptableMessage surfaces messages that arrived but could not be
// decrypted. They carry no plaintext, so there is nothing to store, but dropping
// them without a trace makes the common "messages from this contact never arrive"
// report impossible to diagnose. View-once messages are withheld from linked
// devices on purpose, so webhooks are told that one arrived.
func handleUndecryptableMessage(ctx context.Context, evt *events.UndecryptableMessage, client *whatsmeow.Client) {
	if evt.UnavailableType == events.UnavailableTypeViewOnce {
		forwardUnavailableViewOnce(ctx, evt, client)
		return
	}
	log.Warnf("Undecryptable message %s from %s (unavailable: %v, type: %q, fail mode: %q). No webhook or storage entry is produced for it.",
		evt.Info.ID,
		evt.Info.SourceString(),
		evt.IsUnavailable,
		evt.UnavailableType,
		evt.DecryptFailMode,
	)
}

func handleDeleteForMe(ctx context.Context, evt *events.DeleteForMe, chatStorageRepo domainChatStorage.IChatStorageRepository, deviceID string, client *whatsmeow.Client) {
	log.Infof("Deleted message %s for %s", evt.MessageID, evt.SenderJID.String())

	if deviceID == "" && client != nil && client.Store != nil && client.Store.ID != nil {
		deviceID = client.Store.ID.ToNonAD().String()
	}
	message := deleteStoredMessageForMe(chatStorageRepo, deviceID, evt.MessageID)
	if message == nil {
		return
	}

	// Send webhook notification for delete event
	startMessageTask(ctx, messageWebhookSlots, 30*time.Second, func(webhookCtx context.Context) {
		if err := forwardDeleteToWebhook(webhookCtx, evt, message, deviceID, client); err != nil {
			log.Errorf("Failed to forward delete event to webhook: %v", err)
		}
	})
}

// deleteStoredMessageForMe removes one device's stored copy of a message after
// that device's account deleted it "for me", and returns the removed row (nil
// when the device holds none). Each device keeps its own copy, and a delete on
// one account says nothing about another account's copy, so both the lookup
// and the delete are scoped to the device that received the event.
func deleteStoredMessageForMe(chatStorageRepo domainChatStorage.IChatStorageRepository, deviceID, messageID string) *domainChatStorage.Message {
	if deviceID == "" {
		log.Warnf("Cannot delete message %s without a device ID", messageID)
		return nil
	}

	// Find the message to get its chat JID
	message, err := chatStorageRepo.GetMessageByIDAndDevice(deviceID, messageID)
	if err != nil {
		log.Errorf("Failed to find message %s for deletion: %v", messageID, err)
		return nil
	}

	if message == nil {
		log.Warnf("Message %s not found in database, skipping deletion", messageID)
		return nil
	}

	// Delete the message from database
	if err := chatStorageRepo.DeleteMessageByDevice(deviceID, messageID, message.ChatJID); err != nil {
		log.Errorf("Failed to delete message %s from database: %v", messageID, err)
	} else {
		log.Infof("Successfully deleted message %s from database", messageID)
	}
	return message
}

func resolvePresenceOnConnect() (types.Presence, bool) {
	switch config.WhatsappPresenceOnConnect {
	case "available":
		return types.PresenceAvailable, false
	case "none":
		return "", true
	default:
		return types.PresenceUnavailable, false
	}
}

func sendConfiguredPresence(ctx context.Context, client *whatsmeow.Client) {
	presence, skip := resolvePresenceOnConnect()
	if skip {
		log.Infof("Skipping presence on connect (configured: none)")
		return
	}
	if err := client.SendPresence(ctx, presence); err != nil {
		log.Warnf("Failed to send %s presence: %v", presence, err)
	} else {
		log.Infof("Marked self as %s", presence)
	}
}

func handleAppStateSyncComplete(_ context.Context, client *whatsmeow.Client, evt *events.AppStateSyncComplete) {
	if client == nil {
		return
	}
	if len(client.Store.PushName) > 0 && evt.Name == appstate.WAPatchCriticalBlock {
		sendConfiguredPresence(context.Background(), client)
	}
}

func handlePairPasskeyRequest(instance *DeviceInstance, evt *events.PairPasskeyRequest) {
	instance.SetPasskeyChallenge(evt.PublicKey)
	broadcastDeviceEvent("PASSKEY_REQUEST", "Passkey pairing requested; submit the WebAuthn assertion via POST /devices/{device_id}/passkey/response",
		instance.ID(), map[string]any{"challenge": evt.PublicKey})
}

func handlePairPasskeyConfirmation(instance *DeviceInstance, evt *events.PairPasskeyConfirmation) {
	instance.SetPasskeyConfirmation(evt.Code, evt.SkipHandoffUX)
	message := "Verify the code matches the one on your phone, then confirm via POST /devices/{device_id}/passkey/confirm"
	if evt.SkipHandoffUX {
		message = "Passkey pairing verified, finishing automatically"
	}
	broadcastDeviceEvent("PASSKEY_CONFIRMATION", message, instance.ID(), map[string]any{
		"code":            evt.Code,
		"skip_handoff_ux": evt.SkipHandoffUX,
	})
}

func handlePairPasskeyError(instance *DeviceInstance, evt *events.PairPasskeyError) {
	logrus.Warnf("[PASSKEY][%s] pairing error (continuation=%t): %v", instance.ID(), evt.Continuation, evt.Error)
	instance.ClearPasskeyState()
	broadcastDeviceEvent("PASSKEY_ERROR", evt.Error.Error(), instance.ID(), map[string]any{"continuation": evt.Continuation})
}

func handleLoggedOut(ctx context.Context, instance, emitter *DeviceInstance, evt *events.LoggedOut) {
	client := emitter.GetClient()
	if instance.GetClient() != client {
		return
	}
	logrus.Warnf("[REMOTE_LOGOUT] Received LoggedOut event for device %s (reason %s)", instance.ID(), evt.Reason)
	instance.ClearPasskeyState()

	if client != nil {
		client.Disconnect()
	}
	instance.SetState(domainDevice.DeviceStateDisconnected)

	// Chat history is intentionally preserved on remote logout (it is only cleared on
	// a full purge via DELETE). A remote logout keeps the device slot, so truncating
	// here would contradict the keep-slot semantics and lose the conversation history.

	deviceID := instance.ID()

	// Before TriggerLoggedOut: the webhook is addressed by the JID it clears.
	forwardDeviceEvent(ctx, EventTypeDeviceLoggedOut, emitter, loggedOutPayload(evt))

	// TriggerLoggedOut fires the manager's keep-slot callback (resets the in-memory
	// client + clears the persisted JID, but keeps the slot id and display name).
	if !instance.triggerLoggedOut(client) {
		return
	}

	broadcastDeviceEvent("DEVICE_LOGGED_OUT", "Device logged out (slot kept)", deviceID, map[string]any{"reason": evt.Reason.String()})
}

// persistDeviceSession updates only the existing slot generation, including
// named aliases containing '@'. A failed pairing write is retried on connect.
func persistDeviceSession(instance *DeviceInstance, client *whatsmeow.Client) *DeviceInstance {
	sender := instance.PairedSender()
	if sender == nil || sender.GetClient() != client || sender.ID() == "" {
		return nil
	}
	repo := sender.GetChatStorage()
	if repo == nil {
		return nil
	}
	updated, err := repo.UpdateDeviceSession(sender.deviceRecord())
	if err != nil {
		logrus.Warnf("Failed to persist device record for %s: %v", sender.ID(), err)
		return nil
	}
	if !updated {
		return nil
	}
	return sender
}

// handleConnectionEvents runs when a device connects or its push name changes.
// It refreshes the device's stored identity, starts the one-time Chatwoot
// history auto-sync and sends the configured presence.
func handleConnectionEvents(_ context.Context, client *whatsmeow.Client, instance *DeviceInstance) {
	if client == nil {
		return
	}
	if instance != nil {
		instance.UpdateStateFromClient()
		// Keep configs created before pairing or a re-pair in sync with the
		// account used to resolve incoming messages.
		if sender := persistDeviceSession(instance, client); sender != nil && config.ChatwootEnabled {
			changed, err := sender.GetChatStorage().UpdateChatwootDeviceConfigJID(sender.ID(), sender.JID())
			if err != nil {
				logrus.Warnf("Failed to update Chatwoot config JID for %s: %v", instance.ID(), err)
			} else if changed {
				if reg := chatwoot.GetClientRegistry(); reg != nil {
					reg.Invalidate(instance.ID())
				}
			}
		}
	}
	// Start Chatwoot history auto-sync on first connect for this device when
	// CHATWOOT_IMPORT_MESSAGES is enabled. TriggerAutoSync self-guards on config,
	// login state, and a once-per-device latch, so it is safe to call on every
	// connect — placed before the pushname early-return because a freshly paired
	// device may connect before its pushname is known.
	if instance != nil {
		if repo := instance.GetChatStorage(); repo != nil {
			chatwoot.TriggerAutoSync(repo, client, NewBulkMediaRecovery(repo).Recover)
		}
	}

	if len(client.Store.PushName) == 0 {
		return
	}

	// Send configured presence when connecting and when the pushname is changed.
	// This makes sure that outgoing messages always have the right pushname.
	sendConfiguredPresence(context.Background(), client)
}

// handleStreamReplaced handles WhatsApp replacing this device's connection with
// another one that uses the same session (e.g. a second process with a copy of
// the session storage). Only the affected device is taken offline; the process
// and the other devices keep running. whatsmeow does not reconnect after this
// event, so the device stays disconnected until it is reconnected explicitly.
func handleStreamReplaced(ctx context.Context, instance *DeviceInstance) {
	deviceID := instance.ID()
	logrus.Warnf("[STREAM_REPLACED] Connection for device %s was replaced by another client using the same session; disconnecting this device", deviceID)
	forwardDeviceEvent(ctx, EventTypeDeviceDisconnected, instance, disconnectedPayload(disconnectStreamReplaced, false))

	if client := instance.GetClient(); client != nil {
		client.Disconnect()
	}
	instance.SetState(domainDevice.DeviceStateDisconnected)

	broadcastDeviceEvent("DEVICE_STREAM_REPLACED", "Device connection was replaced by another client using the same session", deviceID, nil)
}

func handleReceipt(ctx context.Context, evt *events.Receipt, deviceID string, client *whatsmeow.Client) {
	sendReceipt := false
	switch evt.Type {
	case types.ReceiptTypeSender, types.ReceiptTypeRetry:
		if evt.Chat == types.StatusBroadcastJID {
			log.Debugf("[STATUS_RECEIPT] type=%s message_ids=%q from_me=%t sender_device=%d sender_server=%s",
				evt.Type, evt.MessageIDs, evt.IsFromMe, evt.Sender.Device, evt.Sender.Server)
		}
		return
	case types.ReceiptTypeRead, types.ReceiptTypeReadSelf:
		sendReceipt = true
		log.Infof("%v was read by %s at %s: %+v", evt.MessageIDs, evt.SourceString(), evt.Timestamp, evt)
	case types.ReceiptTypePlayed:
		sendReceipt = true
		log.Infof("%v was played by %s at %s: %+v", evt.MessageIDs, evt.SourceString(), evt.Timestamp, evt)
	case types.ReceiptTypeDelivered:
		sendReceipt = true
		log.Infof("%s was delivered to %s at %s: %+v", evt.MessageIDs[0], evt.SourceString(), evt.Timestamp, evt)
	}

	// Forward receipt (ack) event to webhook or Chatwoot if configured
	if sendReceipt {
		startMessageTask(ctx, messageWebhookSlots, 30*time.Second, func(webhookCtx context.Context) {
			if err := forwardReceiptToWebhook(webhookCtx, evt, deviceID, client); err != nil {
				logrus.Errorf("Failed to forward ack event to webhook: %v", err)
			}
		})
	}
}

func handleAppState(ctx context.Context, evt *events.AppState, deviceID string, client *whatsmeow.Client) {
	log.Debugf("App state event: %+v / %+v", evt.Index, evt.SyncActionValue)

	if isLabelAppState(evt) {
		go func(e *events.AppState, c *whatsmeow.Client) {
			webhookCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			if err := forwardLabelAppStateToWebhook(webhookCtx, e, deviceID, c); err != nil {
				logrus.Errorf("Failed to forward label appstate event to webhook: %v", err)
			}
		}(evt, client)
	}
}

func handleGroupInfo(ctx context.Context, evt *events.GroupInfo, deviceID string, client *whatsmeow.Client) {
	// Only process events that have actual changes
	hasChanges := len(evt.Join) > 0 || len(evt.Leave) > 0 || len(evt.Promote) > 0 || len(evt.Demote) > 0 ||
		evt.Name != nil || evt.Topic != nil || evt.Locked != nil || evt.Announce != nil ||
		evt.Ephemeral != nil || evt.MembershipApprovalMode != nil || evt.NewInviteLink != nil ||
		evt.Delete != nil || evt.Suspended || evt.Unsuspended

	if !hasChanges {
		return
	}

	if evt.Name != nil && strings.TrimSpace(evt.Name.Name) != "" {
		if storageID := groupNameCacheDeviceID(client); storageID != "" {
			var repo domainChatStorage.IChatStorageRepository
			if instance, ok := DeviceFromContext(ctx); ok && instance != nil {
				repo = instance.GetChatStorage()
			}
			recordGroupSubject(storageID, evt.JID.ToNonAD().String(), evt.Name.Name, repo)
		}
	}

	// Log group events for debugging
	if len(evt.Join) > 0 {
		log.Infof("Group %s: %d users joined at %s", evt.JID, len(evt.Join), evt.Timestamp)
	}
	if len(evt.Leave) > 0 {
		log.Infof("Group %s: %d users left at %s", evt.JID, len(evt.Leave), evt.Timestamp)
	}
	if len(evt.Promote) > 0 {
		log.Infof("Group %s: %d users promoted at %s", evt.JID, len(evt.Promote), evt.Timestamp)
	}
	if len(evt.Demote) > 0 {
		log.Infof("Group %s: %d users demoted at %s", evt.JID, len(evt.Demote), evt.Timestamp)
	}
	if evt.Name != nil {
		log.Infof("Group %s: name changed at %s", evt.JID, evt.Timestamp)
	}

	// Forward group info event to webhook
	go func(e *events.GroupInfo, c *whatsmeow.Client) {
		webhookCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if err := forwardGroupInfoToWebhook(webhookCtx, e, deviceID, c); err != nil {
			logrus.Errorf("Failed to forward group info event to webhook: %v", err)
		}
	}(evt, client)
}
