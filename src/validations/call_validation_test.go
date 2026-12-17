package validations

import (
	"mime/multipart"
	"testing"

	domainCall "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/call"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateCallMedia(t *testing.T) {
	req := domainCall.MediaRequest{CallID: "one", Action: "start_recording"}
	require.Error(t, ValidateCallMedia(t.Context(), req))
	req.Consent = true
	require.NoError(t, ValidateCallMedia(t.Context(), req))
	req.Action = "play"
	require.Error(t, ValidateCallMedia(t.Context(), req))
	req.Audio = &multipart.FileHeader{Size: (8 << 20) + 1}
	require.Error(t, ValidateCallMedia(t.Context(), req))
	req.Audio.Size = 1024
	require.NoError(t, ValidateCallMedia(t.Context(), req))
	req.Action = "unknown"
	require.Error(t, ValidateCallMedia(t.Context(), req))
}

func TestValidateListCallLogs(t *testing.T) {
	tests := []struct {
		name      string
		request   domainCall.ListCallLogsRequest
		wantLimit int
		wantErr   error
	}{
		{"valid", domainCall.ListCallLogsRequest{Limit: 25}, 25, nil},
		{"default limit", domainCall.ListCallLogsRequest{}, 25, nil},
		{"max limit with chat filter", domainCall.ListCallLogsRequest{Limit: 100, Offset: 50, ChatJID: "6289685028129@s.whatsapp.net"}, 100, nil},
		{"limit too high", domainCall.ListCallLogsRequest{Limit: 101}, 101, pkgError.ValidationError("limit: must be no greater than 100.")},
		{"negative limit", domainCall.ListCallLogsRequest{Limit: -1}, -1, pkgError.ValidationError("limit: must be no less than 1.")},
		{"negative offset", domainCall.ListCallLogsRequest{Limit: 25, Offset: -1}, 25, pkgError.ValidationError("offset: must be no less than 0.")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateListCallLogs(t.Context(), &tt.request)
			assert.Equal(t, tt.wantErr, err)
			assert.Equal(t, tt.wantLimit, tt.request.Limit)
		})
	}
}

func TestValidateStartCall(t *testing.T) {
	for _, target := range []string{"15550000001", "+628123456789", "15550000001@s.whatsapp.net", "123456789012345@lid"} {
		require.NoError(t, ValidateStartCall(t.Context(), domainCall.StartCallRequest{Target: target}))
	}
	for _, target := range []string{"", "0812345", "12345:2@s.whatsapp.net", "12345@g.us", "status@broadcast", "12345@newsletter", "12345@lid@lid", "12345\n", "../file", "1234567890123456"} {
		require.ErrorAs(t, ValidateStartCall(t.Context(), domainCall.StartCallRequest{Target: target}), new(pkgError.ValidationError), target)
	}
}

func TestVideoOptions(t *testing.T) {
	for _, tc := range []struct{ browser, tone, valid bool }{{true, false, true}, {false, false, false}, {true, true, false}, {false, true, false}} {
		a := domainCall.StartCallRequest{Target: "15550000001", Video: true, BrowserAudio: tc.browser, TestTone: tc.tone}
		b := domainCall.AnswerCallRequest{CallID: "one", Video: true, BrowserAudio: tc.browser, TestTone: tc.tone}
		require.Equal(t, tc.valid, ValidateStartCall(t.Context(), a) == nil)
		require.Equal(t, tc.valid, ValidateAnswerCall(t.Context(), b) == nil)
	}
}
