package mcp

import (
	"context"
	"testing"

	domainNewsletter "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/newsletter"
	"github.com/stretchr/testify/require"
)

type stubNewsletterToolService struct {
	domainNewsletter.INewsletterUsecase
	create domainNewsletter.CreateRequest
	muted  map[string]bool
}

func (s *stubNewsletterToolService) Create(_ context.Context, r domainNewsletter.CreateRequest) (domainNewsletter.Metadata, error) {
	s.create = r
	return domainNewsletter.Metadata{ID: "1@newsletter"}, nil
}

func (s *stubNewsletterToolService) SetMute(_ context.Context, r domainNewsletter.MuteRequest, mute bool) error {
	s.muted[r.NewsletterID] = mute
	return nil
}

func TestHandleNewsletterOwnerActions(t *testing.T) {
	svc := &stubNewsletterToolService{muted: map[string]bool{}}
	h := InitMcpNewsletter(svc, &stubResolver{})

	res, err := h.handleNewsletter(deviceCtx(), callReq(map[string]any{"action": "create", "name": "News", "description": "Daily"}))
	require.NoError(t, err)
	require.False(t, res.IsError)
	require.Equal(t, domainNewsletter.CreateRequest{Name: "News", Description: "Daily"}, svc.create)
	require.Equal(t, domainNewsletter.Metadata{ID: "1@newsletter"}, res.StructuredContent)

	for _, test := range []struct {
		action string
		muted  bool
	}{{"mute", true}, {"unmute", false}} {
		res, err := h.handleNewsletter(deviceCtx(), callReq(map[string]any{"action": test.action, "newsletter_id": " 1@newsletter "}))
		require.NoError(t, err)
		require.False(t, res.IsError, test.action)
		require.Equal(t, test.muted, svc.muted["1@newsletter"], test.action)
	}
}
