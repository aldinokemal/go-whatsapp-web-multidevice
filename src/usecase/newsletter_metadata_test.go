package usecase

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow/types"
)

func TestNewsletterMetadataWireFormat(t *testing.T) {
	var m types.NewsletterMetadata
	check := func() {
		t.Helper()
		before, err := json.Marshal(m)
		require.NoError(t, err)
		after, err := json.Marshal(newsletterMetadata(&m))
		require.NoError(t, err)
		require.JSONEq(t, string(before), string(after))
	}
	check() // Missing viewer, picture, timestamps and preview hash.
	m.ID = types.NewJID("12345", types.NewsletterServer)
	m.State.Type = types.NewsletterStateActive
	m.ViewerMeta = &types.NewsletterViewerMetadata{Mute: types.NewsletterMuteOff, Role: types.NewsletterRoleOwner}
	thread := &m.ThreadMeta
	thread.CreationTime.Time = time.Unix(1688746895, 0)
	thread.InviteCode = "invite"
	thread.Name = types.NewsletterText{Text: "News", ID: "1"}
	thread.Name.UpdateTime.Time = time.UnixMicro(1688746895480511)
	thread.Description = types.NewsletterText{Text: "Daily news", ID: "2"}
	thread.SubscriberCount = 42
	thread.VerificationState = types.NewsletterVerificationStateVerified
	thread.Settings.ReactionCodes.Value = types.NewsletterReactionsModeBasic
	thread.Picture = &types.ProfilePictureInfo{URL: "https://example.org/image", ID: "42", Type: "image", DirectPath: "/img"}
	thread.Preview = types.ProfilePictureInfo{ID: "7", Type: "preview", DirectPath: "/preview"}
	for _, hash := range [][]byte{nil, {}, {0, 255, 127, 42}} {
		thread.Picture.Hash = hash
		thread.Preview.Hash = hash
		check()
	}
}
