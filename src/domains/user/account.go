package user

import (
	"mime/multipart"
	"time"

	domainGroup "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/group"
	domainNewsletter "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/newsletter"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"

	"go.mau.fi/whatsmeow/types"
)

type InfoRequest struct {
	Phone string `json:"phone" query:"phone"`
}

type InfoResponseDataDevice struct {
	User   string `json:"user"`
	Agent  uint8  `json:"agent"`
	Device string `json:"device"`
	Server string `json:"server"`
	AD     string `json:"ad"`
}

type InfoResponseData struct {
	Name         string                   `json:"name"`
	VerifiedName string                   `json:"verified_name"`
	Status       string                   `json:"status"`
	PictureID    string                   `json:"picture_id"`
	Devices      []InfoResponseDataDevice `json:"devices"`
}

type InfoResponse struct {
	Data          []InfoResponseData `json:"data"`
	ResolvedPhone string             `json:"resolved_phone,omitempty"`
	ResolvedLID   string             `json:"resolved_lid,omitempty"`
}

type AvatarRequest struct {
	Phone       string `json:"phone" query:"phone"`
	IsPreview   bool   `json:"is_preview" query:"is_preview"`
	IsCommunity bool   `json:"is_community" query:"is_community"`
}

type AvatarResponse struct {
	URL  string `json:"url"`
	ID   string `json:"id"`
	Type string `json:"type"`
}

type MyPrivacySettingResponse struct {
	GroupAdd     string `json:"group_add"`
	LastSeen     string `json:"last_seen"`
	Status       string `json:"status"`
	Profile      string `json:"profile"`
	ReadReceipts string `json:"read_receipts"`
	Online       string `json:"online"`
	CallAdd      string `json:"call_add"`
	Messages     string `json:"messages"`
	Defense      string `json:"defense"`
	Stickers     string `json:"stickers"`
}

// ChangePrivacySettingRequest names a MyPrivacySettingResponse field and its new value.
type ChangePrivacySettingRequest struct {
	Setting string `json:"setting" form:"setting"`
	Value   string `json:"value" form:"value"`
}

type MyListGroupsRequest struct {
	Search       string `json:"search" query:"search"`
	Limit        int    `json:"limit" query:"limit"`
	Offset       int    `json:"offset" query:"offset"`
	Participants bool   `json:"participants" query:"participants"`
}

type GroupSummary struct {
	JID              string    `json:"jid"`
	Name             string    `json:"name"`
	ParticipantCount int       `json:"participant_count"`
	CreatedAt        time.Time `json:"created_at"`
	// Participants is omitted unless the request asked for it, and empty for a
	// group WhatsApp returned without members. Display names are left out:
	// resolving them can cost a WhatsApp query per group.
	Participants []domainGroup.GroupParticipant `json:"participants,omitzero"`
}

type MyListGroupsResponse = pagination.Page[GroupSummary]

type MyListNewsletterResponse = pagination.Page[domainNewsletter.Metadata]

type ChangeAvatarRequest struct {
	Avatar *multipart.FileHeader `json:"avatar" form:"avatar"`
}

type MyListContactsResponse = pagination.Page[MyListContactsResponseData]

type MyListContactsResponseData struct {
	JID  types.JID `json:"jid"`
	Name string    `json:"name"`
}

// MyListContactsDetailedResponse lists the device's person contacts with each
// contact-store name in its own field, so a client can tell the name saved in
// the address book from the contact's own push name or business name.
type MyListContactsDetailedResponse = pagination.Page[MyListContactsDetailedData]

type MyListContactsDetailedData struct {
	JID          string `json:"jid"`
	LID          string `json:"lid,omitempty"`
	FullName     string `json:"full_name,omitempty"`
	FirstName    string `json:"first_name,omitempty"`
	PushName     string `json:"push_name,omitempty"`
	BusinessName string `json:"business_name,omitempty"`
}

type ChangePushNameRequest struct {
	PushName string `json:"push_name" form:"push_name"`
}

type CheckRequest struct {
	Phone string `json:"phone" query:"phone"`
}

type CheckResponse struct {
	IsOnWhatsApp bool `json:"is_on_whatsapp"`
}

// LIDRequest accepts a phone number, phone JID or LID.
type LIDRequest struct {
	Phone string `json:"phone" query:"phone"`
}

type LIDResponse struct {
	LID string `json:"lid"`
	PN  string `json:"pn"`
}

type SubscribePresenceRequest struct {
	Phone string `json:"phone" query:"phone"`
}

type SubscribePresenceResponse struct {
	Subscribed bool   `json:"subscribed"`
	JID        string `json:"jid"`
}

type BlockRequest struct {
	Phone string `json:"phone" form:"phone"`
}

type BlocklistItem struct {
	LID    string `json:"lid"`
	PN     string `json:"pn,omitempty"`
	Active *bool  `json:"active"`
}

type MyBlocklistResponse = pagination.Page[BlocklistItem]

type BlocklistResponse struct {
	Data []BlocklistItem `json:"data"`
}

type BusinessProfileRequest struct {
	Phone string `json:"phone" query:"phone"`
}

type BusinessProfileCategory struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type BusinessProfileHoursConfig struct {
	DayOfWeek string `json:"day_of_week"`
	Mode      string `json:"mode"`
	OpenTime  string `json:"open_time"`
	CloseTime string `json:"close_time"`
}

type BusinessProfileResponse struct {
	JID                   string                       `json:"jid"`
	Email                 string                       `json:"email"`
	Address               string                       `json:"address"`
	Categories            []BusinessProfileCategory    `json:"categories"`
	ProfileOptions        map[string]string            `json:"profile_options"`
	BusinessHoursTimeZone string                       `json:"business_hours_timezone"`
	BusinessHours         []BusinessProfileHoursConfig `json:"business_hours"`
}

type ChangeAboutRequest struct {
	About string `json:"about" form:"about"`
}
