package message

type GenericResponse struct {
	MessageID string `json:"message_id"`
	Status    string `json:"status"`
}

type RevokeRequest struct {
	MessageID     string `json:"message_id" uri:"message_id"`
	Phone         string `json:"phone" form:"phone"`
	AsGroupStatus bool   `json:"as_group_status,omitempty" form:"as_group_status"` // group phone only: the target is a group status that may not be in chat storage
}

type DeleteRequest struct {
	MessageID string `json:"message_id" uri:"message_id"`
	Phone     string `json:"phone" form:"phone"`
}

type ReactionRequest struct {
	MessageID string `json:"message_id" form:"message_id"`
	Phone     string `json:"phone" form:"phone"`
	Emoji     string `json:"emoji" form:"emoji"`
}

type UpdateMessageRequest struct {
	MessageID string `json:"message_id" uri:"message_id"`
	Message   string `json:"message" form:"message"`
	Phone     string `json:"phone" form:"phone"`
	// Link, when set, sends the edit with a rich link preview built from this URL.
	Link string `json:"link,omitempty" form:"link"`
	// MediaType, when "image" or "document", sends the edit as the new caption of
	// that media message. Leave it empty to edit a text message.
	MediaType string `json:"media_type,omitempty" form:"media_type"`
}

type MarkAsReadRequest struct {
	MessageID string `json:"message_id" uri:"message_id"`
	Phone     string `json:"phone" form:"phone"`
}

// MarkAsPlayedRequest has the same transport fields as a read receipt, but
// requests WhatsApp's played receipt for an existing voice message.
type MarkAsPlayedRequest = MarkAsReadRequest

// Pin durations accepted by GOWA, in seconds.
const (
	PinDuration24Hours uint32 = 86400
	PinDuration7Days   uint32 = 604800
	PinDuration30Days  uint32 = 2592000
)

// PinRequest identifies a stored message to pin or unpin in the selected chat.
type PinRequest struct {
	MessageID string `json:"message_id" uri:"message_id"`
	Phone     string `json:"phone" form:"phone"`
	// An omitted pin duration requests seven days. Unpin always sends zero.
	Duration *uint32 `json:"duration" form:"duration"`
	IsPinned bool    `json:"-" form:"-"`
}

type StarRequest struct {
	MessageID string `json:"message_id" uri:"message_id"`
	Phone     string `json:"phone" form:"phone"`
	IsStarred bool   `json:"is_starred"`
}

type DownloadMediaRequest struct {
	Inline    bool   `json:"-" form:"-"`
	MessageID string `json:"message_id" uri:"message_id"`
	Phone     string `json:"phone" form:"phone"`
}

type DownloadMediaResponse struct {
	MessageID string `json:"message_id"`
	Status    string `json:"status"`
	MediaType string `json:"media_type"`
	Filename  string `json:"filename"`
	FilePath  string `json:"file_path"`
	FileURL   string `json:"file_url,omitempty"`
	MIMEType  string `json:"-"`
	FileSize  int64  `json:"file_size"`
	Data      []byte `json:"-"`
}


type PollVoteRequest struct {
	MessageID string   `json:"-" form:"-"`
	Phone     string   `json:"phone" form:"phone"`
	Options   []string `json:"options" form:"options"`
}
