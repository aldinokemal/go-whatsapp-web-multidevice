package mcp

// Raw JSON Schemas for the consolidated tools. mcp-go validates tool calls
// against these before handlers run (santhosh-tekuri/jsonschema/v6), so the
// allOf/if/then conditionals are enforced, not advisory.

const sendSchema = `{
  "type": "object",
  "required": ["type"],
  "properties": {
    "type": {"type": "string", "enum": ["text","image","video","audio","document","sticker","location","contact","poll","link","forward","interactive","chat_presence","presence"], "description": "Kind of message to send"},
    "phone": {"type": "string", "description": "Destination phone number or group JID (required for every type except presence). For chat_presence, you can also pass a WhatsApp LID (123456789012345@lid) directly. GOWA keeps LIDs and group JIDs unchanged. For numbers and phone JIDs (@s.whatsapp.net), GOWA uses the known LID when available and otherwise sends to the phone JID."},
    "device_id": {"type": "string", "description": "Act as this device instead of the connection default (X-Device-Id header)"},
    "is_forwarded": {"type": "boolean", "description": "Mark the message as forwarded (default false); ignored for interactive"},
    "message": {"type": "string", "description": "type=text: the text body"},
    "reply_message_id": {"type": "string", "description": "text/image/video/audio/document/sticker: message ID to reply to"},
    "mentions": {"type": "array", "items": {"type": "string"}, "description": "text/image/video/document: ghost mentions; \"@everyone\" mentions all group participants"},
    "image_url": {"type": "string", "description": "type=image: URL of the image (fetched server-side)"},
    "caption": {"type": "string", "description": "image/video/document/link: caption text"},
    "view_once": {"type": "boolean", "description": "image/video: view-once message (default false)"},
    "compress": {"type": "boolean", "description": "image (default true) / video (default false): re-encode before sending"},
    "hd": {"type": "boolean", "description": "image/video: send HD without upscaling (image: 2560px max edge; video: H.264 8-bit YUV 4:2:0 at CRF 23, capped at 1280x1280); overrides compress when true (default false)"},
    "video_url": {"type": "string", "description": "type=video: URL of the video (mp4/mkv/avi, fetched server-side)"},
    "gif_playback": {"type": "boolean", "description": "type=video: play as looping GIF (default false)"},
    "as_note": {"type": "boolean", "description": "type=video: send as a round video note; cannot be combined with caption, view_once, gif_playback, a channel or status@broadcast (default false)"},
    "background_color": {"type": "string", "pattern": "^#[0-9a-fA-F]{6}$", "description": "Text status background for status@broadcast"},
    "text_color": {"type": "string", "pattern": "^#[0-9a-fA-F]{6}$", "description": "Text status foreground for status@broadcast"},
    "font": {"type": "string", "enum": ["system","system_text","fb_script","system_bold","morningbreeze_regular","calistoga_regular","exo2_extrabold","courierprime_bold"], "description": "Text status font for status@broadcast"},
    "allow_reshare": {"type": "boolean", "description": "text/image/video: let viewers reshare the status; requires phone status@broadcast (default false)"},
    "audio_url": {"type": "string", "description": "type=audio: URL of the audio file (fetched server-side)"},
    "ptt": {"type": "boolean", "description": "type=audio: send as voice note (requires ffmpeg server-side, default false)"},
    "file_url": {"type": "string", "description": "type=document: URL of the file; MIME type and filename derived server-side"},
    "sticker_url": {"type": "string", "description": "type=sticker: URL of an image to convert to a WebP sticker"},
    "content_base64": {"type": "string", "minLength": 1, "description": "image/video/audio/document/sticker: standard base64 file contents. Supply exactly one media source. The entire MCP HTTP request must fit within 4 MiB, including base64 and JSON overhead. Decoded media size limits also apply."},
    "filename": {"type": "string", "description": "Optional name for inline media. For documents, the recipient sees the base name."},
    "mime_type": {"type": "string", "description": "Optional media type for inline bytes, e.g. application/pdf. Otherwise the type comes from the filename extension or file contents."},
    "latitude": {"type": "string", "description": "type=location: latitude as string"},
    "longitude": {"type": "string", "description": "type=location: longitude as string"},
    "name": {"type": "string", "description": "type=location: optional place name"},
    "address": {"type": "string", "description": "type=location: optional place address"},
    "contact_name": {"type": "string", "description": "type=contact: contact display name"},
    "contact_phone": {"type": "string", "description": "type=contact: contact phone number"},
    "contacts": {"type": "array", "minItems": 1, "items": {"type": "object", "required": ["name", "phone"], "properties": {"name": {"type": "string", "minLength": 1}, "phone": {"type": "string", "minLength": 1}}}, "description": "type=contact: several cards in one message, instead of contact_name and contact_phone; channels accept only one entry"},
    "question": {"type": "string", "description": "type=poll: the poll question"},
    "options": {"type": "array", "items": {"type": "string"}, "minItems": 2, "description": "type=poll: poll options (min 2)"},
    "max_answer": {"type": "integer", "minimum": 1, "description": "type=poll: max selectable options, at most the number of options (default 1)"},
    "preview_title": {"type": "string", "maxLength": 512, "description": "Link title. Any nonempty preview field replaces automatic metadata. Leave all three empty or omit them for automatic previews."},
    "preview_description": {"type": "string", "maxLength": 2048, "description": "Custom link description"},
    "preview_thumbnail_url": {"type": "string", "description": "HTTP(S) image URL for a custom link preview. URLs with user information require HTTPS."},
    "link": {"type": "string", "description": "type=link: the URL to send"},
    "message_id": {"type": "string", "description": "type=forward: source message ID from chat storage"},
    "duration": {"type": "integer", "enum": [0, 86400, 604800, 7776000], "description": "Disappearing timer seconds for the sent message (0, 86400, 604800, 7776000); all types except interactive, chat_presence and presence"},
    "action": {"type": "string", "enum": ["start", "stop", "recording"], "description": "type=chat_presence: start or stop the typing indicator, or show recording audio, in the chat with phone"},
    "presence": {"type": "string", "enum": ["available", "unavailable"], "description": "type=presence: set this account online (available) or offline (unavailable)"},
    "force_reupload": {"type": "boolean", "description": "type=forward: re-upload media instead of reusing references (default false)"},
    "body": {"type": "string", "description": "type=interactive: message body text (max 4096 bytes)"},
    "footer": {"type": "string", "description": "type=interactive: optional footer text (max 256 bytes)"},
    "buttons": {"type": "array", "minItems": 1, "maxItems": 10, "items": {"type": "object", "required": ["name", "params"], "properties": {"name": {"type": "string", "enum": ["quick_reply","cta_url","cta_copy","cta_call","single_select","send_location"]}, "params": {"type": "object"}}}, "description": "type=interactive: native-flow buttons; use this or cards, not both. params per name: quick_reply {display_text,id}, cta_url {display_text,url}, cta_copy {display_text,copy_code}, cta_call {display_text,phone_number}, single_select {title,sections:[{title,rows:[{id,title}]}]}, send_location {} (must be the only button)"},
    "cards": {"type": "array", "minItems": 2, "maxItems": 10, "items": {"type": "object", "required": ["body", "buttons"], "properties": {"title": {"type": "string"}, "body": {"type": "string"}, "footer": {"type": "string"}, "image_base64": {"type": "string", "description": "raw base64 JPEG/PNG, no data-URL prefix"}, "buttons": {"type": "array", "minItems": 1, "maxItems": 10, "items": {"type": "object", "required": ["name", "params"], "properties": {"name": {"type": "string", "enum": ["quick_reply","cta_url","cta_copy","cta_call","single_select"]}, "params": {"type": "object"}}}}}}, "description": "type=interactive: image carousel of 2-10 cards, each with 1-10 buttons shaped like top-level buttons (send_location is not allowed in cards); use this or buttons, not both"},
    "scheduled_at": {"type": "string", "description": "Schedule instead of sending now: RFC3339 time of the first send (must be in the future); not supported for interactive, chat_presence or presence"},
    "timezone": {"type": "string", "description": "IANA timezone (e.g. Asia/Jakarta); required when scheduled_at is set"},
    "recurrence": {"type": "string", "enum": ["once","daily","weekly","monthly"], "description": "Repeat pattern for a scheduled send (default once)"},
    "weekdays": {"type": "array", "items": {"type": "integer", "minimum": 0, "maximum": 6}, "uniqueItems": true, "description": "recurrence=weekly (required): days to send, 0=Sunday through 6=Saturday"},
    "day_of_month": {"type": "integer", "minimum": 1, "maximum": 31, "description": "recurrence=monthly (required): day to send, clamped to the month's last day"},
    "end_at": {"type": "string", "description": "Recurring only: RFC3339 time after which no more sends happen"},
    "occurrence_limit": {"type": "integer", "minimum": 1, "description": "Recurring only: stop after this many sends"}
  },
  "allOf": [
    {"if": {"anyOf": [{"required": ["font"]}, {"required": ["text_color"]}, {"required": ["background_color"]}]}, "then": {"properties": {"type": {"const": "text"}, "phone": {"const": "status@broadcast"}}}},
    {"if": {"anyOf": [{"required": ["preview_title"]}, {"required": ["preview_description"]}, {"required": ["preview_thumbnail_url"]}]}, "then": {"properties": {"type": {"const": "link"}}}},
    {"if": {"properties": {"type": {"const": "text"}}},     "then": {"required": ["message"]}},
    {"if": {"properties": {"type": {"const": "image"}}},    "then": {"oneOf": [{"required": ["image_url"]}, {"required": ["content_base64"]}]}},
    {"if": {"properties": {"type": {"const": "video"}}},    "then": {"oneOf": [{"required": ["video_url"]}, {"required": ["content_base64"]}]}},
    {"if": {"properties": {"type": {"const": "audio"}}},    "then": {"oneOf": [{"required": ["audio_url"]}, {"required": ["content_base64"]}]}},
    {"if": {"properties": {"type": {"const": "document"}}}, "then": {"oneOf": [{"required": ["file_url"]}, {"required": ["content_base64"]}]}},
    {"if": {"properties": {"type": {"const": "sticker"}}},  "then": {"oneOf": [{"required": ["sticker_url"]}, {"required": ["content_base64"]}]}},
    {"if": {"properties": {"type": {"const": "location"}}}, "then": {"required": ["latitude", "longitude"]}},
    {"if": {"properties": {"type": {"const": "contact"}}},  "then": {"oneOf": [{"required": ["contact_name", "contact_phone"]}, {"required": ["contacts"]}]}},
    {"if": {"properties": {"type": {"const": "poll"}}},     "then": {"required": ["question", "options"]}},
    {"if": {"properties": {"type": {"const": "link"}}},     "then": {"required": ["link", "caption"]}},
    {"if": {"properties": {"type": {"const": "forward"}}},  "then": {"required": ["message_id"]}},
    {"if": {"properties": {"type": {"const": "interactive"}}}, "then": {"required": ["body"], "oneOf": [{"required": ["buttons"]}, {"required": ["cards"]}]}},
    {"if": {"properties": {"type": {"const": "chat_presence"}}}, "then": {"required": ["action"]}},
    {"if": {"properties": {"type": {"const": "presence"}}}, "then": {"required": ["presence"]}, "else": {"required": ["phone"]}}
  ]
}`

