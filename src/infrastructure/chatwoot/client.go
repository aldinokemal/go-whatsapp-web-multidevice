package chatwoot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/mediastore"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/sirupsen/logrus"
)

type Client struct {
	BaseURL    string
	APIToken   string
	AccountID  int
	InboxID    int
	HTTPClient *http.Client

	// InboxIdentifier is the public inbox token used by the contact-facing
	// endpoints (e.g. update_last_seen). It is immutable for a given inbox, so
	// it is resolved once (at provisioning or on first use) and cached here to
	// avoid a full inbox-list GET on every read receipt.
	//
	// It may be assigned directly only before the client is shared between
	// goroutines. Read receipts are forwarded concurrently, so afterwards it
	// is read and written through resolveInboxIdentifier and
	// setInboxIdentifier, which serialise on inboxIdentifierLock.
	InboxIdentifier string
}

// inboxIdentifierKey names one inbox of one Chatwoot installation.
type inboxIdentifierKey struct {
	BaseURL   string
	AccountID int
	InboxID   int
}

// inboxIdentifierLocks holds one mutex per inbox (inboxIdentifierKey ->
// *sync.Mutex). The lock lives here rather than in Client so that Client
// stays an ordinary copyable struct; it is bounded by the number of inboxes.
var inboxIdentifierLocks sync.Map

func (c *Client) inboxIdentifierLock() *sync.Mutex {
	key := inboxIdentifierKey{BaseURL: c.BaseURL, AccountID: c.AccountID, InboxID: c.InboxID}
	lock, _ := inboxIdentifierLocks.LoadOrStore(key, &sync.Mutex{})
	return lock.(*sync.Mutex)
}

// setInboxIdentifier records an inbox identifier learned outside the lazy
// lookup (inbox provisioning).
func (c *Client) setInboxIdentifier(identifier string) {
	lock := c.inboxIdentifierLock()
	lock.Lock()
	defer lock.Unlock()
	c.InboxIdentifier = identifier
}

// resolveInboxIdentifier returns the inbox identifier, looking it up from the
// inbox list the first time. The lock is held across the lookup so concurrent
// first callers wait for one request instead of each sending their own; a
// failed lookup is not remembered, so the next caller tries again.
func (c *Client) resolveInboxIdentifier() (string, error) {
	lock := c.inboxIdentifierLock()
	lock.Lock()
	defer lock.Unlock()
	if c.InboxIdentifier != "" {
		return c.InboxIdentifier, nil
	}
	inboxes, err := c.ListInboxes()
	if err != nil {
		return "", err
	}
	for _, inbox := range inboxes {
		if inbox.ID == c.InboxID && inbox.InboxIdentifier != "" {
			c.InboxIdentifier = inbox.InboxIdentifier
			return c.InboxIdentifier, nil
		}
	}
	return "", fmt.Errorf("chatwoot inbox %d has no inbox_identifier", c.InboxID)
}

// apiTokenHeader carries the Chatwoot API access token. Chatwoot documents it
// as "api_access_token". Rails exposes a request header to the application as
// HTTP_<NAME> with hyphens turned into underscores, so "api-access-token"
// reaches Chatwoot as the same HTTP_API_ACCESS_TOKEN and is equivalent.
//
// The hyphenated spelling is used because some reverse proxies discard header
// names that contain an underscore. nginx does so by default:
// "underscores_in_headers" defaults to "off", which marks such a header as
// invalid, and "ignore_invalid_headers" defaults to "on", which drops it
// (https://nginx.org/en/docs/http/ngx_http_core_module.html#underscores_in_headers).
// Behind such a proxy every call would fail with a 401. Proxies that forward
// headers unchanged (Caddy, for example) work with either spelling.
const apiTokenHeader = "api-access-token"

// HTTPStatusError is returned by every Client method that hits Chatwoot's
// REST API when the response status is outside 2xx. It carries the HTTP
// status code so callers (notably retrySyncOp in sync.go) can decide
// whether to retry: 429 and 5xx are transient, 4xx is not.
type HTTPStatusError struct {
	StatusCode int
	Op         string
	Body       string
}

func (e *HTTPStatusError) Error() string {
	if e.Body == "" {
		return fmt.Sprintf("chatwoot %s: status %d", e.Op, e.StatusCode)
	}
	return fmt.Sprintf("chatwoot %s: status %d body %s", e.Op, e.StatusCode, e.Body)
}

// Retryable reports whether an error represents a transient failure that
// is worth retrying. Network/IO errors that reach callers without a status
// code (e.g. connection refused, timeout) are always retryable; HTTP
// responses are retryable only for 429 and 5xx.
func Retryable(err error) bool {
	if err == nil {
		return false
	}
	// A nil registry is a wiring/startup condition, not transient: surface it
	// loudly rather than enqueuing retries that would only fail the same way.
	if errors.Is(err, ErrClientRegistryUnavailable) {
		return false
	}
	var httpErr *HTTPStatusError
	if errors.As(err, &httpErr) {
		return httpErr.StatusCode == http.StatusTooManyRequests || httpErr.StatusCode >= 500
	}
	// Non-HTTP error: network, timeout, json encode, etc. — retry.
	return true
}

var (
	defaultClient     *Client
	defaultClientOnce sync.Once

	// sentMessageIDs tracks Chatwoot message IDs created by our API to prevent
	// echo loops: WhatsApp msg → synced to Chatwoot → Chatwoot webhook fires →
	// would re-send to WhatsApp without this guard.
	sentMessageIDs    sync.Map
	sentMessageIDsTTL = 5 * time.Minute
)

