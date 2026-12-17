package send

type ContactRequest struct {
	BaseRequest
	ContactName  string `json:"contact_name" form:"contact_name"`
	ContactPhone string `json:"contact_phone" form:"contact_phone"`
	// Contacts replaces contact_name and contact_phone to share several cards in one message.
	Contacts []ContactCard `json:"contacts,omitempty"`
}

type ContactCard struct {
	Name  string `json:"name"`
	Phone string `json:"phone"`
}
