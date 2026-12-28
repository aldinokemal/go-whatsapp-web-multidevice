package validations

import (
	"context"
	"encoding/json"
	"strings"

	domainSend "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	validation "github.com/go-ozzo/ozzo-validation/v4"
)

// ValidateInteractiveReply normalizes webhook kind aliases and prepares the
// native-flow JSON that the sender will place on the wire.
func ValidateInteractiveReply(ctx context.Context, req *domainSend.InteractiveReplyRequest) error {
	switch req.Kind {
	case "button":
		req.Kind = "buttons"
	case "template_button":
		req.Kind = "template"
	}
	if err := validation.ValidateStructWithContext(ctx, req,
		validation.Field(&req.Phone, validation.Required),
		validation.Field(&req.ReplyMessageID, validation.Required, validation.Length(1, 128)),
		validation.Field(&req.Kind, validation.Required, validation.In("list", "buttons", "template", "native_flow")),
		validation.Field(&req.Title, validation.Required, validation.Length(1, 1024)),
		validation.Field(&req.Description, validation.Length(0, 1024)),
		validation.Field(&req.SelectedID, validation.Length(0, 512)),
		validation.Field(&req.Name, validation.Length(0, 128)),
	); err != nil {
		return pkgError.ValidationError(err.Error())
	}
	if err := validatePhoneNumber(req.Phone); err != nil {
		return err
	}
	if strings.TrimSpace(req.Title) == "" {
		return pkgError.ValidationError("title is required")
	}
	if req.Index != nil && req.Kind != "template" {
		return pkgError.ValidationError("index is only used by template replies")
	}
	if req.Kind == "native_flow" {
		return prepareNativeFlowReply(req)
	}
	if strings.TrimSpace(req.SelectedID) == "" {
		return pkgError.ValidationError("selected_id is required for list, buttons and template replies")
	}
	return nil
}

func prepareNativeFlowReply(req *domainSend.InteractiveReplyRequest) error {
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		return pkgError.ValidationError("name is required for native_flow replies")
	}
	if req.ParamsJSON == "" {
		req.ParamsJSON = "{}"
	}
	if len(req.ParamsJSON) > utils.MaxNativeFlowParams {
		return pkgError.ValidationError("params_json must not exceed 8192 bytes")
	}
	var params map[string]json.RawMessage
	if err := json.Unmarshal([]byte(req.ParamsJSON), &params); err != nil || params == nil {
		return pkgError.ValidationError("params_json must be a JSON object")
	}
	if req.Name != "quick_reply" && req.Name != "single_select" {
		return nil
	}

	// Preserve the bot's other parameters when filling a missing option ID.
	var id string
	if json.Unmarshal(params["id"], &id) == nil && strings.TrimSpace(id) != "" {
		return nil
	}
	if strings.TrimSpace(req.SelectedID) == "" {
		return pkgError.ValidationError("quick_reply and single_select replies need the option id in selected_id or params_json.id")
	}
	params["id"], _ = json.Marshal(req.SelectedID)
	encoded, err := json.Marshal(params)
	if err != nil || len(encoded) > utils.MaxNativeFlowParams {
		return pkgError.ValidationError("native-flow parameters must fit within 8192 bytes")
	}
	req.ParamsJSON = string(encoded)
	return nil
}