// GetDefaultClient returns a shared Chatwoot client instance.
// Uses lazy initialization with sync.Once for thread safety.
func GetDefaultClient() *Client {
	defaultClientOnce.Do(func() {
		defaultClient = NewClient()
	})
	return defaultClient
}

// ConfigID identifies the server/account/inbox binding. Different servers
// can issue identical account and message IDs. Zero denotes the env server.
type echoKey struct {
	ConfigID  int64
	AccountID int
	MessageID int
}

func MarkMessageAsSent(configID int64, accountID, messageID int) {
	if messageID == 0 {
		return
	}
	sentMessageIDs.Store(echoKey{configID, accountID, messageID}, time.Now())
}

func IsMessageSentByUs(configID int64, accountID, messageID int) bool {
	if messageID == 0 {
		return false
	}
	key := echoKey{configID, accountID, messageID}
	val, ok := sentMessageIDs.Load(key)
	if !ok {
		return false
	}
	storedAt := val.(time.Time)
	if time.Since(storedAt) > sentMessageIDsTTL {
		sentMessageIDs.Delete(key)
		return false
	}
	// Don't delete on check — Chatwoot may fire multiple webhook events
	// (e.g. message_created + conversation_updated) for the same message.
	// Entries are cleaned up by the background sweeper after TTL expires.
	return true
}

func init() {
	go func() {
		ticker := time.NewTicker(sentMessageIDsTTL)
		defer ticker.Stop()
		for range ticker.C {
			sentMessageIDs.Range(func(key, value any) bool {
				if time.Since(value.(time.Time)) > sentMessageIDsTTL {
					sentMessageIDs.Delete(key)
				}
				return true
			})
		}
	}()
}

// NewClient builds the Chatwoot client from the global CHATWOOT_* env config.
// It is used for the legacy/env "single config" mode (no per-device config rows).
// The env client is operator-trusted and may legitimately point at an internal
// Chatwoot (e.g. the same Docker network), so it is NOT SSRF-guarded or held to
// the per-device allowlist. Its redirects still drop the API token when they
// leave the configured origin.
func NewClient() *Client {
	return newChatwootClient(config.ChatwootURL, config.ChatwootAPIToken, config.ChatwootAccountID, config.ChatwootInboxID, false)
}

// NewClientFromConfig builds a Chatwoot client for a specific (per-device)
// destination from an operator-supplied config. The base URL is canonicalized
// (a stored, already-validated URL falls back to a trimmed value on error).
// The HTTP client is SSRF-guarded at connect time. When CHATWOOT_ALLOWED_HOSTS
// is set, the stored host is checked against that list again here — an operator
// can tighten the list after the row was saved — and every redirect is checked
// the same way. An allowlisted host may be private; that is the operator's
// explicit approval. An empty allowlist keeps the previous rule: public hosts
// are allowed and private addresses are refused, so a self-hosted Chatwoot is
// not suddenly blocked unless it was already blocked. A disallowed stored
// destination returns nil so the registry treats it as unavailable.
func NewClientFromConfig(baseURL, apiToken string, accountID, inboxID int) *Client {
	if !perDeviceChatwootURLAllowed(baseURL) {
		return nil
	}
	return newChatwootClient(baseURL, apiToken, accountID, inboxID, true)
}

// perDeviceChatwootURLAllowed reports whether baseURL may be used as a
// per-device Chatwoot destination under the current allowlist. An empty
// allowlist does not reject here; connect-time filtering still applies.
func perDeviceChatwootURLAllowed(baseURL string) bool {
	if len(config.ChatwootAllowedHosts) == 0 {
		return true
	}
	canonical, err := CanonicalizeChatwootURL(baseURL)
	if err != nil {
		return false
	}
	u, err := url.Parse(canonical)
	if err != nil || u.Hostname() == "" {
		return false
	}
	return chatwootHostAllowlisted(u.Hostname())
}

const defaultHTTPTimeout = 30 * time.Second

func newChatwootClient(baseURL, apiToken string, accountID, inboxID int, ssrfGuard bool) *Client {
	canonical, err := CanonicalizeChatwootURL(baseURL)
	if err != nil {
		canonical = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	}
	httpClient := &http.Client{Timeout: defaultHTTPTimeout}
	if ssrfGuard {
		httpClient.Transport = cappedBodyTransport{ssrfGuardedTransport()}
		httpClient.CheckRedirect = chatwootCheckRedirect
	} else {
		httpClient.CheckRedirect = chatwootTokenRedirect
	}
	return &Client{
		BaseURL:    canonical,
		APIToken:   strings.TrimSpace(apiToken),
		AccountID:  accountID,
		InboxID:    inboxID,
		HTTPClient: httpClient,
	}
}

// maxChatwootErrorBody is the most of an auto-decompressed Chatwoot error
// response that is kept. One extra byte is read so a larger body is rejected
// instead of being copied into the error string.
const maxChatwootErrorBody = 64 << 10

// maxChatwootResponseBody bounds every per-device response body after
// automatic decompression; a read past it fails with *http.MaxBytesError. It
// is generous for any Chatwoot API reply and keeps a small compressed body
// from an operator-supplied URL from expanding without limit in memory.
const maxChatwootResponseBody = 16 << 20

// cappedBodyTransport applies maxChatwootResponseBody to every response.
type cappedBodyTransport struct{ http.RoundTripper }

func (t cappedBodyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.RoundTripper.RoundTrip(req)
	if err == nil {
		resp.Body = http.MaxBytesReader(nil, resp.Body, maxChatwootResponseBody)
	}
	return resp, err
}

