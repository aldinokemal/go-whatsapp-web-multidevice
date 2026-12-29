package oauth

import (
	"embed"
	"encoding/base64"
	"html/template"

	"github.com/gofiber/fiber/v3"
)

// The dashboard may be disabled or unavailable. Keep the OAuth form self-contained
// with the same logo and Latin variable fonts as gowa-ui's Connect screen.
//
//go:embed authorize/page.html authorize/OFL.txt authorize/*.woff2 authorize/gowa-logo.webp
var authorizeFiles embed.FS

var authorizeTemplate = template.Must(template.New("page.html").Funcs(template.FuncMap{
	"asset": func(name string) (string, error) {
		data, err := authorizeFiles.ReadFile("authorize/" + name)
		if err != nil {
			return "", err
		}
		return base64.StdEncoding.EncodeToString(data), nil
	},
}).ParseFS(authorizeFiles, "authorize/page.html", "authorize/OFL.txt"))

type scopeOption struct {
	Value       string
	Label       string
	Description string
	Checked     bool
}

var scopeLabels = map[string]struct{ title, description string }{
	ScopeRead:       {"Read messages", "View chats, contacts, groups, channels and schedules. Download media."},
	ScopeSend:       {"Send messages", "Schedule, edit and react to messages. Vote in polls."},
	ScopeManage:     {"Manage WhatsApp", "Update chats, groups, channels, your profile and schedules."},
	ScopePrivacy:    {"Change privacy", "Change any WhatsApp privacy setting, such as who can see your last seen, message or call you, or add you to groups."},
	ScopeDelete:     {"Delete messages", "Revoke messages, leave groups, remove group members and delete labels."},
	ScopeDeleteChat: {"Delete chats", "Remove entire chats from this account’s linked devices and erase their local history."},
	ScopeSession:    {"Control sessions", "Log in, log out and reconnect devices."},
}

type authorizePageData struct {
	ClientName          string
	RedirectTarget      string
	LocalRedirect       bool
	AuthorizePath       string
	ResponseType        string
	ClientID            string
	RedirectURI         string
	CodeChallenge       string
	CodeChallengeMethod string
	Resource            string
	Scope               string
	State               string
	ConsentToken        string
	Scopes              []scopeOption
	Devices             []string
	SelectedDevices     map[string]bool
	AllowAllDevices     bool
	AllDevices          bool
	Error               string
}

func (s *Server) renderAuthorize(c fiber.Ctx, status int, req authorizationRequest, client Client, pageError string) error {
	s.setNoStore(c)
	c.Set(fiber.HeaderContentSecurityPolicy, authorizationPageCSP(req.RedirectURI))
	c.Set(fiber.HeaderXFrameOptions, "DENY")
	c.Set(fiber.HeaderReferrerPolicy, "no-referrer")
	c.Type("html", "utf-8")
	c.Status(status)
	redirectTarget, localRedirect := redirectDisplay(req.RedirectURI)
	data := authorizePageData{
		ClientName:          client.Name,
		RedirectTarget:      redirectTarget,
		LocalRedirect:       localRedirect,
		AuthorizePath:       s.issuerEndpointPath("/oauth/authorize"),
		ResponseType:        req.ResponseType,
		ClientID:            req.ClientID,
		RedirectURI:         req.RedirectURI,
		CodeChallenge:       req.CodeChallenge,
		CodeChallengeMethod: req.CodeChallengeMethod,
		Resource:            req.Resource,
		Scope:               req.Scope,
		State:               req.State,
		ConsentToken:        req.ConsentToken,
		Error:               pageError,
	}
	// Device IDs appear only after a verified sign-in.
	if req.ConsentToken != "" {
		var err error
		data.Devices, data.AllowAllDevices, err = s.consentDevices(c.Context())
		if err != nil {
			return oauthError(c, fiber.StatusServiceUnavailable, "server_error", "could not verify device access")
		}
		data.Scopes = scopeOptions(req.Scope)
		if pageError != "" {
			// On a validation error, never restore permissions the user unchecked.
			args := c.Request().PostArgs()
			selected := func(key string) map[string]bool {
				values := make(map[string]bool)
				for _, raw := range args.PeekMulti(key) {
					values[string(raw)] = true
				}
				return values
			}
			scopes := selected("grant_scope")
			for i, option := range data.Scopes {
				data.Scopes[i].Checked = scopes[option.Value]
			}
			data.SelectedDevices = selected("grant_device")
			data.AllDevices = string(args.Peek("all_devices")) == "1"
		}
	}
	return authorizeTemplate.Execute(c, data)
}

// scopeOptions pre-selects the requested permissions, or all of them when the
// client asked for none we know (MCP clients default to scopes_supported).
// Privacy, delete and session control are never pre-selected: the user ticks them.
func scopeOptions(requested string) []scopeOption {
	asked := ParseScope(requested)
	options := make([]scopeOption, len(SupportedScopes))
	for i, scope := range SupportedScopes {
		risky := scope == ScopePrivacy || scope == ScopeDelete || scope == ScopeDeleteChat || scope == ScopeSession
		checked := !risky && (len(asked.Scopes) == 0 || asked.Allows(scope))
		label := scopeLabels[scope]
		options[i] = scopeOption{Value: scope, Label: label.title, Description: label.description, Checked: checked}
	}
	return options
}
