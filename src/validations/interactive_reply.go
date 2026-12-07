package validations

import (
	"context"
	"encoding/json"
	"strings"

	domainSend "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	validation "github.com/go-ozzo/ozzo-validation/v4"
)

var interactiveReplyKinds = []interface{}{"list", "buttons", "template", "native_flow"}

// interactiveReplyKindAliases maps the kinds the webhook reports in `interactive_reply.kind`
// (button, template_button) to the kinds this endpoint takes, so a consumer can forward it.
var interactiveReplyKindAliases = map[string]string{"button": "buttons", "template_button": "template"}

// NormalizeInteractiveReplyKind returns the endpoint kind for a webhook kind (or the kind itself).
func NormalizeInteractiveReplyKind(kind string) string {
	if alias, ok := interactiveReplyKindAliases[kind]; ok {
		return alias
	}
	return kind
}

// MaxInteractiveReplyParams matches the cap on native-flow params forwarded in webhooks, so any
// params an integration receives can be sent back.
const MaxInteractiveReplyParams = 8192

// ValidateInteractiveReply checks a list/button/template/native-flow reply before sending.
func ValidateInteractiveReply(ctx context.Context, req domainSend.InteractiveReplyRequest) error {
	req.Kind = NormalizeInteractiveReplyKind(req.Kind)
	if err := validation.ValidateStructWithContext(ctx, &req,
		validation.Field(&req.Phone, validation.Required),
		validation.Field(&req.ReplyMessageID, validation.Required, validation.Length(1, 128)),
		validation.Field(&req.Kind, validation.Required, validation.In(interactiveReplyKinds...)),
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
	switch req.Kind {
	case "list", "buttons", "template":
		if strings.TrimSpace(req.SelectedID) == "" {
			return pkgError.ValidationError("selected_id is required for list, buttons and template replies")
		}
	case "native_flow":
		if strings.TrimSpace(req.Name) == "" {
			return pkgError.ValidationError("name is required for native_flow replies")
		}
		if req.ParamsJSON != "" {
			// Bytes, like the cap on params forwarded in webhooks (not characters).
			if len(req.ParamsJSON) > MaxInteractiveReplyParams {
				return pkgError.ValidationError("params_json must not exceed 8192 bytes")
			}
			var params map[string]any
			if err := json.Unmarshal([]byte(req.ParamsJSON), &params); err != nil || params == nil {
				return pkgError.ValidationError("params_json must be a JSON object")
			}
		}
		if _, err := ResolveNativeFlowParams(req); err != nil {
			return err
		}
	}
	if req.Index != nil && req.Kind != "template" {
		return pkgError.ValidationError("index is only used by template replies")
	}
	return nil
}

// ResolveNativeFlowParams returns the paramsJSON a native-flow response is sent with. For
// quick_reply and single_select the bot reads the chosen option from a non-empty string "id":
// it is taken from params_json and, when missing or empty there, from selected_id; neither is a
// validation error. Other values in params_json are kept as sent. Other flows send params_json
// unchanged ("{}" when empty).
func ResolveNativeFlowParams(req domainSend.InteractiveReplyRequest) (string, error) {
	params := map[string]json.RawMessage{}
	if req.ParamsJSON != "" {
		if err := json.Unmarshal([]byte(req.ParamsJSON), &params); err != nil || params == nil {
			return "", pkgError.ValidationError("params_json must be a JSON object")
		}
	}
	if req.Name != "quick_reply" && req.Name != "single_select" {
		if req.ParamsJSON == "" {
			return "{}", nil
		}
		return req.ParamsJSON, nil
	}
	var id string
	if raw, ok := params["id"]; ok {
		_ = json.Unmarshal(raw, &id)
	}
	if strings.TrimSpace(id) == "" {
		id = strings.TrimSpace(req.SelectedID)
	}
	if id == "" {
		return "", pkgError.ValidationError("quick_reply and single_select replies need the option id in selected_id or params_json.id")
	}
	encodedID, _ := json.Marshal(id)
	params["id"] = encodedID
	encoded, err := json.Marshal(params)
	if err != nil {
		return "", pkgError.ValidationError("params_json could not be encoded")
	}
	return string(encoded), nil
}