// ssrfGuardedTransport returns an HTTP transport that refuses connections the
// operator has not approved.
//
// With an empty allowlist it rejects, at connect time, any loopback / private /
// link-local / metadata address. Checking post-resolution (via Dialer.Control)
// closes the DNS rebinding window left open by validating the URL's host once
// up front. Behind HTTP(S)_PROXY the dialed address is the proxy, so Proxy
// also refuses a request, redirects included, whose host is such an address
// written as a literal IP. A host name that resolves to one is not caught
// there: the proxy resolves it.
//
// With a non-empty allowlist the request's host must be on that list. Proxy
// checks it for every request, redirects included, before a connection is
// chosen; the dialed address is not checked because behind HTTP(S)_PROXY it
// is the proxy. An allowlisted host is dialed even when it is private — that
// host is the operator's explicit self-host exception.
func ssrfGuardedTransport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = func(req *http.Request) (*url.URL, error) {
		if len(config.ChatwootAllowedHosts) > 0 && !chatwootHostAllowlisted(req.URL.Hostname()) {
			return nil, fmt.Errorf("chatwoot: host %q is not in the allowed hosts list", req.URL.Hostname())
		}
		if ip := net.ParseIP(req.URL.Hostname()); len(config.ChatwootAllowedHosts) == 0 && ip != nil && isDisallowedSSRFIP(ip) {
			return nil, fmt.Errorf("chatwoot: blocked request to disallowed address %s", req.URL.Hostname())
		}
		return http.ProxyFromEnvironment(req)
	}
	baseDialer := &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	t.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if len(config.ChatwootAllowedHosts) > 0 {
			return baseDialer.DialContext(ctx, network, address)
		}
		guarded := *baseDialer
		guarded.Control = func(_, resolved string, _ syscall.RawConn) error {
			ipHost, _, splitErr := net.SplitHostPort(resolved)
			if splitErr != nil {
				ipHost = resolved
			}
			if ip := net.ParseIP(ipHost); ip != nil && isDisallowedSSRFIP(ip) {
				return fmt.Errorf("chatwoot: blocked connection to disallowed address %s", resolved)
			}
			return nil
		}
		return guarded.DialContext(ctx, network, address)
	}
	return t
}

// chatwootCheckRedirect applies the host allowlist to every redirect. An empty
// allowlist keeps the default follow-redirects behavior (the connect-time
// guard still blocks private addresses). Like chatwootTokenRedirect, it drops
// the Chatwoot API token on a redirect that leaves the original origin, with
// or without an allowlist.
func chatwootCheckRedirect(req *http.Request, via []*http.Request) error {
	if err := chatwootTokenRedirect(req, via); err != nil {
		return err
	}
	if len(config.ChatwootAllowedHosts) == 0 {
		return nil
	}
	if !chatwootHostAllowlisted(req.URL.Hostname()) {
		return fmt.Errorf("chatwoot: redirect host %q is not in the allowed hosts list", req.URL.Hostname())
	}
	return nil
}

// chatwootTokenRedirect is the redirect policy every Chatwoot client uses. It
// caps the chain at 10 hops and removes the API token when the redirect target
// is not the same origin (scheme, host and effective port) as the original
// request. Go's client copies custom headers such as api-access-token to every
// redirected request, so without this a 302 would hand the token to whichever
// origin it names.
func chatwootTokenRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("chatwoot: stopped after 10 redirects")
	}
	if len(via) > 0 && !sameChatwootOrigin(via[0].URL, req.URL) {
		req.Header.Del(apiTokenHeader)
	}
	return nil
}

// sameChatwootOrigin compares scheme, host name and effective port, so
// https://host and https://host:443 match while https://host:8443 does not.
func sameChatwootOrigin(a, b *url.URL) bool {
	return strings.EqualFold(a.Scheme, b.Scheme) &&
		strings.EqualFold(a.Hostname(), b.Hostname()) &&
		effectivePort(a) == effectivePort(b)
}

func effectivePort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return "443"
	case "http":
		return "80"
	}
	return ""
}

func readChatwootErrorBody(r io.Reader) string {
	buf, err := io.ReadAll(io.LimitReader(r, maxChatwootErrorBody+1))
	if err != nil || len(buf) == 0 {
		return ""
	}
	if len(buf) > maxChatwootErrorBody {
		return fmt.Sprintf("response body exceeds %d bytes", maxChatwootErrorBody)
	}
	return string(buf)
}

func (c *Client) IsConfigured() bool {
	return c != nil && c.BaseURL != "" && c.APIToken != "" && c.AccountID != 0 && c.InboxID != 0
}

