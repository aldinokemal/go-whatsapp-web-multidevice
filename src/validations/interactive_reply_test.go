package validations

import (
	"context"
	"strings"
	"testing"

	domainSend "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/stretchr/testify/require"
)

func TestValidateInteractiveReply(t *testing.T) {
	index := uint32(1)
	base := func() domainSend.InteractiveReplyRequest {
		return domainSend.InteractiveReplyRequest{Phone: "5531932902300", ReplyMessageID: "3EB0ABC", Kind: "list", SelectedID: "2", Title: "Comercial/Vendas"}
	}
	for _, tc := range []struct {
		name   string
		mutate func(*domainSend.InteractiveReplyRequest)
		valid  bool
	}{
		{"list reply", func(*domainSend.InteractiveReplyRequest) {}, true},
		{"buttons reply", func(r *domainSend.InteractiveReplyRequest) { r.Kind = "buttons" }, true},
		{"template reply with index", func(r *domainSend.InteractiveReplyRequest) { r.Kind = "template"; r.Index = &index }, true},
		{"native flow reply", func(r *domainSend.InteractiveReplyRequest) {
			r.Kind, r.SelectedID, r.Name, r.ParamsJSON = "native_flow", "", "quick_reply", `{"id":"yes"}`
		}, true},
		{"missing reply id", func(r *domainSend.InteractiveReplyRequest) { r.ReplyMessageID = "" }, false},
		{"unknown kind", func(r *domainSend.InteractiveReplyRequest) { r.Kind = "poll" }, false},
		{"blank title", func(r *domainSend.InteractiveReplyRequest) { r.Title = "   " }, false},
		{"list without selected id", func(r *domainSend.InteractiveReplyRequest) { r.SelectedID = "" }, false},
		{"native flow without name", func(r *domainSend.InteractiveReplyRequest) { r.Kind, r.Name = "native_flow", "" }, false},
		{"native flow with invalid params", func(r *domainSend.InteractiveReplyRequest) {
			r.Kind, r.Name, r.ParamsJSON = "native_flow", "quick_reply", "{"
		}, false},
		{"index outside template", func(r *domainSend.InteractiveReplyRequest) { r.Index = &index }, false},
		{"webhook kind button", func(r *domainSend.InteractiveReplyRequest) { r.Kind = "button" }, true},
		{"webhook kind template_button", func(r *domainSend.InteractiveReplyRequest) { r.Kind = "template_button"; r.Index = &index }, true},
		{"quick_reply without option id", func(r *domainSend.InteractiveReplyRequest) {
			r.Kind, r.SelectedID, r.Name, r.ParamsJSON = "native_flow", "", "quick_reply", ""
		}, false},
		{"single_select with blank option id", func(r *domainSend.InteractiveReplyRequest) {
			r.Kind, r.Name, r.SelectedID = "native_flow", "single_select", "   "
		}, false},
		{"quick_reply with selected_id only", func(r *domainSend.InteractiveReplyRequest) {
			r.Kind, r.Name, r.ParamsJSON = "native_flow", "quick_reply", ""
		}, true},
		{"params that are not an object", func(r *domainSend.InteractiveReplyRequest) {
			r.Kind, r.Name, r.ParamsJSON = "native_flow", "payment_info", `["a"]`
		}, false},
		{"null params", func(r *domainSend.InteractiveReplyRequest) {
			r.Kind, r.Name, r.ParamsJSON = "native_flow", "payment_info", "null"
		}, false},
		{"params over 8192 bytes in multi-byte characters", func(r *domainSend.InteractiveReplyRequest) {
			r.Kind, r.Name = "native_flow", "payment_info"
			r.ParamsJSON = `{"x":"` + strings.Repeat("é", 4093) + `"}`
		}, false},
		{"adding the selected id exceeds the byte cap", func(r *domainSend.InteractiveReplyRequest) {
			r.Kind, r.Name = "native_flow", "quick_reply"
			r.ParamsJSON = `{"x":"` + strings.Repeat("a", 8184) + `"}`
		}, false},
		{"params up to the webhook cap", func(r *domainSend.InteractiveReplyRequest) {
			r.Kind, r.SelectedID, r.Name = "native_flow", "", "payment_info"
			r.ParamsJSON = `{"x":"` + strings.Repeat("a", 6000) + `"}`
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := base()
			tc.mutate(&req)
			err := ValidateInteractiveReply(context.Background(), &req)
			if tc.valid {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
		})
	}
}
