package error

import "net/http"

type InvalidJID string

// Error for complying the error interface
func (e InvalidJID) Error() string {
	return string(e)
}

// ErrCode will return the error code based on the error data type
func (e InvalidJID) ErrCode() string {
	return "INVALID_JID"
}

// StatusCode will return the HTTP status code based on the error data type
func (e InvalidJID) StatusCode() int {
	return http.StatusBadRequest
}

type WebhookError string

// Error for complying the error interface
func (e WebhookError) Error() string {
	return string(e)
}

// ErrCode will return the error code based on the error data type
func (e WebhookError) ErrCode() string {
	return "WEBHOOK_ERROR"
}

// StatusCode will return the HTTP status code based on the error data type
func (e WebhookError) StatusCode() int {
	return http.StatusInternalServerError
}

type WaCliError string

// Error for complying the error interface
func (e WaCliError) Error() string {
	return string(e)
}

// ErrCode will return the error code based on the error data type
func (e WaCliError) ErrCode() string {
	return "INVALID_WA_CLI"
}

// StatusCode will return the HTTP status code based on the error data type
func (e WaCliError) StatusCode() int {
	return http.StatusInternalServerError
}

type WaUploadMediaError string

// Error for complying the error interface
func (e WaUploadMediaError) Error() string {
	return string(e)
}

// ErrCode will return the error code based on the error data type
func (e WaUploadMediaError) ErrCode() string {
	return "UPLOAD_MEDIA_ERROR"
}

// StatusCode will return the HTTP status code based on the error data type
func (e WaUploadMediaError) StatusCode() int {
	return http.StatusInternalServerError
}

type WaReachoutTimelockError string

// Error for complying the error interface
func (e WaReachoutTimelockError) Error() string {
	return string(e)
}

// ErrCode will return the error code based on the error data type
func (e WaReachoutTimelockError) ErrCode() string {
	return "WA_REACHOUT_TIMELOCK"
}

// StatusCode will return the HTTP status code based on the error data type
func (e WaReachoutTimelockError) StatusCode() int {
	return http.StatusTooManyRequests
}

// AvatarNotSetError means the contact has no profile picture. It is a
// confirmed absence, distinct from AvatarHiddenError: clients that cache
// avatars may delete their copy on this one and must keep it on the other.
type AvatarNotSetError string

// Error for complying the error interface
func (e AvatarNotSetError) Error() string {
	return string(e)
}

// ErrCode will return the error code based on the error data type
func (e AvatarNotSetError) ErrCode() string {
	return "AVATAR_NOT_SET"
}

// StatusCode will return the HTTP status code based on the error data type
func (e AvatarNotSetError) StatusCode() int {
	return http.StatusNotFound
}

// BusinessProfileNotFoundError means WhatsApp returned no business profile for
// the number: it is a personal account or it is not on WhatsApp. WhatsApp answers
// both the same way, so the two cannot be told apart.
type BusinessProfileNotFoundError string

// Error for complying the error interface
func (e BusinessProfileNotFoundError) Error() string {
	return string(e)
}

// ErrCode will return the error code based on the error data type
func (e BusinessProfileNotFoundError) ErrCode() string {
	return "BUSINESS_PROFILE_NOT_FOUND"
}

// StatusCode will return the HTTP status code based on the error data type
func (e BusinessProfileNotFoundError) StatusCode() int {
	return http.StatusNotFound
}

// AvatarHiddenError means the contact's privacy settings hide the picture
// from this account. It says nothing about whether a picture exists.
type AvatarHiddenError string

// Error for complying the error interface
func (e AvatarHiddenError) Error() string {
	return string(e)
}

// ErrCode will return the error code based on the error data type
func (e AvatarHiddenError) ErrCode() string {
	return "AVATAR_HIDDEN"
}

// StatusCode will return the HTTP status code based on the error data type
func (e AvatarHiddenError) StatusCode() int {
	return http.StatusForbidden
}

const (
	ErrUserNotRegistered  = InvalidJID("user is not registered")
	ErrWaCLI              = WaCliError("your WhatsApp CLI is invalid or empty")
	ErrWaReachoutTimelock = WaReachoutTimelockError("WhatsApp rejected this send with error 463 (reach-out timelock). This is WhatsApp's server-side anti-spam restriction on starting new chats and cannot be bypassed by the API. It usually means there is no prior conversation with this recipient, or the sending account is temporarily restricted from reaching new contacts. To get through: ask the recipient to message you first, reply within an already-established conversation, or open and send the chat once from the phone linked to this session, then reduce your sending rate and wait for the restriction to clear. Newly-linked or low-activity numbers are affected most.")
)