func (c *Client) FindContactByIdentifier(identifier string, isGroup bool) (*Contact, error) {
	endpoint := fmt.Sprintf("%s/api/v1/accounts/%d/contacts/search", c.BaseURL, c.AccountID)
	logrus.Debugf("Chatwoot: Finding contact by identifier endpoint=%s identifier=%s isGroup=%v", endpoint, identifier, isGroup)
	req, err := http.NewRequest("GET", endpoint, nil)
	if err != nil {
		return nil, err
	}

	searchTerm := identifier
	isIdentifierBased := isGroup || strings.HasSuffix(identifier, "@lid")
	if !isIdentifierBased {
		searchTerm = utils.NormalizePhoneE164(identifier)
	}

	q := req.URL.Query()
	q.Add("q", searchTerm)
	req.URL.RawQuery = q.Encode()
	req.Header.Set(apiTokenHeader, c.APIToken)

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, &HTTPStatusError{StatusCode: resp.StatusCode, Op: "search contact", Body: readChatwootErrorBody(resp.Body)}
	}

	var result struct {
		Payload []Contact `json:"payload"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, err
	}

	// For groups, match by Identifier field or custom attribute gowa_whatsapp_jid
	// For private chats, match by phone number
	for _, contact := range result.Payload {
		if isIdentifierBased {
			if contact.Identifier == identifier {
				return &contact, nil
			}
			if jid, ok := contact.CustomAttributes["gowa_whatsapp_jid"].(string); ok && jid == identifier {
				return &contact, nil
			}
		} else {
			if contact.PhoneNumber == searchTerm {
				return &contact, nil
			}
		}
	}

	return nil, nil
}

func (c *Client) CreateContact(name, identifier string, isGroup bool) (*Contact, error) {
	endpoint := fmt.Sprintf("%s/api/v1/accounts/%d/contacts", c.BaseURL, c.AccountID)

	// For groups, use Identifier field
	// For private chats, use E.164 phone format
	// For @lid JIDs (non-phone WhatsApp IDs), use Identifier field
	var phoneNumber, contactIdentifier string
	if isGroup || strings.HasSuffix(identifier, "@lid") {
		contactIdentifier = identifier
	} else {
		phoneNumber = utils.NormalizePhoneE164(identifier)
	}

	payload := CreateContactRequest{
		InboxID:     c.InboxID,
		Name:        name,
		PhoneNumber: phoneNumber,
		Identifier:  contactIdentifier,
		CustomAttributes: map[string]any{
			"gowa_whatsapp_jid": identifier,
		},
	}

	jsonPayload, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal contact payload: %w", err)
	}
	logrus.Debugf("Chatwoot CreateContact: Sending payload: %s", string(jsonPayload))
	req, err := http.NewRequest("POST", endpoint, bytes.NewBuffer(jsonPayload))
	if err != nil {
		return nil, err
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(apiTokenHeader, c.APIToken)

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)
	logrus.Debugf("Chatwoot CreateContact: Response status=%d body=%s", resp.StatusCode, string(bodyBytes))

	// Chatwoot returns 200 OK for contacts
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return nil, &HTTPStatusError{StatusCode: resp.StatusCode, Op: "create contact", Body: string(bodyBytes)}
	}

	// Chatwoot API returns: {"payload": {"contact": {...}, "contact_inbox": {...}}}
	var nestedResult struct {
		Payload struct {
			Contact Contact `json:"contact"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(bodyBytes, &nestedResult); err == nil && nestedResult.Payload.Contact.ID != 0 {
		return &nestedResult.Payload.Contact, nil
	}

	// Fallback: some Chatwoot versions return {"payload": Contact{...}} directly
	var flatResult struct {
		Payload Contact `json:"payload"`
	}
	if err := json.Unmarshal(bodyBytes, &flatResult); err == nil && flatResult.Payload.ID != 0 {
		return &flatResult.Payload, nil
	}

	// Last resort: try direct decode (contact at root level)
	var contact Contact
	if err := json.Unmarshal(bodyBytes, &contact); err == nil && contact.ID != 0 {
		return &contact, nil
	}

	return nil, fmt.Errorf("failed to decode contact response (no valid ID found): %s", string(bodyBytes))
}

func (c *Client) FindOrCreateContact(name, identifier string, isGroup bool) (*Contact, error) {
	contact, err := c.FindContactByIdentifier(identifier, isGroup)
	if err != nil {
		return nil, err
	}
	return c.ReuseOrCreateContact(name, identifier, isGroup, contact)
}

// ReuseOrCreateContact finishes contact resolution after an exact lookup.
func (c *Client) ReuseOrCreateContact(name, identifier string, isGroup bool, contact *Contact) (*Contact, error) {
	if contact != nil {
		// Preserve manually edited 1:1 contact names; group subjects are
		// expected to keep following WhatsApp-side name changes. Blank 1:1
		// names still get the initial fallback for readability.
		shouldUpdateName := name != "" && contact.Name != name && (isGroup || strings.TrimSpace(contact.Name) == "")
		if shouldUpdateName {
			logrus.Infof("Chatwoot: Updating contact name from '%s' to '%s'", contact.Name, name)
			if err := c.UpdateContactName(contact.ID, name); err != nil {
				logrus.Warnf("Chatwoot: Failed to update contact name: %v", err)
				// Continue anyway, the old name is still usable
			}
			contact.Name = name
		}
		return contact, nil
	}

	created, err := c.CreateContact(name, identifier, isGroup)
	if err != nil {
		// A concurrent creator (another process, the direct-DB importer, or a
		// Chatwoot agent) can win the race between our find and create, leaving
		// Chatwoot to reject the duplicate phone/identifier with 422. Re-find
		// once and reuse the now-existing contact instead of dropping the
		// message; fall through to the original error if it still can't be found.
		var httpErr *HTTPStatusError
		if errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusUnprocessableEntity {
			if found, ferr := c.FindContactByIdentifier(identifier, isGroup); ferr == nil && found != nil {
				return found, nil
			}
		}
		return nil, err
	}
	return created, nil
}

