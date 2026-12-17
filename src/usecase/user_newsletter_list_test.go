package usecase

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	domainNewsletter "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/newsletter"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow/types"
)

type subscribedNewsletterStub struct {
	list   func(context.Context) ([]*types.NewsletterMetadata, error)
	detail func(context.Context, types.JID) (*types.NewsletterMetadata, error)
}

func (s subscribedNewsletterStub) GetSubscribedNewsletters(ctx context.Context) ([]*types.NewsletterMetadata, error) {
	return s.list(ctx)
}

func (s subscribedNewsletterStub) GetNewsletterInfo(ctx context.Context, jid types.JID) (*types.NewsletterMetadata, error) {
	return s.detail(ctx, jid)
}

func TestMyListNewsletterEnrichesOnlyMissingCountsOnThePage(t *testing.T) {
	channel := func(id string, count int) *types.NewsletterMetadata {
		return &types.NewsletterMetadata{
			ID:         types.NewJID(id, types.NewsletterServer),
			ThreadMeta: types.NewsletterThreadMetadata{SubscriberCount: count},
		}
	}
	channels := []*types.NewsletterMetadata{channel("6", 0), channel("5", 0), nil, channel("4", 0), channel("3", 32), channel("2", 0), channel("1", 0)}
	var mu sync.Mutex
	var ids []string
	client := subscribedNewsletterStub{
		list: func(context.Context) ([]*types.NewsletterMetadata, error) { return channels, nil },
		detail: func(ctx context.Context, jid types.JID) (*types.NewsletterMetadata, error) {
			mu.Lock()
			ids = append(ids, jid.User)
			mu.Unlock()
			deadline, ok := ctx.Deadline()
			if !ok || time.Until(deadline) > 5*time.Second {
				t.Error("detail lookup must have a bounded deadline")
			}
			switch jid.User {
			case "2":
				return channel("2", 71), nil
			case "4":
				return nil, errors.New("detail unavailable")
			default:
				return nil, nil
			}
		},
	}
	service := serviceUser{newsletterClient: func(context.Context) (subscribedNewsletterClient, error) { return client, nil }}
	page, err := service.MyListNewsletter(t.Context(), pagination.Request{Limit: 4, Offset: 1})
	require.NoError(t, err)
	require.Equal(t, pagination.Metadata{Limit: 4, Offset: 1, Total: 6}, page.Pagination)
	require.Equal(t, []domainNewsletter.Metadata{newsletterMetadata(channel("2", 71)), newsletterMetadata(channel("3", 32)), newsletterMetadata(channel("4", 0)), newsletterMetadata(channel("5", 0))}, page.Data)

	empty, err := service.MyListNewsletter(t.Context(), pagination.Request{Offset: 6})
	require.NoError(t, err)
	require.Equal(t, []domainNewsletter.Metadata{}, empty.Data)
	require.ElementsMatch(t, []string{"2", "4", "5"}, ids)
	require.Equal(t, 0, channels[5].ThreadMeta.SubscriberCount, "enrichment mutated the upstream result")
}

func TestMyListNewsletterPropagatesReadFailure(t *testing.T) {
	expected := errors.New("list unavailable")
	client := subscribedNewsletterStub{list: func(context.Context) ([]*types.NewsletterMetadata, error) { return nil, expected }}
	service := serviceUser{newsletterClient: func(context.Context) (subscribedNewsletterClient, error) { return client, nil }}
	_, err := service.MyListNewsletter(t.Context(), pagination.Request{})
	require.ErrorIs(t, err, expected)
}

func TestMyListNewsletterSkipsDetailsAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	client := subscribedNewsletterStub{list: func(context.Context) ([]*types.NewsletterMetadata, error) {
		cancel()
		return []*types.NewsletterMetadata{{ID: types.NewJID("5", types.NewsletterServer)}}, nil
	}}
	service := serviceUser{newsletterClient: func(context.Context) (subscribedNewsletterClient, error) { return client, nil }}
	_, err := service.MyListNewsletter(ctx, pagination.Request{})
	require.ErrorIs(t, err, context.Canceled)
}
