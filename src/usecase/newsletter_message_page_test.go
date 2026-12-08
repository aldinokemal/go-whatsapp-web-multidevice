package usecase

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow/types"
)

func TestNewsletterMessagePageUsesExclusiveServerID(t *testing.T) {
	messages := []*types.NewsletterMessage{{MessageServerID: 31}, {MessageServerID: 7}, {MessageServerID: 18}}
	for _, tc := range []struct {
		name                                 string
		before, after, nextBefore, nextAfter int
	}{
		{"first history page", 0, 0, 7, 0},
		{"older messages", 32, 0, 7, 0},
		{"newer updates", 0, 6, 0, 31},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page, err := newsletterMessagePage(messages, 25, tc.before, tc.after)
			require.NoError(t, err)
			require.Equal(t, tc.nextBefore, page.NextBefore)
			require.Equal(t, tc.nextAfter, page.NextAfter)
			require.Len(t, page.Data, 3)
			require.Equal(t, []int{31, 7, 18}, []int{page.Data[0].ServerID, page.Data[1].ServerID, page.Data[2].ServerID})
		})
	}

	empty, err := newsletterMessagePage(nil, 25, 0, 31)
	require.NoError(t, err)
	require.NotNil(t, empty.Data)
	require.Empty(t, empty.Data)
	require.Zero(t, empty.NextBefore)
	require.Zero(t, empty.NextAfter)
}

func TestNewsletterMessagePageRejectsUnusableContinuation(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		ids                  []int
		count, before, after int
	}{
		{"history repeats boundary", []int{6, 10}, 2, 10, 0},
		{"history crosses boundary", []int{11}, 2, 10, 0},
		{"updates repeat boundary", []int{12, 10}, 2, 0, 10},
		{"updates cross boundary", []int{9}, 2, 0, 10},
		{"duplicate ID", []int{12, 15, 12}, 3, 0, 10},
		{"missing ID", []int{0}, 1, 10, 0},
		{"negative ID", []int{-1}, 1, 10, 0},
		{"exceeds requested page size", []int{6, 7}, 1, 10, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var messages []*types.NewsletterMessage
			for _, id := range tc.ids {
				messages = append(messages, &types.NewsletterMessage{MessageServerID: id})
			}
			page, err := newsletterMessagePage(messages, tc.count, tc.before, tc.after)
			require.Error(t, err)
			require.Empty(t, page.Data)
			require.Zero(t, page.NextBefore)
			require.Zero(t, page.NextAfter)
		})
	}
	_, err := newsletterMessagePage([]*types.NewsletterMessage{nil}, 1, 0, 0)
	require.Error(t, err)
}