// UpdateContactName updates the name of an existing contact
func (c *Client) UpdateContactName(contactID int, name string) error {
	endpoint := fmt.Sprintf("%s/api/v1/accounts/%d/contacts/%d", c.BaseURL, c.AccountID, contactID)

	payload := map[string]any{
		"name": name,
	}

	jsonPayload, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to marshal update payload: %w", err)
	}
	req, err := http.NewRequest("PUT", endpoint, bytes.NewBuffer(jsonPayload))
	if err != nil {
		return err
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(apiTokenHeader, c.APIToken)

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		body, _ := io.ReadAll(resp.Body)
		return &HTTPStatusError{StatusCode: resp.StatusCode, Op: "update contact", Body: string(body)}
	}

	return nil
}

// ContactForConversation resolves the contact behind a delivered link. A
// deleted conversation or one moved to another inbox no longer proves a route.
func (c *Client) ContactForConversation(id int) (*Contact, error) {
	endpoint := fmt.Sprintf("%s/api/v1/accounts/%d/conversations/%d", c.BaseURL, c.AccountID, id)
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set(apiTokenHeader, c.APIToken)
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, &HTTPStatusError{StatusCode: resp.StatusCode, Op: "get linked conversation", Body: string(body)}
	}
	var conversation ConversationWebhook
	if err := json.NewDecoder(resp.Body).Decode(&conversation); err != nil {
		return nil, err
	}
	if conversation.ID != id || conversation.InboxID != c.InboxID || conversation.Meta.Sender.ID <= 0 {
		return nil, nil
	}
	return &conversation.Meta.Sender, nil
}

type conversationListItem struct {
	ID      int    `json:"id"`
	InboxID int    `json:"inbox_id"`
	Status  string `json:"status"`
}

// listContactConversations fetches all conversations for a contact via the
// contact-specific endpoint. Used by FindOrCreateConversation to pick an open
// conversation or the latest one for reopen.
func (c *Client) listContactConversations(contactID int) ([]conversationListItem, error) {
	endpoint := fmt.Sprintf("%s/api/v1/accounts/%d/contacts/%d/conversations", c.BaseURL, c.AccountID, contactID)
	req, err := http.NewRequest("GET", endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set(apiTokenHeader, c.APIToken)

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, &HTTPStatusError{StatusCode: resp.StatusCode, Op: "list contact conversations", Body: string(body)}
	}

	var result struct {
		Payload []conversationListItem `json:"payload"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, err
	}
	return result.Payload, nil
}

// selectOpenConversation returns the first open (non-resolved) conversation in
// this client's inbox, or nil when none is open.
func selectOpenConversation(items []conversationListItem, inboxID, contactID int) *Conversation {
	for _, conv := range items {
		if conv.InboxID == inboxID && conv.Status != "resolved" {
			return &Conversation{ID: conv.ID, ContactID: contactID, InboxID: conv.InboxID, Status: conv.Status}
		}
	}
	return nil
}

// selectLatestConversation returns the most recent conversation (highest id) in
// this client's inbox regardless of status, or nil when the contact has none.
func selectLatestConversation(items []conversationListItem, inboxID, contactID int) *Conversation {
	var latest *Conversation
	for _, conv := range items {
		if conv.InboxID != inboxID {
			continue
		}
		if latest == nil || conv.ID > latest.ID {
			latest = &Conversation{ID: conv.ID, ContactID: contactID, InboxID: conv.InboxID, Status: conv.Status}
		}
	}
	return latest
}

// ToggleConversationStatus sets a conversation's status (open/resolved/pending)
// via POST /conversations/{id}/toggle_status.
func (c *Client) ToggleConversationStatus(conversationID int, status string) error {
	endpoint := fmt.Sprintf("%s/api/v1/accounts/%d/conversations/%d/toggle_status", c.BaseURL, c.AccountID, conversationID)
	jsonPayload, err := json.Marshal(map[string]string{"status": status})
	if err != nil {
		return fmt.Errorf("failed to marshal toggle status payload: %w", err)
	}
	req, err := http.NewRequest("POST", endpoint, bytes.NewBuffer(jsonPayload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(apiTokenHeader, c.APIToken)

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return &HTTPStatusError{StatusCode: resp.StatusCode, Op: "toggle conversation status", Body: string(body)}
	}
	return nil
}

// conversationStatusForNew returns the status a newly created or reopened
// conversation should land in: "pending" routes it to the unassigned queue
// when ChatwootConversationPending is set, otherwise "open" puts it in the
// agent's active queue.
func conversationStatusForNew() string {
	if config.ChatwootConversationPending {
		return "pending"
	}
	return "open"
}

// CreateConversation opens a new conversation for the contact. sourceID is the
// WhatsApp chat JID; it is sent so Chatwoot keys the conversation's
// contact_inbox by that JID (API-channel inboxes accept any source_id),
// matching the direct-DB importer. That alignment is what lets the contact
// public endpoints (e.g. update_last_seen) resolve the conversation later. An
// empty sourceID is omitted, leaving Chatwoot to generate one.
func (c *Client) CreateConversation(contactID int, sourceID string) (*Conversation, error) {
	endpoint := fmt.Sprintf("%s/api/v1/accounts/%d/conversations", c.BaseURL, c.AccountID)

	payload := CreateConversationRequest{
		InboxID:   c.InboxID,
		ContactID: contactID,
		Status:    conversationStatusForNew(),
		SourceID:  sourceID,
	}

	jsonPayload, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal conversation payload: %w", err)
	}
	req, err := http.NewRequest("POST", endpoint, bytes.NewBuffer(jsonPayload))
	if err != nil {
		return nil, err
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(apiTokenHeader, c.APIToken)

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, &HTTPStatusError{StatusCode: resp.StatusCode, Op: "create conversation", Body: string(body)}
	}

	bodyBytes, _ := io.ReadAll(resp.Body)
	logrus.Debugf("Chatwoot CreateConversation: Response body=%s", string(bodyBytes))

	var result struct {
		Payload Conversation `json:"payload"`
	}
	if err := json.Unmarshal(bodyBytes, &result); err == nil && result.Payload.ID != 0 {
		return &result.Payload, nil
	}

	var conversation Conversation
	if err := json.Unmarshal(bodyBytes, &conversation); err == nil && conversation.ID != 0 {
		return &conversation, nil
	}

	return nil, fmt.Errorf("failed to decode conversation response (no valid ID found): %s", string(bodyBytes))
}

// FindOrCreateConversation resolves the conversation an inbound message should
// land in. sourceID is the WhatsApp chat JID, forwarded to CreateConversation
// when a fresh thread is opened. The contact's conversation list is fetched
// once and scanned in-process for both the open-conversation and reopen cases.
// A conversation is created only when that list was read; when it cannot be
// read the error is returned and nothing is created.
func (c *Client) FindOrCreateConversation(contactID int, sourceID string) (*Conversation, error) {
	items, err := c.listContactConversations(contactID)
	if err != nil {
		var statusErr *HTTPStatusError
		if !errors.As(err, &statusErr) || statusErr.StatusCode != http.StatusNotFound {
			// Not knowing the contact's conversations is not the same as the
			// contact having none. Creating one now would open a second thread
			// next to the customer's open conversation, and every later
			// message would follow it there. The error is returned instead: a
			// transient one (network, 429, 5xx) is retried by the caller.
			return nil, fmt.Errorf("failed to list the conversations of contact %d: %w", contactID, err)
		}
		// 404: Chatwoot does not know the contact. Creating the conversation
		// below fails the same way and reports it.
		logrus.Errorf("Error finding conversation: %v", err)
	}

	if conv := selectOpenConversation(items, c.InboxID, contactID); conv != nil {
		return conv, nil
	}

	// No active conversation. When reopen is enabled, prefer reopening the
	// contact's most recent (resolved) conversation over spawning a new thread,
	// so a returning customer continues their existing conversation — matching
	// the direct-DB importer, which always reuses the latest conversation row.
	if config.ChatwootReopenConversation {
		if latest := selectLatestConversation(items, c.InboxID, contactID); latest != nil {
			if latest.Status == "resolved" {
				target := conversationStatusForNew()
				if terr := c.ToggleConversationStatus(latest.ID, target); terr != nil {
					logrus.Warnf("Chatwoot: failed to reopen conversation %d: %v", latest.ID, terr)
				} else {
					latest.Status = target
				}
			}
			return latest, nil
		}
	}

	return c.CreateConversation(contactID, sourceID)
}

// ListInboxes returns every inbox in the account. Auto-provisioning uses it to
// reuse an existing inbox of the configured name instead of creating a
// duplicate on each restart.
func (c *Client) ListInboxes() ([]Inbox, error) {
	endpoint := fmt.Sprintf("%s/api/v1/accounts/%d/inboxes", c.BaseURL, c.AccountID)
	req, err := http.NewRequest("GET", endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set(apiTokenHeader, c.APIToken)

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, &HTTPStatusError{StatusCode: resp.StatusCode, Op: "list inboxes"}
	}

	var result struct {
		Payload []Inbox `json:"payload"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, err
	}
	return result.Payload, nil
}