const scheduleSchema = `{
  "type": "object",
  "required": ["action"],
  "properties": {
    "action": {"type": "string", "enum": ["list", "get", "pause", "resume", "cancel"]},
    "schedule_id": {"type": "string"},
    "status": {"type": "string", "enum": ["active","running","paused","completed","failed","cancelled"], "description": "action=list: only schedules in this status"},
    "device_id": {"type": "string"},
    "search": {"type": "string", "description": "action=list: match recipient or message text"},
    "message_type": {"type": "string", "enum": ["text","image","file","video","audio","sticker","contact","link","location","poll","forward"], "description": "action=list: only this kind of scheduled send (file = whatsapp_send type=document)"},
    "limit": {"type": "integer", "minimum": 1, "maximum": 100, "default": 25, "description": "action=list: maximum rows per page"},
    "offset": {"type": "integer", "minimum": 0, "default": 0, "description": "action=list: rows to skip"}
  },
  "allOf": [
    {"if": {"properties": {"action": {"enum": ["get", "pause", "resume", "cancel"]}}}, "then": {"required": ["schedule_id"]}}
  ]
}`

const messageSchema = `{
  "type": "object",
  "required": ["action", "phone", "message_id"],
  "properties": {
    "action": {"type": "string", "enum": ["react","poll_vote","edit","revoke","delete","mark_read","mark_played","star","unstar","pin","unpin","download_media"], "description": "Operation on an existing message. revoke = delete for everyone (destructive); delete = delete for me only; mark_played sends the played receipt for an incoming audio message; pin/unpin requests a change for everyone in the chat"},
    "phone": {"type": "string", "description": "Phone number or group JID of the chat containing the message"},
    "message_id": {"type": "string", "description": "The WhatsApp message ID"},
    "return": {"type": "string", "enum": ["path","content"], "default": "path", "description": "download_media: return the GOWA statics path or include media up to 5 MiB in an authenticated MCP response"},
    "device_id": {"type": "string", "description": "Act as this device instead of the connection default"},
    "options": {"type": "array", "items": {"type": "string", "minLength": 1}, "uniqueItems": true, "description": "poll_vote: exact option names. Send [] to withdraw a vote."},
    "emoji": {"type": "string", "description": "action=react: emoji to react with; empty string removes the reaction"},
    "message": {"type": "string", "description": "action=edit: replacement text (works ~15 minutes after send)"},
    "link": {"type": "string", "description": "action=edit: optional URL; the edit is sent with a rich link preview for it, like send link (appended to message if absent). On @newsletter channels it replaces the whole post"},
    "media_type": {"type": "string", "enum": ["image","document"], "description": "action=edit: set when message_id is an image or document; the edit replaces its caption. Cannot be combined with link. Optional for @newsletter channels, whose edits keep the original message"},
    "duration": {"type": "integer", "enum": [86400, 604800, 2592000], "description": "action=pin: requested pin duration in seconds (24h, 7d or 30d); default 7 days"}
  },
  "allOf": [
    {"if": {"properties": {"action": {"const": "poll_vote"}}}, "then": {"required": ["options"]}},
    {"if": {"properties": {"action": {"const": "edit"}}}, "then": {"required": ["message"]}}
  ]
}`

