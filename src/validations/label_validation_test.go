package validations

import (
	"context"
	"testing"

	domainChat "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chat"
	"github.com/stretchr/testify/assert"
)

func TestValidateLabelRequests(t *testing.T) {
	ctx := context.Background()
	name, blank, empty := "VIP", "  ", ""
	zero, last, over, negative := 0, 19, 20, -1
	yes := true
	tests := []struct {
		name  string
		check func() error
		valid bool
	}{
		{"create with color 0", func() error { return ValidateCreateLabel(ctx, &domainChat.CreateLabelRequest{Name: name}) }, true},
		{"create with color 19", func() error { return ValidateCreateLabel(ctx, &domainChat.CreateLabelRequest{Name: name, Color: last}) }, true},
		{"create without name", func() error { return ValidateCreateLabel(ctx, &domainChat.CreateLabelRequest{}) }, false},
		{"create with blank name", func() error { return ValidateCreateLabel(ctx, &domainChat.CreateLabelRequest{Name: blank}) }, false},
		{"create with color 20", func() error { return ValidateCreateLabel(ctx, &domainChat.CreateLabelRequest{Name: name, Color: over}) }, false},
		{"create with negative color", func() error {
			return ValidateCreateLabel(ctx, &domainChat.CreateLabelRequest{Name: name, Color: negative})
		}, false},
		{"update name only", func() error {
			return ValidateUpdateLabel(ctx, &domainChat.UpdateLabelRequest{LabelID: "1", Name: &name})
		}, true},
		{"update color 0 only", func() error {
			return ValidateUpdateLabel(ctx, &domainChat.UpdateLabelRequest{LabelID: "1", Color: &zero})
		}, true},
		{"update without changes", func() error { return ValidateUpdateLabel(ctx, &domainChat.UpdateLabelRequest{LabelID: "1"}) }, false},
		{"update without label", func() error { return ValidateUpdateLabel(ctx, &domainChat.UpdateLabelRequest{Name: &name}) }, false},
		{"update to empty name", func() error {
			return ValidateUpdateLabel(ctx, &domainChat.UpdateLabelRequest{LabelID: "1", Name: &empty})
		}, false},
		{"update to blank name", func() error {
			return ValidateUpdateLabel(ctx, &domainChat.UpdateLabelRequest{LabelID: "1", Name: &blank})
		}, false},
		{"update to color 20", func() error {
			return ValidateUpdateLabel(ctx, &domainChat.UpdateLabelRequest{LabelID: "1", Color: &over})
		}, false},
		{"delete", func() error { return ValidateDeleteLabel(ctx, &domainChat.DeleteLabelRequest{LabelID: "1"}) }, true},
		{"delete without label", func() error { return ValidateDeleteLabel(ctx, &domainChat.DeleteLabelRequest{}) }, false},
		{"label chat", func() error {
			return ValidateLabelChat(ctx, &domainChat.LabelChatRequest{ChatJID: "628@s.whatsapp.net", LabelID: "1", Labeled: &yes})
		}, true},
		{"label chat without labeled", func() error {
			return ValidateLabelChat(ctx, &domainChat.LabelChatRequest{ChatJID: "628@s.whatsapp.net", LabelID: "1"})
		}, false},
		{"label chat without label", func() error {
			return ValidateLabelChat(ctx, &domainChat.LabelChatRequest{ChatJID: "628@s.whatsapp.net", Labeled: &yes})
		}, false},
		{"label chat without chat", func() error {
			return ValidateLabelChat(ctx, &domainChat.LabelChatRequest{LabelID: "1", Labeled: &yes})
		}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.check(); tc.valid {
				assert.NoError(t, err)
			} else {
				assert.Error(t, err)
			}
		})
	}
}