// CreateInbox provisions a new API-channel inbox with the given name and
// optional webhook URL, returning the created inbox.
func (c *Client) CreateInbox(name, webhookURL string) (*Inbox, error) {
	endpoint := fmt.Sprintf("%s/api/v1/accounts/%d/inboxes", c.BaseURL, c.AccountID)
	payload := CreateInboxRequest{
		Name: name,
		Channel: CreateInboxChannel{
			Type:       "api",
			WebhookURL: webhookURL,
		},
	}
	jsonPayload, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal inbox payload: %w", err)
	}
	req, err := http.NewRequest("POST", endpoint, bytes.NewBuffer(jsonPayload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(apiTokenHeader, c.APIToken)

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	// Provisioning errors are logged at startup. The inbox response can
	// contain channel credentials and the full webhook URL.
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return nil, &HTTPStatusError{StatusCode: resp.StatusCode, Op: "create inbox"}
	}
	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	// Chatwoot returns the inbox at the JSON root for this endpoint; tolerate a
	// {"payload":{...}} wrapper too for forward-compatibility.
	var inbox Inbox
	if err := json.Unmarshal(bodyBytes, &inbox); err == nil && inbox.ID != 0 {
		return &inbox, nil
	}
	var wrapped struct {
		Payload Inbox `json:"payload"`
	}
	if err := json.Unmarshal(bodyBytes, &wrapped); err == nil && wrapped.Payload.ID != 0 {
		return &wrapped.Payload, nil
	}
	return nil, errors.New("failed to decode inbox response (no valid ID found)")
}

// MessageOptions carries optional fields for CreateMessage. SourceID stamps
// the Chatwoot message with the WhatsApp "WAID:<id>" identifier - the same
// convention the direct-DB importer uses - which both strengthens echo dedup
// and gives later replies a stable thread anchor. ContentAttributes carries
// reply metadata such as in_reply_to_external_id. Private creates a Chatwoot
// private note, used for agent-visible send failures. All fields are optional;
// the zero value reproduces the previous behavior exactly.
type MessageOptions struct {
	SourceID          string
	ContentAttributes map[string]any
	Private           bool
}