const chatSchema = `{
  "type": "object",
  "required": ["action"],
  "properties": {
    "action": {"type": "string", "enum": ["list_chats","list_contacts","get_messages","delete","archive","pin","read","mute","set_disappearing","request_history","list_labels","create_label","update_label","delete_label","label_chat"], "description": "Chat/contact query or chat setting. request_history asks the phone for older messages, anchored at the oldest stored message; they arrive asynchronously via history sync. Labels also include WhatsApp's chat lists (Unread, Favorites, ...); their type tells them apart"},
    "device_id": {"type": "string", "description": "Act as this device instead of the connection default"},
    "chat_jid": {"type": "string", "description": "get_messages/delete/archive/pin/read/mute/set_disappearing/request_history/label_chat: chat JID (e.g. 628@s.whatsapp.net or group@g.us)"},
    "limit": {"type": "integer", "minimum": 0, "maximum": 100, "description": "list_chats/get_messages: rows per page, 1-100 (default 25). list_contacts/list_labels: rows per page; omit or 0 returns all"},
    "offset": {"type": "integer", "minimum": 0, "default": 0, "description": "list_chats/list_contacts/list_labels/get_messages: rows to skip"},
    "search": {"type": "string", "description": "list_chats: filter by chat name; get_messages: full-text search"},
    "has_media": {"type": "boolean", "description": "list_chats: only chats containing media"},
    "start_time": {"type": "string", "description": "get_messages: only messages after this RFC3339 timestamp"},
    "end_time": {"type": "string", "description": "get_messages: only messages before this RFC3339 timestamp"},
    "media_only": {"type": "boolean", "description": "get_messages: only media messages"},
    "is_from_me": {"type": "boolean", "description": "get_messages: filter by sender (true = sent by me)"},
    "archived": {"type": "boolean", "description": "list_chats: filter by archive status (omit for all chats). archive: true to archive, false to unarchive"},
    "pinned": {"type": "boolean", "description": "pin: true to pin, false to unpin"},
    "read": {"type": "boolean", "description": "read: true to mark the chat as read, false to mark it as unread. Chat-level flag only; no read receipts are sent"},
    "muted": {"type": "boolean", "description": "mute: true to mute, false to unmute"},
    "duration_seconds": {"type": "integer", "enum": [0, 28800, 604800], "description": "mute: 28800 (8h), 604800 (1 week) or 0 (always, the default); not used when muted=false"},
    "timer_seconds": {"type": "integer", "enum": [0, 86400, 604800, 7776000], "description": "set_disappearing: 0 (off), 86400 (24h), 604800 (7d), 7776000 (90d)"},
    "count": {"type": "integer", "minimum": 1, "maximum": 500, "description": "request_history: how many older messages to request (default 50)"},
    "label_id": {"type": "string", "description": "list_chats: only chats carrying this label. update_label/delete_label/label_chat: label ID from list_labels"},
    "name": {"type": "string", "description": "create_label/update_label: label name"},
    "color": {"type": "integer", "minimum": 0, "maximum": 19, "description": "create_label/update_label: index into WhatsApp's 20-color label palette (create default 0)"},
    "labeled": {"type": "boolean", "description": "label_chat: true to add the label to the chat, false to remove it"}
  },
  "allOf": [
    {"if": {"properties": {"action": {"enum": ["get_messages", "delete"]}}}, "then": {"required": ["chat_jid"]}},
    {"if": {"properties": {"action": {"enum": ["list_chats", "get_messages"]}}}, "then": {"properties": {"limit": {"minimum": 1}}}},
    {"if": {"properties": {"action": {"const": "archive"}}},      "then": {"required": ["chat_jid", "archived"]}},
    {"if": {"properties": {"action": {"const": "pin"}}},          "then": {"required": ["chat_jid", "pinned"]}},
    {"if": {"properties": {"action": {"const": "read"}}},         "then": {"required": ["chat_jid", "read"]}},
    {"if": {"properties": {"action": {"const": "mute"}}},         "then": {"required": ["chat_jid", "muted"]}},
    {"if": {"properties": {"action": {"const": "set_disappearing"}}}, "then": {"required": ["chat_jid", "timer_seconds"]}},
    {"if": {"properties": {"action": {"const": "request_history"}}},  "then": {"required": ["chat_jid"]}},
    {"if": {"properties": {"action": {"const": "create_label"}}},     "then": {"required": ["name"]}},
    {"if": {"properties": {"action": {"enum": ["update_label", "delete_label"]}}}, "then": {"required": ["label_id"]}},
    {"if": {"properties": {"action": {"const": "label_chat"}}},       "then": {"required": ["chat_jid", "label_id", "labeled"]}}
  ]
}`

