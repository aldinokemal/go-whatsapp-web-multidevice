package whatsapp

// Webhook event names. Every forwarded payload's "event" field and every
// WHATSAPP_WEBHOOK_EVENTS entry is one of these.
const (
	EventTypeMessage                = "message"
	EventTypeMessageReaction        = "message.reaction"
	EventTypeMessageRevoked         = "message.revoked"
	EventTypeMessageEdited          = "message.edited"
	EventTypeMessageDeleted         = "message.deleted"
	EventTypeMessageAck             = "message.ack"
	EventTypeChatPresence           = "chat_presence"
	EventTypePresence               = "presence"
	EventTypeGroupParticipants      = "group.participants"
	EventTypeGroupInfo              = "group.info"
	EventTypeGroupJoined            = "group.joined"
	EventTypeLabelEdit              = "label.edit"
	EventTypeLabelAssociation       = "label.association"
	EventTypeChatArchive            = "chat.archive"
	EventTypeNewsletterJoined       = "newsletter.joined"
	EventTypeNewsletterLeft         = "newsletter.left"
	EventTypeNewsletterMessage      = "newsletter.message"
	EventTypeNewsletterMute         = "newsletter.mute"
	EventTypeCallOffer              = "call.offer"
	EventTypeCallAccept             = "call.accept"
	EventTypeCallReject             = "call.reject"
	EventTypeCallTerminate          = "call.terminate"
	EventTypeDevicePaired           = "device.paired"
	EventTypeDeviceConnected        = "device.connected"
	EventTypeDeviceDisconnected     = "device.disconnected"
	EventTypeDeviceLoggedOut        = "device.logged_out"
	EventTypeDeviceTemporaryBan     = "device.temporary_ban"
	EventTypeDeviceReachoutTimelock = "device.reachout_timelock"
)