// MessageAttachment pairs a stored file to upload with the display filename
// Chatwoot should show for it. FileName is optional; when empty, the
// Path's basename is used instead (see createMessageWithAttachments).
type MessageAttachment struct {
	Path             string
	FileName         string
	PreserveFileName bool // REST uploads keep their supplied display name even if staging added a suffix.
}

func (c *Client) CreateMessage(conversationID int, content string, messageType string, attachments []MessageAttachment, opt MessageOptions) (int, error) {
	return c.createMessage(context.Background(), conversationID, content, messageType, attachments, opt)
}

func (c *Client) createMessage(ctx context.Context, conversationID int, content string, messageType string, attachments []MessageAttachment, opt MessageOptions) (int, error) {
	endpoint := fmt.Sprintf("%s/api/v1/accounts/%d/conversations/%d/messages", c.BaseURL, c.AccountID, conversationID)

	if len(attachments) > 0 {
		return c.createMessageWithAttachments(ctx, endpoint, content, messageType, attachments, opt)
	}

	payload := CreateMessageRequest{
		Content:           content,
		MessageType:       messageType,
		Private:           opt.Private,
		SourceID:          opt.SourceID,
		ContentAttributes: opt.ContentAttributes,
	}

	jsonPayload, err := json.Marshal(payload)
	if err != nil {
		return 0, fmt.Errorf("failed to marshal message payload: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewBuffer(jsonPayload))
	if err != nil {
		return 0, err
	}

	req.Header.Set("Content-Type", "application/json")
	return c.postMessage(req, "create message")
}

func (c *Client) postMessage(req *http.Request, op string) (int, error) {
	req.Header.Set(apiTokenHeader, c.APIToken)

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return 0, &HTTPStatusError{StatusCode: resp.StatusCode, Op: op, Body: readChatwootErrorBody(resp.Body)}
	}

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, err
	}
	var result Message
	if err := json.Unmarshal(bodyBytes, &result); err == nil && result.ID != 0 {
		return result.ID, nil
	}

	return 0, nil
}

func (c *Client) DeleteMessage(conversationID, messageID int) error {
	endpoint := fmt.Sprintf("%s/api/v1/accounts/%d/conversations/%d/messages/%d", c.BaseURL, c.AccountID, conversationID, messageID)
	req, err := http.NewRequest(http.MethodDelete, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set(apiTokenHeader, c.APIToken)

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		body, _ := io.ReadAll(resp.Body)
		return &HTTPStatusError{StatusCode: resp.StatusCode, Op: "delete message", Body: string(body)}
	}
	return nil
}

// UpdateMessageStatus sets a message's delivery status (sent, delivered, read
// or failed). Chatwoot ignores a transition to a lower status, so receipts
// arriving out of order cannot move a read message back to delivered.
func (c *Client) UpdateMessageStatus(conversationID, messageID int, status string) error {
	endpoint := fmt.Sprintf("%s/api/v1/accounts/%d/conversations/%d/messages/%d", c.BaseURL, c.AccountID, conversationID, messageID)
	body, err := json.Marshal(map[string]string{"status": status})
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPatch, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set(apiTokenHeader, c.APIToken)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		respBody, _ := io.ReadAll(resp.Body)
		return &HTTPStatusError{StatusCode: resp.StatusCode, Op: "update message status", Body: string(respBody)}
	}
	return nil
}

func (c *Client) UpdateLastSeen(conversationID int, contactInboxSourceID string) error {
	// inbox_identifier is immutable, so resolve it once and reuse the cached
	// value — read sync fires this per receipt and a full inbox-list GET each
	// time is pure overhead.
	inboxIdentifier, err := c.resolveInboxIdentifier()
	if err != nil {
		return err
	}

	endpoint := fmt.Sprintf(
		"%s/public/api/v1/inboxes/%s/contacts/%s/conversations/%d/update_last_seen",
		c.BaseURL,
		escapeChatwootPathSegment(inboxIdentifier),
		escapeChatwootPathSegment(contactInboxSourceID),
		conversationID,
	)
	req, err := http.NewRequest(http.MethodPost, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set(apiTokenHeader, c.APIToken)

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		body, _ := io.ReadAll(resp.Body)
		return &HTTPStatusError{StatusCode: resp.StatusCode, Op: "update last seen", Body: string(body)}
	}
	return nil
}

// contentDispositionEscaper mirrors the quoting mime/multipart.Writer applies
// internally to filenames passed to CreateFormFile - since this file builds
// the Content-Disposition header manually (to also set a custom Content-Type),
// the same escaping has to be done by hand.
var contentDispositionEscaper = strings.NewReplacer("\\", "\\\\", `"`, `\"`, "\r", "", "\n", "")

// stripFilenameControls removes control characters that break multipart headers
// and bidi controls that can disguise the displayed extension.
func stripFilenameControls(fileName string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, fileName)
}

// mimeTypeForExt returns the MIME type for a file extension, falling back to a
// built-in table for types absent from Go's built-in mime database. This is
// necessary on minimal Alpine images where /etc/mime.types is not installed:
// without it, mime.TypeByExtension returns "" for audio/video extensions such
// as .ogg and .mp4, causing Chatwoot to classify the attachment as a generic
// file (download link) instead of audio/video (inline player).
func mimeTypeForExt(ext string) string {
	if t := mime.TypeByExtension(ext); t != "" {
		return t
	}
	return fallbackMimeType(ext)
}