const groupSchema = `{
  "type": "object",
  "required": ["action"],
  "properties": {
    "action": {"type": "string", "enum": ["create","join_with_link","info_from_link","leave","info","participants","add_participants","remove_participants","promote","demote","invite_link","set_name","set_topic","set_settings","set_photo","remove_photo","join_requests","manage_join_requests","sub_groups","link_group","unlink_group"], "description": "Group operation. info_from_link previews a group from its invite link without joining. sub_groups lists a community's groups; link_group/unlink_group move an existing group in or out of a community"},
    "device_id": {"type": "string", "description": "Act as this device instead of the connection default"},
    "limit": {"type": "integer", "minimum": 0, "maximum": 100, "description": "participants / join_requests / sub_groups: rows per page; omit or 0 returns all"},
    "offset": {"type": "integer", "minimum": 0, "default": 0, "description": "participants / join_requests / sub_groups: rows to skip"},
    "group_id": {"type": "string", "description": "Group JID or numeric ID (all actions except create/join_with_link/info_from_link/sub_groups)"},
    "title": {"type": "string", "description": "create: group subject"},
    "is_community": {"type": "boolean", "description": "create: create a community instead of a group (no participants; WhatsApp adds its announcement group)"},
    "community_id": {"type": "string", "description": "create: create the group inside this community. sub_groups / link_group / unlink_group: the community JID"},
    "participants": {"type": "array", "items": {"type": "string", "minLength": 1}, "description": "create / add_participants / remove_participants / promote / demote / manage_join_requests: phone numbers without suffix; at least one, except an empty list when creating a community"},
    "send_invite": {"type": "boolean", "description": "add_participants: send a private invite to each participant whose privacy settings refuse the add (default false; needs the send permission)"},
    "invite_caption": {"type": "string", "description": "add_participants with send_invite: invite message text"},
    "invite_link": {"type": "string", "minLength": 1, "description": "join_with_link/info_from_link: WhatsApp invite link or code"},
    "reset": {"type": "boolean", "description": "invite_link: revoke and regenerate the link (default false)"},
    "name": {"type": "string", "maxLength": 25, "description": "set_name: new group name (max 25 characters)"},
    "topic": {"type": "string", "description": "set_topic: new topic/description; empty string removes it"},
    "member_add_mode": {"type": "string", "enum": ["admin_add","all_member_add"], "description": "set_settings: who can add members"},
    "join_approval": {"type": "boolean", "description": "set_settings: require administrator approval to join"},
    "announce": {"type": "boolean", "description": "set_settings: true = only admins can send"},
    "locked": {"type": "boolean", "description": "set_settings: true = only admins can edit group info"},
    "photo_url": {"type": "string", "minLength": 1, "description": "set_photo: URL of a JPEG, PNG or WebP image ending in .jpg/.jpeg/.png/.webp (fetched server-side); cropped to a square and resized"},
    "request_action": {"type": "string", "enum": ["approve","reject"], "description": "manage_join_requests: what to do with the listed requesters"}
  },
  "allOf": [
    {"if": {"properties": {"action": {"const": "create"}}},         "then": {"required": ["title"]}},
    {"if": {"properties": {"action": {"const": "create"}, "is_community": {"not": {"const": true}}}}, "then": {"required": ["participants"]}},
    {"if": {"not": {"required": ["action", "is_community"], "properties": {"action": {"const": "create"}, "is_community": {"const": true}}}}, "then": {"properties": {"participants": {"minItems": 1}}}},
    {"if": {"properties": {"action": {"const": "sub_groups"}}}, "then": {"required": ["community_id"]}},
    {"if": {"properties": {"action": {"enum": ["link_group","unlink_group"]}}}, "then": {"required": ["community_id", "group_id"]}},
    {"if": {"properties": {"action": {"enum": ["join_with_link","info_from_link"]}}}, "then": {"required": ["invite_link"]}},
    {"if": {"properties": {"action": {"enum": ["leave","info","participants","invite_link","join_requests","remove_photo"]}}}, "then": {"required": ["group_id"]}},
    {"if": {"properties": {"action": {"enum": ["add_participants","remove_participants","promote","demote"]}}}, "then": {"required": ["group_id", "participants"]}},
    {"if": {"properties": {"action": {"const": "set_name"}}},  "then": {"required": ["group_id", "name"]}},
    {"if": {"properties": {"action": {"const": "set_topic"}}}, "then": {"required": ["group_id", "topic"]}},
    {"if": {"properties": {"action": {"const": "set_settings"}}}, "then": {"required": ["group_id"], "anyOf": [{"required": ["announce"]}, {"required": ["locked"]}, {"required": ["member_add_mode"]}, {"required": ["join_approval"]}]}},
    {"if": {"properties": {"action": {"const": "set_photo"}}}, "then": {"required": ["group_id", "photo_url"]}},
    {"if": {"properties": {"action": {"const": "manage_join_requests"}}}, "then": {"required": ["group_id", "participants", "request_action"]}}
  ]
}`

