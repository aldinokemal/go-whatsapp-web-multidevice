package send

type MessageRequest struct {
	BaseRequest
	BackgroundColor string   `json:"background_color,omitempty" form:"background_color"`
	TextColor       string   `json:"text_color,omitempty" form:"text_color"`
	Font            string   `json:"font,omitempty" form:"font"`
	Message         string   `json:"message" form:"message"`
	ReplyMessageID  *string  `json:"reply_message_id" form:"reply_message_id"`
	Mentions        []string `json:"mentions,omitempty" form:"mentions"`               // List of phone numbers/JIDs to mention (ghost mentions)
	AllowReshare    bool     `json:"allow_reshare,omitempty" form:"allow_reshare"`     // status posts only: let viewers reshare the status
	AsGroupStatus   bool     `json:"as_group_status,omitempty" form:"as_group_status"` // group phone only: post as a 24-hour status of that group
}