// fallbackMimeType is the table mimeTypeForExt uses when the host has no MIME
// database entry for ext.
func fallbackMimeType(ext string) string {
	switch strings.ToLower(ext) {
	case ".ogg", ".oga", ".opus":
		return "audio/ogg"
	case ".mp3":
		return "audio/mpeg"
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".m4a":
		return "audio/mp4"
	case ".aac":
		return "audio/aac"
	case ".amr":
		return "audio/amr"
	case ".awb":
		return "audio/amr-wb"
	default:
		return "application/octet-stream"
	}
}

// escapeChatwootPathSegment percent-encodes a value for use as a single path
// segment of Chatwoot's public API.
//
// url.PathEscape is not sufficient here. Per RFC 3986 both "@" and "." are legal
// in a path segment, so PathEscape leaves them untouched -- but Chatwoot's Rails
// router does not match them raw in this position: a trailing ".net" is read as a
// format suffix, and the segment fails to resolve. The contact identifier is a
// WhatsApp JID (e.g. "5511999999999@s.whatsapp.net"), so it hits both cases and
// every call 404s with an HTML error page rather than a JSON error, which makes
// the failure easy to misread as a routing or proxy problem.
//
// Verified against Chatwoot: only the fully-escaped form resolves.
//
//	.../contacts/5511999999999@s.whatsapp.net        -> 404
//	.../contacts/5511999999999@s.whatsapp%2Enet      -> 404
//	.../contacts/5511999999999%40s%2Ewhatsapp%2Enet  -> 200
//
// PathEscape runs first so that "%" is encoded before the additional characters
// are substituted, which keeps the result from being double-encoded.
func escapeChatwootPathSegment(s string) string {
	s = url.PathEscape(s)
	s = strings.ReplaceAll(s, "@", "%40")
	s = strings.ReplaceAll(s, ".", "%2E")
	return s
}

func (c *Client) createMessageWithAttachments(ctx context.Context, endpoint, content, messageType string, attachments []MessageAttachment, opt MessageOptions) (int, error) {
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)

	if err := writer.WriteField("content", content); err != nil {
		return 0, fmt.Errorf("write content field: %w", err)
	}
	if err := writer.WriteField("message_type", messageType); err != nil {
		return 0, fmt.Errorf("write message_type field: %w", err)
	}
	if opt.Private {
		if err := writer.WriteField("private", "true"); err != nil {
			return 0, fmt.Errorf("write private field: %w", err)
		}
	} else {
		if err := writer.WriteField("private", "false"); err != nil {
			return 0, fmt.Errorf("write private field: %w", err)
		}
	}
	if opt.SourceID != "" {
		if err := writer.WriteField("source_id", opt.SourceID); err != nil {
			return 0, fmt.Errorf("write source_id field: %w", err)
		}
	}
	if len(opt.ContentAttributes) > 0 {
		attrs, err := json.Marshal(opt.ContentAttributes)
		if err != nil {
			return 0, fmt.Errorf("marshal content attributes: %w", err)
		}
		if err := writer.WriteField("content_attributes", string(attrs)); err != nil {
			return 0, fmt.Errorf("write content_attributes field: %w", err)
		}
	}

	// The POST timeout starts only after the multipart body is ready.
	// Give all attachment reads one shared budget, separate from the POST.
	timeout := c.HTTPClient.Timeout
	if timeout <= 0 {
		timeout = defaultHTTPTimeout
	}
	prepareCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for _, att := range attachments {
		filePath := att.Path
		file, err := mediastore.OpenAttachment(prepareCtx, filePath)
		if err != nil {
			return 0, fmt.Errorf("open attachment: %w", err)
		}

		// Prefer the caller-supplied display name (e.g. the WhatsApp
		// message's original filename) over the local path's basename,
		// which is often a generated/temp name with no meaning to the
		// Chatwoot operator viewing the attachment.
		fileName := att.FileName
		if fileName == "" {
			fileName = filepath.Base(filePath)
		} else {
			fileName = filepath.Base(fileName)
		}
		fileName = stripFilenameControls(fileName)
		// The Content-Type below follows the path's extension, so the name
		// must end with it too: a recovered history-sync file is stored with
		// the MIME-resolved extension when the sender's suffix is unusable
		// ("report.pdf(1)"), while FileName is still the sender's raw name.
		ext := stripFilenameControls(filepath.Ext(filePath))
		if !att.PreserveFileName && ext != "" && !strings.EqualFold(filepath.Ext(fileName), ext) {
			fileName += ext
		}

		mimeType := mimeTypeForExt(ext)

		// Custom form part with correct Content-Type for Chatwoot to render images inline.
		// fileName may originate from a WhatsApp sender's own filename, so quotes/backslashes
		// are escaped before landing in the header value - otherwise a crafted name could break
		// out of the quoted filename parameter and corrupt the multipart request.
		h := make(textproto.MIMEHeader)
		h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="attachments[]"; filename="%s"`, contentDispositionEscaper.Replace(fileName)))
		h.Set("Content-Type", mimeType)

		part, err := writer.CreatePart(h)
		if err != nil {
			file.Close()
			return 0, fmt.Errorf("create attachment part: %w", err)
		}
		if _, err := io.Copy(part, file); err != nil {
			file.Close()
			return 0, fmt.Errorf("copy attachment: %w", err)
		}
		if err := file.Close(); err != nil {
			return 0, fmt.Errorf("close attachment: %w", err)
		}
	}

	if err := writer.Close(); err != nil {
		return 0, fmt.Errorf("close multipart writer: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, body)
	if err != nil {
		return 0, err
	}

	req.Header.Set("Content-Type", writer.FormDataContentType())
	return c.postMessage(req, "create message with attachments")
}