const appSchema = `{
  "type": "object",
  "required": ["action"],
  "properties": {
    "action": {"type": "string", "enum": ["status","login_qr","login_code","logout","reconnect"], "description": "Connection/session operation. login_qr returns a QR image; logout clears stored credentials (destructive)"},
    "device_id": {"type": "string", "description": "Act as this device instead of the connection default"},
    "phone": {"type": "string", "description": "login_code: phone number in international format (e.g. +628123456789)"}
  },
  "allOf": [
    {"if": {"properties": {"action": {"const": "login_code"}}}, "then": {"required": ["phone"]}}
  ]
}`

const newsletterSchema = `{
  "type": "object",
  "required": ["action"],
  "properties": {
    "action": {"type": "string", "enum": ["follow","unfollow","create","mute","unmute","info","directory","messages","message_updates","live_updates_subscribe","live_updates_unsubscribe","live_updates_list"], "description": "Channel operation"},
    "device_id": {"type": "string", "description": "Act as this device instead of the connection default"},
    "newsletter_id": {"type": "string", "description": "Channel JID ending with @newsletter"},
    "name": {"type": "string", "minLength": 1, "description": "create: channel name"},
    "description": {"type": "string", "description": "create: channel description"},
    "invite": {"type": "string", "description": "info: channel invite link (https://whatsapp.com/channel/...) or code, instead of newsletter_id"},
    "view": {"type": "string", "enum": ["RECOMMENDED","TRENDING","POPULAR","NEW","FEATURED"], "description": "directory: list to browse (default RECOMMENDED)"},
    "search_text": {"type": "string", "description": "directory: search channels by name"},
    "country_codes": {"type": "array", "items": {"type": "string", "minLength": 2, "maxLength": 2}, "description": "directory: ISO country codes, e.g. [\"BR\"]; required unless search_text is set"},
    "categories": {"type": "array", "items": {"type": "string", "enum": ["BUSINESS","ENTERTAINMENT","LIFESTYLE","NEWS","ORGANIZATIONS","PEOPLE","SPORTS"]}, "description": "directory: category filter"},
    "limit": {"type": "integer", "minimum": 0, "maximum": 100, "description": "directory: page size 1-50 (default 25); live_updates_list: rows per page, omit or 0 returns all"},
    "offset": {"type": "integer", "minimum": 0, "default": 0, "description": "live_updates_list: rows to skip"},
    "cursor": {"type": "string", "description": "directory: next_cursor from the previous page"},
    "count": {"type": "integer", "minimum": 1, "maximum": 100, "default": 25, "description": "messages/message_updates: maximum rows per page"},
    "before": {"type": "integer", "minimum": 0, "description": "messages: return messages older than this server_id"},
    "since": {"type": "integer", "minimum": 0, "description": "message_updates: Unix timestamp; only messages updated after it"},
    "after": {"type": "integer", "minimum": 1, "description": "message_updates (required): only messages with server_id greater than this"}
  },
  "allOf": [
    {"if": {"properties": {"action": {"enum": ["follow","unfollow","mute","unmute","messages","message_updates","live_updates_subscribe","live_updates_unsubscribe"]}}}, "then": {"required": ["newsletter_id"]}},
    {"if": {"properties": {"action": {"const": "create"}}}, "then": {"required": ["name"]}},
    {"if": {"properties": {"action": {"const": "info"}}}, "then": {"oneOf": [{"required": ["newsletter_id"]}, {"required": ["invite"]}]}},
    {"if": {"properties": {"action": {"const": "message_updates"}}}, "then": {"required": ["after"]}},
    {"if": {"properties": {"action": {"not": {"const": "live_updates_list"}}}}, "then": {"properties": {"limit": {"minimum": 1, "maximum": 50}}}},
    {"if": {"properties": {"action": {"const": "directory"}}}, "then": {"anyOf": [{"required": ["search_text"], "properties": {"search_text": {"minLength": 1}}}, {"required": ["country_codes"], "properties": {"country_codes": {"minItems": 1}}}]}}
  ]
}`

