package usecase

import (
	"context"
	"fmt"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainSend "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
)

const forwardedImagePath = "/v/t62.7118-24/forwarded.enc"

// forwardRetryFixture forwards the expired image of newMediaRetryFixture
// through the same fake CDN and phone, and records what gets uploaded for the
// recipient.
type forwardRetryFixture struct {
	*scopeFixture
	cdn      *fakeMediaCDN
	send     serviceSend
	uploaded [][]byte
}

func newForwardRetryFixture(t *testing.T) *forwardRetryFixture {
	t.Helper()
	restorePath := config.PathSendItems
	config.PathSendItems = t.TempDir()
	t.Cleanup(func() { config.PathSendItems = restorePath })

	scope, cdn := newMediaRetryFixture(t)
	f := &forwardRetryFixture{scopeFixture: scope, cdn: cdn}
	f.send = serviceSend{
		chatStorageRepo:        scope.repo,
		extractMediaFn:         scope.service.extractMediaFn,
		requestMediaReuploadFn: scope.service.requestMediaReuploadFn,
		fetchReuploadedMediaFn: scope.service.fetchReuploadedMediaFn,
		uploadMediaFn: func(_ context.Context, _ *whatsmeow.Client, _ whatsmeow.MediaType, media []byte, _ types.JID) (whatsmeow.UploadResponse, error) {
			f.uploaded = append(f.uploaded, media)
			return whatsmeow.UploadResponse{DirectPath: forwardedImagePath, FileLength: uint64(len(media))}, nil
		},
	}
	return f
}

func (f *forwardRetryFixture) forwardExpiredImage(t *testing.T) (*waE2E.Message, error) {
	t.Helper()
	recipient := types.NewJID("5511777777777", types.DefaultUserServer)
	return f.send.reuploadForwardMessage(context.Background(), nil, storedExpiredImage(t, f.scopeFixture), recipient, utils.ForwardBuildOptions{})
}

func TestForwardReuploadRecoversExpiredMediaFromPhone(t *testing.T) {
	f := newForwardRetryFixture(t)

	msg, err := f.forwardExpiredImage(t)

	require.NoError(t, err)
	require.Equal(t, forwardedImagePath, msg.GetImageMessage().GetDirectPath())
	require.Equal(t, [][]byte{[]byte("jpeg")}, f.uploaded, "the phone's copy is what gets forwarded")
	require.Equal(t, 1, f.cdn.reuploadCalls)
	require.Equal(t, f.cdn.freshPath, storedExpiredImage(t, f.scopeFixture).DirectPath)

	// The recovered location is stored, so the next forward downloads it
	// without another phone round trip.
	_, err = f.forwardExpiredImage(t)
	require.NoError(t, err)
	require.Equal(t, 1, f.cdn.reuploadCalls)
	require.Equal(t, 1, f.cdn.fetchCalls)
}

func TestForwardReuploadKeepsOriginalErrorWhenPhoneDoesNotAnswer(t *testing.T) {
	f := newForwardRetryFixture(t)
	f.cdn.reuploadErr = whatsapp.ErrMediaRetryTimeout

	_, err := f.forwardExpiredImage(t)

	require.ErrorIs(t, err, whatsmeow.ErrMediaDownloadFailedWith403)
	require.ErrorIs(t, err, whatsapp.ErrMediaRetryTimeout)
	require.Empty(t, f.uploaded)
	require.Equal(t, f.cdn.expiredPath, storedExpiredImage(t, f.scopeFixture).DirectPath, "a failed recovery must not touch the stored media")
}

func TestForwardRetriesMediaOnlyAfterServerRejection(t *testing.T) {
	for _, tc := range []struct {
		name  string
		err   error
		sends int
	}{
		{"lost acknowledgement", whatsmeow.ErrMessageTimedOut, 1},
		{"caller cancelled", context.Canceled, 1},
		{"rejected by server", fmt.Errorf("%w 400", whatsmeow.ErrServerReturnedError), 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newForwardRetryFixture(t)
			f.send.validateJIDFn = func(_ *whatsmeow.Client, to string) (types.JID, error) { return utils.ParseJID(to) }
			calls := 0
			f.send.sendMessageFn = func(*whatsmeow.Client, context.Context, types.JID, *waE2E.Message, ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
				calls++
				return whatsmeow.SendResponse{}, tc.err
			}
			_, err := f.send.SendForward(scopeContext(scopeDeviceA), domainSend.ForwardRequest{MessageID: "image-expired", Phone: "5511777777777"})
			require.ErrorIs(t, err, tc.err)
			require.Equal(t, tc.sends, calls)
			require.Len(t, f.uploaded, tc.sends-1)
		})
	}
}
