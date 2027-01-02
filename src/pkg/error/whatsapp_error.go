package error

import (
	"fmt"
	"math"
	"net/http"
	"time"
)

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

// RecipientLookupError marks a transient failure before dispatch. The caller
// can retry without risking a duplicate send.
type RecipientLookupError struct {
	Phone string
	Err   error
}

// Error for complying the error interface
func (e RecipientLookupError) Error() string {
	return fmt.Sprintf("failed to check %s on WhatsApp: %v", e.Phone, e.Err)
}

// Unwrap returns the failed lookup's error
func (e RecipientLookupError) Unwrap() error {
	return e.Err
}

// ErrCode will return the error code based on the error data type
func (e RecipientLookupError) ErrCode() string {
	return "RECIPIENT_LOOKUP_FAILED"
}

// StatusCode will return the HTTP status code based on the error data type
func (e RecipientLookupError) StatusCode() int {
	return http.StatusServiceUnavailable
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

// SendPacingError means the opt-in send pacing refused a send before it
// reached WhatsApp. It shares the 429 status of a 463 reach-out timelock, but
// its code tells clients that the limit is local and when to retry.
type SendPacingError struct {
	Reason     string
	RetryAfter time.Duration
}

// Error for complying the error interface
func (e SendPacingError) Error() string {
	return fmt.Sprintf("Send pacing: %s. Retry in %d seconds.", e.Reason, e.RetryAfterSeconds())
}

// ErrCode will return the error code based on the error data type
func (e SendPacingError) ErrCode() string {
	return "SEND_PACING_LIMITED"
}

// StatusCode will return the HTTP status code based on the error data type
func (e SendPacingError) StatusCode() int {
	return http.StatusTooManyRequests
}

// RetryAfterSeconds rounds up so a client that waits this long is admitted.
func (e SendPacingError) RetryAfterSeconds() int {
	return max(1, int(math.Ceil(e.RetryAfter.Seconds())))
}

// GroupAdminRequiredError means only admins can post in the group and this
// account is not one. Unlike a validation error, the same request can succeed
// later, so a recurring schedule keeps running.
type GroupAdminRequiredError string

// Error for complying the error interface
func (e GroupAdminRequiredError) Error() string {
	return string(e)
}

// ErrCode will return the error code based on the error data type
func (e GroupAdminRequiredError) ErrCode() string {
	return "GROUP_ADMIN_REQUIRED"
}

// StatusCode will return the HTTP status code based on the error data type
func (e GroupAdminRequiredError) StatusCode() int {
	return http.StatusForbidden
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
	ErrWaCLI              = DeviceStateError("WhatsApp client is not initialized")
	ErrWaReachoutTimelock = WaReachoutTimelockError("WhatsApp rejected this send with error 463 (reach-out timelock). This is WhatsApp's server-side anti-spam restriction on starting new chats and cannot be bypassed by the API. It usually means there is no prior conversation with this recipient, or the sending account is temporarily restricted from reaching new contacts. To get through: ask the recipient to message you first, reply within an already-established conversation, or open and send the chat once from the phone linked to this session, then reduce your sending rate and wait for the restriction to clear. Newly-linked or low-activity numbers are affected most.")
)