const userSchema = `{
  "type": "object",
  "required": ["action"],
  "properties": {
    "action": {"type": "string", "enum": ["info","check","lid","business_profile","avatar","subscribe_presence","set_about","set_push_name","remove_avatar","my_privacy","set_privacy","my_groups","my_newsletters","my_contacts_detailed"], "description": "check looks up a phone number. lid returns a contact's LID and phone JID, using the spelling WhatsApp registered; a LID resolves only when this server's session store already holds the pair. set_privacy changes one setting and returns all of them. subscribe_presence receives this user's online/offline events while this account is available. Set WHATSAPP_PRESENCE_ON_CONNECT=available or call whatsapp_send with type=presence and presence=available at runtime. set_push_name changes this account's display name. remove_avatar deletes this account's profile photo. my_* reads this account's own data."},
    "device_id": {"type": "string", "description": "Act as this device instead of the connection default"},
    "participants": {"type": "boolean", "default": false, "description": "my_groups: include members of each returned group without display_name. Use limit to bound the number of groups."},
    "search": {"type": "string", "description": "my_groups: match a substring of the group name or JID (case-insensitive)"},
    "limit": {"type": "integer", "minimum": 0, "maximum": 100, "description": "my_groups/my_newsletters/my_contacts_detailed: rows per page; omit or 0 returns all"},
    "offset": {"type": "integer", "minimum": 0, "default": 0, "description": "my_groups/my_newsletters/my_contacts_detailed: rows to skip"},
    "phone": {"type": "string", "description": "User phone number or JID. check accepts an international number of up to 15 digits or its @s.whatsapp.net JID. lid also accepts an @lid JID. avatar also accepts a group JID."},
    "is_preview": {"type": "boolean", "description": "avatar: return the low-resolution preview (default false)"},
    "is_community": {"type": "boolean", "description": "avatar: phone is a community group JID (default false)"},
    "about": {"type": "string", "minLength": 1, "maxLength": 139, "description": "set_about: profile About text"},
    "push_name": {"type": "string", "minLength": 1, "description": "set_push_name: new display name for this account"},
    "setting": {"type": "string", "enum": ["group_add","last_seen","status","profile","read_receipts","online","call_add","messages","defense","stickers"], "description": "set_privacy: the my_privacy field to change"},
    "value": {"type": "string", "enum": ["all","contacts","contact_allowlist","contact_blacklist","match_last_seen","known","none","on_standard","off"], "description": "set_privacy: group_add/last_seen/status/profile accept all, contacts, contact_blacklist or none; read_receipts all or none; online all or match_last_seen; call_add all or known; messages all or contacts; defense on_standard or off; stickers contacts, contact_allowlist or none"}
  },
  "allOf": [
    {"if": {"properties": {"action": {"enum": ["info","check","lid","business_profile","avatar","subscribe_presence"]}}}, "then": {"required": ["phone"]}},
    {"if": {"properties": {"action": {"const": "set_privacy"}}}, "then": {"required": ["setting", "value"]}},
    {"if": {"properties": {"action": {"const": "set_about"}}}, "then": {"required": ["about"]}},
    {"if": {"properties": {"action": {"const": "set_push_name"}}}, "then": {"required": ["push_name"]}}
  ]
}`
