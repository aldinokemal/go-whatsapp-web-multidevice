package send

// InteractiveReplyRequest answers a business message the way a tap on WhatsApp does: picking a
// list row, a reply button, a template button or a native-flow button. ReplyMessageID is the
// received business message being answered; the reply quotes it, as WhatsApp clients do.
type InteractiveReplyRequest struct {
	Phone          string `json:"phone"`
	ReplyMessageID string `json:"reply_message_id"`
	// Kind is one of: list, buttons, template, native_flow.
	Kind string `json:"kind"`
	// SelectedID is the list row id, the reply button id or the template button id.
	SelectedID string `json:"selected_id"`
	// Title is the option's visible text (sent as the reply's text).
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	// Index is the template button position (template only).
	Index *uint32 `json:"index,omitempty"`
	// Name and ParamsJSON describe a native-flow response (native_flow only).
	Name       string `json:"name,omitempty"`
	ParamsJSON string `json:"params_json,omitempty"`
}
