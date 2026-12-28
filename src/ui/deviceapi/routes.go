package deviceapi

import (
	"maps"
	"slices"
	"strings"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/mcp/oauth"
	"github.com/gofiber/fiber/v3"
)

// Each authenticated endpoint requires every listed scope. A nil list denies
// Device API access, including for newly registered, unclassified routes.
// Only MCP delegates the entire scope check to its per-tool middleware.
var routeScopes = map[string][]string{
	"GET /":                            nil,
	"GET /app/info":                    nil,
	"GET /app/metrics":                 nil,
	"GET /metrics":                     nil,
	"GET /devices":                     nil,
	"POST /devices":                    nil,
	"DELETE /devices/:device_id":       nil,
	"POST /devices/:device_id/api-key": nil,
	"POST /devices/:device_id/api-key/rotate":    nil,
	"DELETE /devices/:device_id/api-key":         nil,
	"GET /devices/:device_id/webhook":            nil,
	"PATCH /devices/:device_id/webhook":          nil,
	"GET /devices/:device_id/proxy":              nil,
	"PUT /devices/:device_id/proxy":              nil,
	"POST /devices/:device_id/proxy/check":       nil,
	"GET /devices/:device_id/chatwoot/config":    nil,
	"PUT /devices/:device_id/chatwoot/config":    nil,
	"DELETE /devices/:device_id/chatwoot/config": nil,
	"POST /chatwoot/sync":                        nil,
	"GET /chatwoot/sync/status":                  nil,
	"GET /chatwoot/configs":                      nil,

	"GET /mcp":    {},
	"POST /mcp":   {},
	"DELETE /mcp": {},

	"GET /devices/:device_id":                   {oauth.ScopeRead},
	"GET /devices/:device_id/status":            {oauth.ScopeRead},
	"GET /devices/:device_id/login":             {oauth.ScopeSession},
	"POST /devices/:device_id/login/code":       {oauth.ScopeSession},
	"POST /devices/:device_id/logout":           {oauth.ScopeSession},
	"POST /devices/:device_id/reconnect":        {oauth.ScopeSession},
	"GET /devices/:device_id/passkey":           {oauth.ScopeSession},
	"POST /devices/:device_id/passkey/response": {oauth.ScopeSession},
	"POST /devices/:device_id/passkey/confirm":  {oauth.ScopeSession},

	"GET /ws":             {oauth.ScopeRead},
	"GET /call/logs":      {oauth.ScopeRead},
	"GET /call/status":    {oauth.ScopeRead},
	"POST /call/reject":   {oauth.ScopeRead, oauth.ScopeSend},
	"POST /call/start":    {oauth.ScopeRead, oauth.ScopeSend},
	"POST /call/answer":   {oauth.ScopeRead, oauth.ScopeSend},
	"POST /call/hangup":   {oauth.ScopeRead, oauth.ScopeSend},
	"POST /call/media":    {oauth.ScopeRead, oauth.ScopeSend},
	"GET /call/recording": {oauth.ScopeRead, oauth.ScopeSend},
	"GET /call/audio":     {oauth.ScopeRead, oauth.ScopeSend},
	"GET /call/video":     {oauth.ScopeRead, oauth.ScopeSend},

	"POST /send/message":           {oauth.ScopeSend},
	"POST /send/interactive":       {oauth.ScopeSend},
	"POST /send/interactive-reply": {oauth.ScopeRead, oauth.ScopeSend},
	"POST /send/image":             {oauth.ScopeSend},
	"POST /send/file":              {oauth.ScopeSend},
	"POST /send/video":             {oauth.ScopeSend},
	"POST /send/sticker":           {oauth.ScopeSend},
	"POST /send/contact":           {oauth.ScopeSend},
	"POST /send/link":              {oauth.ScopeSend},
	"POST /send/location":          {oauth.ScopeSend},
	"POST /send/audio":             {oauth.ScopeSend},
	"POST /send/poll":              {oauth.ScopeSend},
	"POST /send/presence":          {oauth.ScopeSend},
	"POST /send/chat-presence":     {oauth.ScopeSend},

	"GET /send/schedules":                      {oauth.ScopeRead},
	"GET /send/schedules/:schedule_id":         {oauth.ScopeRead},
	"POST /send/schedules/:schedule_id/pause":  {oauth.ScopeManage},
	"POST /send/schedules/:schedule_id/resume": {oauth.ScopeManage},
	"POST /send/schedules/:schedule_id/cancel": {oauth.ScopeManage},
	"POST /send/blasts/preview":                {oauth.ScopeSend},
	"POST /send/blasts":                        {oauth.ScopeSend},
	"GET /send/blasts":                         {oauth.ScopeRead},
	"GET /send/blasts/:id":                     {oauth.ScopeRead},
	"GET /send/blasts/:id/recipients":          {oauth.ScopeRead},
	"POST /send/blasts/:id/pause":              {oauth.ScopeManage},
	"POST /send/blasts/:id/resume":             {oauth.ScopeManage},
	"POST /send/blasts/:id/cancel":             {oauth.ScopeManage},

	"GET /message/:message_id/download":   {oauth.ScopeRead},
	"POST /message/:message_id/reaction":  {oauth.ScopeSend},
	"POST /message/:message_id/poll-vote": {oauth.ScopeSend},
	"POST /message/:message_id/update":    {oauth.ScopeSend},
	"POST /message/:message_id/forward":   {oauth.ScopeRead, oauth.ScopeSend},
	"POST /message/:message_id/read":      {oauth.ScopeManage},
	"POST /message/:message_id/played":    {oauth.ScopeManage},
	"POST /message/:message_id/star":      {oauth.ScopeManage},
	"POST /message/:message_id/unstar":    {oauth.ScopeManage},
	"POST /message/:message_id/pin":       {oauth.ScopeManage},
	"POST /message/:message_id/unpin":     {oauth.ScopeManage},
	"POST /message/:message_id/revoke":    {oauth.ScopeDelete},
	"POST /message/:message_id/delete":    {oauth.ScopeDelete},

	"GET /chats":                        {oauth.ScopeRead},
	"GET /chat/:chat_jid/messages":      {oauth.ScopeRead},
	"POST /chat/:chat_jid/delete":       {oauth.ScopeDeleteChat},
	"POST /chat/:chat_jid/pin":          {oauth.ScopeManage},
	"POST /chat/:chat_jid/disappearing": {oauth.ScopeManage},
	"POST /chat/:chat_jid/archive":      {oauth.ScopeManage},
	"POST /chat/:chat_jid/read":         {oauth.ScopeManage},
	"POST /chat/:chat_jid/mute":         {oauth.ScopeManage},
	"POST /chat/:chat_jid/history":      {oauth.ScopeManage},
	"POST /chat/:chat_jid/label":        {oauth.ScopeManage},
	"GET /labels":                       {oauth.ScopeRead},
	"POST /labels":                      {oauth.ScopeManage},
	"PATCH /labels/:label_id":           {oauth.ScopeManage},
	"DELETE /labels/:label_id":          {oauth.ScopeDelete},

	"GET /user/info":                 {oauth.ScopeRead},
	"GET /user/avatar":               {oauth.ScopeRead},
	"GET /user/my/privacy":           {oauth.ScopeRead},
	"GET /user/my/groups":            {oauth.ScopeRead},
	"GET /user/my/newsletters":       {oauth.ScopeRead},
	"GET /user/my/contacts":          {oauth.ScopeRead},
	"GET /user/my/contacts/detailed": {oauth.ScopeRead},
	"GET /user/my/blocklist":         {oauth.ScopeRead},
	"GET /user/check":                {oauth.ScopeRead},
	"GET /user/lid":                  {oauth.ScopeRead},
	"GET /user/business-profile":     {oauth.ScopeRead},
	"POST /user/avatar":              {oauth.ScopeManage},
	"DELETE /user/avatar":            {oauth.ScopeManage},
	"POST /user/about":               {oauth.ScopeManage},
	"POST /user/pushname":            {oauth.ScopeManage},
	"POST /user/presence/subscribe":  {oauth.ScopeManage},
	"POST /user/my/privacy":          {oauth.ScopePrivacy},
	"POST /user/block":               {oauth.ScopePrivacy},
	"POST /user/unblock":             {oauth.ScopePrivacy},

	"GET /group/info-from-link":                {oauth.ScopeRead},
	"GET /group/info":                          {oauth.ScopeRead},
	"GET /group/participants":                  {oauth.ScopeRead},
	"GET /group/participants/export":           {oauth.ScopeRead},
	"GET /group/participant-requests":          {oauth.ScopeRead},
	"GET /group/invite-link":                   {oauth.ScopeManage}, // reset can regenerate the link
	"POST /group":                              {oauth.ScopeManage},
	"POST /group/join-with-link":               {oauth.ScopeManage},
	"POST /group/participants":                 {oauth.ScopeManage},
	"POST /group/participants/promote":         {oauth.ScopeManage},
	"POST /group/participants/demote":          {oauth.ScopeManage},
	"POST /group/participant-requests/approve": {oauth.ScopeManage},
	"POST /group/participant-requests/reject":  {oauth.ScopeManage},
	"POST /group/photo":                        {oauth.ScopeManage},
	"POST /group/name":                         {oauth.ScopeManage},
	"POST /group/locked":                       {oauth.ScopeManage},
	"POST /group/member-add-mode":              {oauth.ScopeManage},
	"POST /group/join-approval":                {oauth.ScopeManage},
	"POST /group/announce":                     {oauth.ScopeManage},
	"POST /group/topic":                        {oauth.ScopeManage},
	"POST /group/leave":                        {oauth.ScopeDelete},
	"POST /group/participants/remove":          {oauth.ScopeDelete},

	"GET /newsletter/info":                         {oauth.ScopeRead},
	"GET /newsletter/directory":                    {oauth.ScopeRead},
	"GET /newsletter/messages":                     {oauth.ScopeRead},
	"GET /newsletter/message-updates":              {oauth.ScopeRead},
	"GET /newsletter/live-updates":                 {oauth.ScopeRead},
	"GET /newsletter/messages/:server_id/download": {oauth.ScopeRead},
	"POST /newsletter/follow":                      {oauth.ScopeManage},
	"POST /newsletter/unfollow":                    {oauth.ScopeManage},
	"POST /newsletter/create":                      {oauth.ScopeManage},
	"POST /newsletter/mute":                        {oauth.ScopeManage},
	"POST /newsletter/unmute":                      {oauth.ScopeManage},
	"POST /newsletter/live-updates":                {oauth.ScopeManage},
	"DELETE /newsletter/live-updates":              {oauth.ScopeManage},
}

// ClassifiedRoutes lists the method and route templates for the buildApp coverage check.
func ClassifiedRoutes() []string {
	return slices.Collect(maps.Keys(routeScopes))
}

// AuthorizeRoute checks the endpoint Fiber will actually run. Route() here
// names the middleware, and matching a raw URL again can disagree with Fiber.
func AuthorizeRoute(c fiber.Ctx) error {
	if grant, ok := Grant(c.Context()); ok && !allowsRoute(grant, c.Endpoint(), config.AppBasePath) {
		return Forbidden(c)
	}
	return c.Next()
}

func allowsRoute(grant oauth.Grant, endpoint *fiber.Route, base string) bool {
	if endpoint == nil {
		return false
	}
	method, path := endpoint.Method, endpoint.Path
	if method == fiber.MethodHead {
		method = fiber.MethodGet
	}
	if prefix := strings.Trim(base, "/"); prefix != "" {
		var ok bool
		path, ok = strings.CutPrefix(path, "/"+prefix+"/")
		if !ok {
			return false
		}
		path = "/" + path
	}
	required := routeScopes[method+" "+path]
	if required == nil {
		return false
	}
	for _, scope := range required {
		if !grant.Allows(scope) {
			return false
		}
	}
	return true
}
