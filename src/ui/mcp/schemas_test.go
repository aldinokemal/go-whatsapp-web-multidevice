package mcp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/stretchr/testify/require"
)

func compileSchema(t *testing.T, raw string) *jsonschema.Schema {
	t.Helper()
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(raw))
	require.NoError(t, err)
	c := jsonschema.NewCompiler()
	require.NoError(t, c.AddResource("schema.json", doc))
	s, err := c.Compile("schema.json")
	require.NoError(t, err)
	return s
}

func validate(t *testing.T, s *jsonschema.Schema, payload string) error {
	t.Helper()
	v, err := jsonschema.UnmarshalJSON(strings.NewReader(payload))
	require.NoError(t, err)
	return s.Validate(v)
}

func TestSchemas(t *testing.T) {
	tests := []struct {
		name    string
		schema  string
		payload string
		wantErr bool
	}{
		{"styled text status", sendSchema, `{"type":"text","phone":"status@broadcast","message":"Hi","font":"system","background_color":"#003344"}`, false},
		{"no status styling on direct text", sendSchema, `{"type":"text","phone":"628","message":"Hi","text_color":"#003344"}`, true},
		{"styled group status", sendSchema, `{"type":"text","phone":"120363025246125486@g.us","message":"Hi","as_group_status":true,"font":"system","text_color":"#003344"}`, false},
		{"no status styling on a plain group text", sendSchema, `{"type":"text","phone":"120363025246125486@g.us","message":"Hi","as_group_status":false,"font":"system"}`, true},
		{"video group status", sendSchema, `{"type":"video","phone":"120363025246125486@g.us","video_url":"http://x/a.mp4","as_group_status":true}`, false},
		{"no audio group status", sendSchema, `{"type":"audio","phone":"120363025246125486@g.us","audio_url":"http://x/a.ogg","as_group_status":true}`, true},
		{"no view once group status", sendSchema, `{"type":"text","phone":"120363025246125486@g.us","message":"Hi","as_group_status":true,"view_once":true}`, true},
		{"no video note group status", sendSchema, `{"type":"image","phone":"120363025246125486@g.us","image_url":"http://x/a.png","as_group_status":true,"as_note":true}`, true},
		{"group status with the exclusions off", sendSchema, `{"type":"image","phone":"120363025246125486@g.us","image_url":"http://x/a.png","as_group_status":true,"view_once":false,"as_note":false}`, false},
		{"group status revoke only on revoke", messageSchema, `{"action":"react","phone":"120363025246125486@g.us","message_id":"M","as_group_status":true}`, true},
		{"group status revoke", messageSchema, `{"action":"revoke","phone":"120363025246125486@g.us","message_id":"M","as_group_status":true}`, false},
		{"custom preview requires a link send", sendSchema, `{"type":"text","phone":"628","message":"Hi","preview_title":"Title"}`, true},
		{"cannot withdraw by omission", messageSchema, `{"action":"poll_vote","phone":"628","message_id":"p1"}`, true},
		{"explicit poll withdrawal", messageSchema, `{"action":"poll_vote","phone":"628","message_id":"p1","options":[]}`, false},
		{"delete needs chat", chatSchema, `{"action":"delete"}`, true},
		{"approval false is valid", groupSchema, `{"action":"set_settings","group_id":"123@g.us","join_approval":false}`, false},
		{"bad member mode before other changes", groupSchema, `{"action":"set_settings","group_id":"123@g.us","locked":true,"member_add_mode":"bad"}`, true},
		{"about needs text", userSchema, `{"action":"set_about"}`, true},
		{"remove avatar needs nothing", userSchema, `{"action":"remove_avatar"}`, false},
		// ---- whatsapp_send ----
		{"send text ok", sendSchema, `{"type":"text","phone":"628","message":"hi"}`, false},
		{"send text missing message", sendSchema, `{"type":"text","phone":"628"}`, true},
		{"send missing phone", sendSchema, `{"type":"text","message":"hi"}`, true},
		{"send bad type", sendSchema, `{"type":"fax","phone":"628"}`, true},
		{"send image ok", sendSchema, `{"type":"image","phone":"628","image_url":"http://x/a.png","caption":"c"}`, false},
		{"send image missing url", sendSchema, `{"type":"image","phone":"628"}`, true},
		{"send video ok", sendSchema, `{"type":"video","phone":"628","video_url":"http://x/a.mp4"}`, false},
		{"send video note", sendSchema, `{"type":"video","phone":"628","video_url":"http://x/a.mp4","as_note":true}`, false},
		{"send video note bad flag", sendSchema, `{"type":"video","phone":"628","video_url":"http://x/a.mp4","as_note":"yes"}`, true},
		{"send video missing url", sendSchema, `{"type":"video","phone":"628"}`, true},
		{"send audio ok", sendSchema, `{"type":"audio","phone":"628","audio_url":"http://x/a.ogg","ptt":true}`, false},
		{"send audio missing url", sendSchema, `{"type":"audio","phone":"628"}`, true},
		{"send document ok", sendSchema, `{"type":"document","phone":"628","file_url":"http://x/a.pdf"}`, false},
		{"send document missing url", sendSchema, `{"type":"document","phone":"628"}`, true},
		{"send sticker ok", sendSchema, `{"type":"sticker","phone":"628","sticker_url":"http://x/a.png"}`, false},
		{"send sticker missing url", sendSchema, `{"type":"sticker","phone":"628"}`, true},
		{"send image base64 ok", sendSchema, `{"type":"image","phone":"628","content_base64":"aGk=","filename":"a.png"}`, false},
		{"send document base64 ok", sendSchema, `{"type":"document","phone":"628","content_base64":"aGk=","filename":"a.pdf"}`, false},
		{"send audio base64 ok", sendSchema, `{"type":"audio","phone":"628","content_base64":"aGk=","mime_type":"audio/ogg"}`, false},
		{"send video base64 ok", sendSchema, `{"type":"video","phone":"628","content_base64":"aGk="}`, false},
		{"send sticker base64 ok", sendSchema, `{"type":"sticker","phone":"628","content_base64":"aGk="}`, false},
		{"send image data URL ok", sendSchema, `{"type":"image","phone":"628","content_base64":"data:image/png;base64,aGk="}`, false},
		{"send image url and base64", sendSchema, `{"type":"image","phone":"628","image_url":"http://x/a.png","content_base64":"aGk="}`, true},
		{"send location ok", sendSchema, `{"type":"location","phone":"628","latitude":"-6.2","longitude":"106.8"}`, false},
		{"send location missing lng", sendSchema, `{"type":"location","phone":"628","latitude":"-6.2"}`, true},
		{"send contact ok", sendSchema, `{"type":"contact","phone":"628","contact_name":"A","contact_phone":"629"}`, false},
		{"send contact missing name", sendSchema, `{"type":"contact","phone":"628","contact_phone":"629"}`, true},
		{"send poll ok", sendSchema, `{"type":"poll","phone":"628","question":"q","options":["a","b"]}`, false},
		{"send poll one option", sendSchema, `{"type":"poll","phone":"628","question":"q","options":["a"]}`, true},
		{"send link ok", sendSchema, `{"type":"link","phone":"628","link":"http://x","caption":"c"}`, false},
		{"send link missing caption", sendSchema, `{"type":"link","phone":"628","link":"http://x"}`, true},
		{"send forward ok", sendSchema, `{"type":"forward","phone":"628","message_id":"M1"}`, false},
		{"send forward missing id", sendSchema, `{"type":"forward","phone":"628"}`, true},
		{"send with device_id", sendSchema, `{"type":"text","phone":"628","message":"hi","device_id":"dev2"}`, false},
		{"send scheduled", sendSchema, `{"type":"text","phone":"628","message":"hi","scheduled_at":"2026-09-22T10:00:00Z","timezone":"UTC","recurrence":"once"}`, false},
		{"send weekly integer weekdays", sendSchema, `{"type":"text","phone":"628","message":"hi","scheduled_at":"2026-09-22T10:00:00Z","timezone":"UTC","recurrence":"weekly","weekdays":[1,3]}`, false},
		{"send weekly string weekdays", sendSchema, `{"type":"text","phone":"628","message":"hi","scheduled_at":"2026-09-22T10:00:00Z","timezone":"UTC","recurrence":"weekly","weekdays":["1"]}`, true},
		{"send weekday out of range", sendSchema, `{"type":"text","phone":"628","message":"hi","recurrence":"weekly","weekdays":[7]}`, true},
		{"send poll max_answer zero", sendSchema, `{"type":"poll","phone":"628","question":"q","options":["a","b"],"max_answer":0}`, true},
		{"send forward duration allowed", sendSchema, `{"type":"forward","phone":"628","message_id":"M1","duration":604800}`, false},
		{"send forward duration not allowed", sendSchema, `{"type":"forward","phone":"628","message_id":"M1","duration":3600}`, true},
		{"send interactive buttons ok", sendSchema, `{"type":"interactive","phone":"628","body":"b","buttons":[{"name":"quick_reply","params":{"display_text":"Y","id":"y"}}]}`, false},
		{"send interactive cards ok", sendSchema, `{"type":"interactive","phone":"628","body":"b","cards":[{"body":"a","buttons":[{"name":"quick_reply","params":{}}]},{"body":"b","buttons":[{"name":"quick_reply","params":{}}]}]}`, false},
		{"send interactive missing body", sendSchema, `{"type":"interactive","phone":"628","buttons":[{"name":"quick_reply","params":{}}]}`, true},
		{"send interactive neither buttons nor cards", sendSchema, `{"type":"interactive","phone":"628","body":"b"}`, true},
		{"send interactive both buttons and cards", sendSchema, `{"type":"interactive","phone":"628","body":"b","buttons":[{"name":"quick_reply","params":{}}],"cards":[{"body":"a","buttons":[{"name":"quick_reply","params":{}}]},{"body":"b","buttons":[{"name":"quick_reply","params":{}}]}]}`, true},
		{"send interactive unknown button", sendSchema, `{"type":"interactive","phone":"628","body":"b","buttons":[{"name":"fax","params":{}}]}`, true},
		{"send interactive params not object", sendSchema, `{"type":"interactive","phone":"628","body":"b","buttons":[{"name":"quick_reply","params":"x"}]}`, true},
		{"send interactive card unknown button", sendSchema, `{"type":"interactive","phone":"628","body":"b","cards":[{"body":"a","buttons":[{"name":"fax","params":{}}]},{"body":"b","buttons":[{"name":"quick_reply","params":{}}]}]}`, true},
		{"send interactive card send_location", sendSchema, `{"type":"interactive","phone":"628","body":"b","cards":[{"body":"a","buttons":[{"name":"send_location","params":{}}]},{"body":"b","buttons":[{"name":"quick_reply","params":{}}]}]}`, true},
		{"send presence ok without phone", sendSchema, `{"type":"presence","presence":"available"}`, false},
		{"send presence missing value", sendSchema, `{"type":"presence"}`, true},
		{"send presence bad value", sendSchema, `{"type":"presence","presence":"busy"}`, true},
		{"send chat_presence ok", sendSchema, `{"type":"chat_presence","phone":"628","action":"start"}`, false},
		{"send chat_presence recording", sendSchema, `{"type":"chat_presence","phone":"628","action":"recording"}`, false},
		{"send chat_presence missing action", sendSchema, `{"type":"chat_presence","phone":"628"}`, true},
		{"send chat_presence bad action", sendSchema, `{"type":"chat_presence","phone":"628","action":"record"}`, true},
		{"send chat_presence missing phone", sendSchema, `{"type":"chat_presence","action":"start"}`, true},
		{"send text duration allowed", sendSchema, `{"type":"text","phone":"628","message":"hi","duration":86400}`, false},
		{"send image reply ok", sendSchema, `{"type":"image","phone":"628","image_url":"http://x/a.png","reply_message_id":"R1"}`, false},
		{"send interactive one card", sendSchema, `{"type":"interactive","phone":"628","body":"b","cards":[{"body":"a","buttons":[{"name":"quick_reply","params":{}}]}]}`, true},

		// ---- whatsapp_schedule ----
		{"schedule list", scheduleSchema, `{"action":"list"}`, false},
		{"schedule list limit zero", scheduleSchema, `{"action":"list","limit":0}`, true},
		{"schedule list limit over max", scheduleSchema, `{"action":"list","limit":101}`, true},
		{"schedule list fractional limit", scheduleSchema, `{"action":"list","limit":2.5}`, true},
		{"schedule list negative offset", scheduleSchema, `{"action":"list","offset":-1}`, true},
		{"schedule get", scheduleSchema, `{"action":"get","schedule_id":"s1"}`, false},
		{"schedule get missing id", scheduleSchema, `{"action":"get"}`, true},

		// ---- whatsapp_message ----
		{"msg react ok", messageSchema, `{"action":"react","phone":"628","message_id":"M1","emoji":"👍"}`, false},
		{"msg react no emoji ok (removes reaction)", messageSchema, `{"action":"react","phone":"628","message_id":"M1"}`, false},
		{"msg edit ok", messageSchema, `{"action":"edit","phone":"628","message_id":"M1","message":"new"}`, false},
		{"msg edit with link ok", messageSchema, `{"action":"edit","phone":"628","message_id":"M1","message":"new","link":"https://example.com"}`, false},
		{"msg edit link not string", messageSchema, `{"action":"edit","phone":"628","message_id":"M1","message":"new","link":1}`, true},
		{"msg edit missing message", messageSchema, `{"action":"edit","phone":"628","message_id":"M1"}`, true},
		{"msg revoke ok", messageSchema, `{"action":"revoke","phone":"628","message_id":"M1"}`, false},
		{"msg delete ok", messageSchema, `{"action":"delete","phone":"628","message_id":"M1"}`, false},
		{"msg mark_read ok", messageSchema, `{"action":"mark_read","phone":"628","message_id":"M1"}`, false},
		{"msg mark_played ok", messageSchema, `{"action":"mark_played","phone":"628","message_id":"M1"}`, false},
		{"msg star ok", messageSchema, `{"action":"star","phone":"628","message_id":"M1"}`, false},
		{"msg unstar ok", messageSchema, `{"action":"unstar","phone":"628","message_id":"M1"}`, false},
		{"msg download_media ok", messageSchema, `{"action":"download_media","phone":"628","message_id":"M1"}`, false},
		{"msg download_media content", messageSchema, `{"action":"download_media","phone":"628","message_id":"M1","return":"content"}`, false},
		{"msg download_media invalid return", messageSchema, `{"action":"download_media","phone":"628","message_id":"M1","return":"other"}`, true},
		{"msg missing message_id", messageSchema, `{"action":"react","phone":"628"}`, true},
		{"msg pin ok", messageSchema, `{"action":"pin","phone":"628","message_id":"M1","duration":86400}`, false},
		{"msg pin bad duration", messageSchema, `{"action":"pin","phone":"628","message_id":"M1","duration":60}`, true},
		{"msg unpin ok", messageSchema, `{"action":"unpin","phone":"628","message_id":"M1"}`, false},
		{"msg bad action", messageSchema, `{"action":"bogus","phone":"628","message_id":"M1"}`, true},

		// ---- whatsapp_chat ----
		{"chat list_chats ok", chatSchema, `{"action":"list_chats","limit":10,"search":"bob"}`, false},
		{"chat list_contacts ok", chatSchema, `{"action":"list_contacts","limit":25,"offset":25}`, false},
		{"chat list_contacts malformed limit", chatSchema, `{"action":"list_contacts","limit":"25"}`, true},
		{"chat list_contacts negative offset", chatSchema, `{"action":"list_contacts","offset":-1}`, true},
		{"chat get_messages ok", chatSchema, `{"action":"get_messages","chat_jid":"628@s.whatsapp.net","media_only":true}`, false},
		{"chat get_messages missing jid", chatSchema, `{"action":"get_messages"}`, true},
		{"chat archive ok", chatSchema, `{"action":"archive","chat_jid":"628@s.whatsapp.net","archived":true}`, false},
		{"chat archive missing flag", chatSchema, `{"action":"archive","chat_jid":"628@s.whatsapp.net"}`, true},
		{"chat bad action", chatSchema, `{"action":"nuke"}`, true},
		{"chat pin ok", chatSchema, `{"action":"pin","chat_jid":"628@s.whatsapp.net","pinned":false}`, false},
		{"chat pin missing flag", chatSchema, `{"action":"pin","chat_jid":"628@s.whatsapp.net"}`, true},
		{"chat read ok", chatSchema, `{"action":"read","chat_jid":"628@s.whatsapp.net","read":false}`, false},
		{"chat read missing flag", chatSchema, `{"action":"read","chat_jid":"628@s.whatsapp.net"}`, true},
		{"chat read missing jid", chatSchema, `{"action":"read","read":true}`, true},
		{"chat mute ok", chatSchema, `{"action":"mute","chat_jid":"628@s.whatsapp.net","muted":true,"duration_seconds":28800}`, false},
		{"chat mute always ok", chatSchema, `{"action":"mute","chat_jid":"628@s.whatsapp.net","muted":true}`, false},
		{"chat unmute ok", chatSchema, `{"action":"mute","chat_jid":"628@s.whatsapp.net","muted":false}`, false},
		{"chat mute missing flag", chatSchema, `{"action":"mute","chat_jid":"628@s.whatsapp.net"}`, true},
		{"chat mute bad duration", chatSchema, `{"action":"mute","chat_jid":"628@s.whatsapp.net","muted":true,"duration_seconds":60}`, true},
		{"chat set_disappearing ok", chatSchema, `{"action":"set_disappearing","chat_jid":"628@s.whatsapp.net","timer_seconds":0}`, false},
		{"chat set_disappearing missing timer", chatSchema, `{"action":"set_disappearing","chat_jid":"628@s.whatsapp.net"}`, true},
		{"chat set_disappearing bad timer", chatSchema, `{"action":"set_disappearing","chat_jid":"628@s.whatsapp.net","timer_seconds":3600}`, true},
		{"chat request_history ok", chatSchema, `{"action":"request_history","chat_jid":"628@s.whatsapp.net"}`, false},
		{"chat request_history missing jid", chatSchema, `{"action":"request_history"}`, true},
		{"chat request_history count over max", chatSchema, `{"action":"request_history","chat_jid":"628@s.whatsapp.net","count":501}`, true},
		{"chat list_chats limit at max", chatSchema, `{"action":"list_chats","limit":100}`, false},
		{"chat list_chats limit over max", chatSchema, `{"action":"list_chats","limit":101}`, true},
		{"chat list_chats limit zero", chatSchema, `{"action":"list_chats","limit":0}`, true},
		{"chat get_messages limit zero", chatSchema, `{"action":"get_messages","chat_jid":"628@s.whatsapp.net","limit":0}`, true},
		{"chat list_contacts zero limit returns all", chatSchema, `{"action":"list_contacts","limit":0}`, false},
		{"chat list_chats negative offset", chatSchema, `{"action":"list_chats","offset":-1}`, true},
		{"chat list_chats malformed archive filter", chatSchema, `{"action":"list_chats","archived":"false"}`, true},
		{"chat list_chats malformed limit", chatSchema, `{"action":"list_chats","limit":"25"}`, true},
		{"chat get_messages limit over max", chatSchema, `{"action":"get_messages","chat_jid":"628@s.whatsapp.net","limit":500}`, true},

		// ---- whatsapp_newsletter ----
		{"newsletter follow ok", newsletterSchema, `{"action":"follow","newsletter_id":"1@newsletter"}`, false},
		{"newsletter follow missing id", newsletterSchema, `{"action":"follow"}`, true},
		{"newsletter create ok", newsletterSchema, `{"action":"create","name":"News","description":"Daily"}`, false},
		{"newsletter create missing name", newsletterSchema, `{"action":"create"}`, true},
		{"newsletter create empty name", newsletterSchema, `{"action":"create","name":""}`, true},
		{"newsletter mute ok", newsletterSchema, `{"action":"mute","newsletter_id":"1@newsletter"}`, false},
		{"newsletter unmute missing id", newsletterSchema, `{"action":"unmute"}`, true},
		{"newsletter info by id", newsletterSchema, `{"action":"info","newsletter_id":"1@newsletter"}`, false},
		{"newsletter info by invite", newsletterSchema, `{"action":"info","invite":"0029Va"}`, false},
		{"newsletter info missing key", newsletterSchema, `{"action":"info"}`, true},
		{"newsletter info both keys", newsletterSchema, `{"action":"info","newsletter_id":"1@newsletter","invite":"0029Va"}`, true},
		{"newsletter directory ok", newsletterSchema, `{"action":"directory","view":"TRENDING","country_codes":["BR"]}`, false},
		{"newsletter directory bad view", newsletterSchema, `{"action":"directory","view":"HOT","country_codes":["BR"]}`, true},
		{"newsletter directory featured", newsletterSchema, `{"action":"directory","view":"FEATURED","country_codes":["BR"]}`, false},
		{"newsletter directory search only", newsletterSchema, `{"action":"directory","search_text":"news"}`, false},
		{"newsletter directory missing country", newsletterSchema, `{"action":"directory","view":"POPULAR"}`, true},
		{"newsletter directory empty country", newsletterSchema, `{"action":"directory","view":"POPULAR","country_codes":[]}`, true},
		{"newsletter directory bad category", newsletterSchema, `{"action":"directory","search_text":"x","categories":["POLITICS"]}`, true},
		{"newsletter updates ok", newsletterSchema, `{"action":"message_updates","newsletter_id":"1@newsletter","after":10}`, false},
		{"newsletter updates missing after", newsletterSchema, `{"action":"message_updates","newsletter_id":"1@newsletter"}`, true},
		{"newsletter updates zero after", newsletterSchema, `{"action":"message_updates","newsletter_id":"1@newsletter","after":0}`, true},
		{"newsletter directory zero limit", newsletterSchema, `{"action":"directory","search_text":"news","limit":0}`, true},
		{"newsletter messages zero count", newsletterSchema, `{"action":"messages","newsletter_id":"1@newsletter","count":0}`, true},
		{"newsletter messages negative before", newsletterSchema, `{"action":"messages","newsletter_id":"1@newsletter","before":-1}`, true},
		{"newsletter updates zero after", newsletterSchema, `{"action":"message_updates","newsletter_id":"1@newsletter","after":0}`, true},
		{"newsletter updates negative since", newsletterSchema, `{"action":"message_updates","newsletter_id":"1@newsletter","after":1,"since":-1}`, true},
		{"newsletter messages count too high", newsletterSchema, `{"action":"messages","newsletter_id":"1@newsletter","count":101}`, true},
		{"newsletter live list ok", newsletterSchema, `{"action":"live_updates_list"}`, false},
		{"newsletter live list max", newsletterSchema, `{"action":"live_updates_list","limit":100,"offset":25}`, false},
		{"newsletter live list over max", newsletterSchema, `{"action":"live_updates_list","limit":101}`, true},
		{"newsletter live list zero limit returns all", newsletterSchema, `{"action":"live_updates_list","limit":0}`, false},
		{"newsletter live list wrong offset type", newsletterSchema, `{"action":"live_updates_list","offset":"2"}`, true},
		{"newsletter live list negative offset", newsletterSchema, `{"action":"live_updates_list","offset":-1}`, true},
		{"newsletter directory max", newsletterSchema, `{"action":"directory","search_text":"news","limit":50}`, false},
		{"newsletter directory over max", newsletterSchema, `{"action":"directory","search_text":"news","limit":51}`, true},
		{"newsletter live subscribe missing id", newsletterSchema, `{"action":"live_updates_subscribe"}`, true},
		// ---- whatsapp_group ----
		{"group create ok", groupSchema, `{"action":"create","title":"T","participants":["628"]}`, false},
		{"group create missing title", groupSchema, `{"action":"create"}`, true},
		{"group create missing participants", groupSchema, `{"action":"create","title":"T"}`, true},
		{"group info_from_link ok", groupSchema, `{"action":"info_from_link","invite_link":"https://chat.whatsapp.com/x"}`, false},
		{"group info_from_link missing link", groupSchema, `{"action":"info_from_link"}`, true},
		{"group set_photo ok", groupSchema, `{"action":"set_photo","group_id":"123@g.us","photo_url":"https://x/p.jpg"}`, false},
		{"group set_photo missing url", groupSchema, `{"action":"set_photo","group_id":"123@g.us"}`, true},
		{"group remove_photo ok", groupSchema, `{"action":"remove_photo","group_id":"123@g.us"}`, false},
		{"group remove_photo missing id", groupSchema, `{"action":"remove_photo"}`, true},
		{"group create empty participants", groupSchema, `{"action":"create","title":"T","participants":[]}`, true},
		{"group add blank participant", groupSchema, `{"action":"add_participants","group_id":"123@g.us","participants":[""]}`, true},
		{"group join empty link", groupSchema, `{"action":"join_with_link","invite_link":""}`, true},
		{"group set_photo empty url", groupSchema, `{"action":"set_photo","group_id":"123@g.us","photo_url":""}`, true},
		{"group join ok", groupSchema, `{"action":"join_with_link","invite_link":"http://chat.whatsapp.com/x"}`, false},
		{"group join missing link", groupSchema, `{"action":"join_with_link"}`, true},
		{"group leave ok", groupSchema, `{"action":"leave","group_id":"123@g.us"}`, false},
		{"group leave missing id", groupSchema, `{"action":"leave"}`, true},
		{"group info ok", groupSchema, `{"action":"info","group_id":"123@g.us"}`, false},
		{"group participants ok", groupSchema, `{"action":"participants","group_id":"123@g.us"}`, false},
		{"group participants paged", groupSchema, `{"action":"participants","group_id":"123@g.us","limit":100,"offset":12}`, false},
		{"group participants zero limit returns all", groupSchema, `{"action":"participants","group_id":"123@g.us","limit":0}`, false},
		{"group participants negative limit", groupSchema, `{"action":"participants","group_id":"123@g.us","limit":-1}`, true},
		{"group participants negative offset", groupSchema, `{"action":"participants","group_id":"123@g.us","offset":-1}`, true},
		{"group add ok", groupSchema, `{"action":"add_participants","group_id":"123@g.us","participants":["628"]}`, false},
		{"group add missing participants", groupSchema, `{"action":"add_participants","group_id":"123@g.us"}`, true},
		{"group remove ok", groupSchema, `{"action":"remove_participants","group_id":"123@g.us","participants":["628"]}`, false},
		{"group promote ok", groupSchema, `{"action":"promote","group_id":"123@g.us","participants":["628"]}`, false},
		{"group demote ok", groupSchema, `{"action":"demote","group_id":"123@g.us","participants":["628"]}`, false},
		{"group invite_link ok", groupSchema, `{"action":"invite_link","group_id":"123@g.us","reset":true}`, false},
		{"group set_name ok", groupSchema, `{"action":"set_name","group_id":"123@g.us","name":"N"}`, false},
		{"group set_name missing name", groupSchema, `{"action":"set_name","group_id":"123@g.us"}`, true},
		{"group set_name too long", groupSchema, `{"action":"set_name","group_id":"123@g.us","name":"abcdefghijklmnopqrstuvwxyz"}`, true},
		{"group set_topic ok", groupSchema, `{"action":"set_topic","group_id":"123@g.us","topic":"T"}`, false},
		{"group set_settings announce", groupSchema, `{"action":"set_settings","group_id":"123@g.us","announce":true}`, false},
		{"group set_settings locked", groupSchema, `{"action":"set_settings","group_id":"123@g.us","locked":false}`, false},
		{"group set_settings neither", groupSchema, `{"action":"set_settings","group_id":"123@g.us"}`, true},
		{"group join_requests ok", groupSchema, `{"action":"join_requests","group_id":"123@g.us"}`, false},
		{"group join_requests paged", groupSchema, `{"action":"join_requests","group_id":"123@g.us","limit":100,"offset":12}`, false},
		{"group join_requests zero limit returns all", groupSchema, `{"action":"join_requests","group_id":"123@g.us","limit":0}`, false},
		{"group join_requests negative offset", groupSchema, `{"action":"join_requests","group_id":"123@g.us","offset":-1}`, true},
		{"group manage_join_requests ok", groupSchema, `{"action":"manage_join_requests","group_id":"123@g.us","participants":["628"],"request_action":"approve"}`, false},
		{"group manage_join_requests bad verb", groupSchema, `{"action":"manage_join_requests","group_id":"123@g.us","participants":["628"],"request_action":"ban"}`, true},
		{"group manage_join_requests missing verb", groupSchema, `{"action":"manage_join_requests","group_id":"123@g.us","participants":["628"]}`, true},

		// ---- whatsapp_app ----
		{"app status ok", appSchema, `{"action":"status"}`, false},
		{"app login_qr ok", appSchema, `{"action":"login_qr"}`, false},
		{"app login_code ok", appSchema, `{"action":"login_code","phone":"+628123"}`, false},
		{"app login_code missing phone", appSchema, `{"action":"login_code"}`, true},
		{"app logout ok", appSchema, `{"action":"logout"}`, false},
		{"app reconnect ok", appSchema, `{"action":"reconnect"}`, false},
		{"app bad action", appSchema, `{"action":"restart"}`, true},

		// ---- whatsapp_user ----
		{"user info ok", userSchema, `{"action":"info","phone":"628"}`, false},
		{"user info missing phone", userSchema, `{"action":"info"}`, true},
		{"user check ok", userSchema, `{"action":"check","phone":"628"}`, false},
		{"user check missing phone", userSchema, `{"action":"check"}`, true},
		{"user lid ok", userSchema, `{"action":"lid","phone":"123456789012345@lid"}`, false},
		{"user lid missing phone", userSchema, `{"action":"lid"}`, true},
		{"user business_profile missing phone", userSchema, `{"action":"business_profile"}`, true},
		{"user avatar ok", userSchema, `{"action":"avatar","phone":"628","is_preview":true,"is_community":false}`, false},
		{"user avatar missing phone", userSchema, `{"action":"avatar"}`, true},
		{"user subscribe_presence missing phone", userSchema, `{"action":"subscribe_presence"}`, true},
		{"user set_push_name ok", userSchema, `{"action":"set_push_name","push_name":"Aldo"}`, false},
		{"user set_push_name missing name", userSchema, `{"action":"set_push_name"}`, true},
		{"user set_push_name empty name", userSchema, `{"action":"set_push_name","push_name":""}`, true},
		{"user my_privacy ok", userSchema, `{"action":"my_privacy"}`, false},
		{"user set_privacy ok", userSchema, `{"action":"set_privacy","setting":"last_seen","value":"contacts"}`, false},
		{"user set_privacy missing value", userSchema, `{"action":"set_privacy","setting":"last_seen"}`, true},
		{"user my_groups ok", userSchema, `{"action":"my_groups"}`, false},
		{"user my_groups paged", userSchema, `{"action":"my_groups","limit":100,"offset":12}`, false},
		{"user my_groups zero limit returns all", userSchema, `{"action":"my_groups","limit":0}`, false},
		{"user my_groups negative limit", userSchema, `{"action":"my_groups","limit":-1}`, true},
		{"user my_groups negative offset", userSchema, `{"action":"my_groups","offset":-1}`, true},
		{"user my_groups invalid search", userSchema, `{"action":"my_groups","search":false}`, true},
		{"user my_newsletters ok", userSchema, `{"action":"my_newsletters"}`, false},
		{"user my_newsletters paged", userSchema, `{"action":"my_newsletters","limit":100,"offset":25}`, false},
		{"user my_newsletters limit over max", userSchema, `{"action":"my_newsletters","limit":101}`, true},
		{"user my_newsletters wrong type", userSchema, `{"action":"my_newsletters","limit":"25"}`, true},
		{"user my_newsletters negative offset", userSchema, `{"action":"my_newsletters","offset":-1}`, true},
		{"user my_contacts_detailed ok", userSchema, `{"action":"my_contacts_detailed","device_id":"dev2","limit":25,"offset":25}`, false},
		{"user my_contacts_detailed zero limit returns all", userSchema, `{"action":"my_contacts_detailed","limit":0}`, false},
		{"user my_contacts_detailed malformed offset", userSchema, `{"action":"my_contacts_detailed","offset":1.5}`, true},
		{"user bad action", userSchema, `{"action":"change_avatar"}`, true},
	}

	// compile each schema once
	compiled := map[string]*jsonschema.Schema{}
	for _, raw := range []string{sendSchema, scheduleSchema, messageSchema, chatSchema, groupSchema, appSchema, newsletterSchema, userSchema} {
		compiled[raw] = compileSchema(t, raw)
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validate(t, compiled[tt.schema], tt.payload)
			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

// Clients can tell from contentEncoding that the argument holds a file's bytes.
func TestSendSchemaMarksInlineContentAsBase64(t *testing.T) {
	var schema struct {
		Properties map[string]struct {
			ContentEncoding string `json:"contentEncoding"`
		} `json:"properties"`
	}
	require.NoError(t, json.Unmarshal([]byte(sendSchema), &schema))
	require.Contains(t, schema.Properties, "content_base64")
	for name, property := range schema.Properties {
		if name == "content_base64" {
			require.Equal(t, "base64", property.ContentEncoding)
			continue
		}
		require.Empty(t, property.ContentEncoding, name)
	}
}
