package mcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainMessage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/message"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/mediastore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubMessageService struct {
	domainMessage.IMessageUsecase
	voted      *domainMessage.PollVoteRequest
	reacted    *domainMessage.ReactionRequest
	updated    *domainMessage.UpdateMessageRequest
	revoked    *domainMessage.RevokeRequest
	deleted    *domainMessage.DeleteRequest
	marked     *domainMessage.MarkAsReadRequest
	played     *domainMessage.MarkAsPlayedRequest
	starred    *domainMessage.StarRequest
	pinned     *domainMessage.PinRequest
	downloaded *domainMessage.DownloadMediaRequest
	media      domainMessage.DownloadMediaResponse
}

func (s *stubMessageService) ReactMessage(_ context.Context, r domainMessage.ReactionRequest) (domainMessage.GenericResponse, error) {
	s.reacted = &r
	return domainMessage.GenericResponse{MessageID: r.MessageID}, nil
}
func (s *stubMessageService) UpdateMessage(_ context.Context, r domainMessage.UpdateMessageRequest) (domainMessage.GenericResponse, error) {
	s.updated = &r
	return domainMessage.GenericResponse{MessageID: r.MessageID}, nil
}
func (s *stubMessageService) RevokeMessage(_ context.Context, r domainMessage.RevokeRequest) (domainMessage.GenericResponse, error) {
	s.revoked = &r
	return domainMessage.GenericResponse{MessageID: r.MessageID}, nil
}
func (s *stubMessageService) DeleteMessage(_ context.Context, r domainMessage.DeleteRequest) error {
	s.deleted = &r
	return nil
}
func (s *stubMessageService) MarkAsRead(_ context.Context, r domainMessage.MarkAsReadRequest) (domainMessage.GenericResponse, error) {
	s.marked = &r
	return domainMessage.GenericResponse{MessageID: r.MessageID}, nil
}
func (s *stubMessageService) MarkAsPlayed(_ context.Context, r domainMessage.MarkAsPlayedRequest) (domainMessage.GenericResponse, error) {
	s.played = &r
	return domainMessage.GenericResponse{MessageID: r.MessageID}, nil
}
func (s *stubMessageService) StarMessage(_ context.Context, r domainMessage.StarRequest) error {
	s.starred = &r
	return nil
}
func (s *stubMessageService) PinMessage(_ context.Context, r domainMessage.PinRequest) (domainMessage.GenericResponse, error) {
	s.pinned = &r
	return domainMessage.GenericResponse{MessageID: r.MessageID}, nil
}
func (s *stubMessageService) DownloadMedia(_ context.Context, r domainMessage.DownloadMediaRequest) (domainMessage.DownloadMediaResponse, error) {
	s.downloaded = &r
	return s.media, nil
}

func (s *stubMessageService) PollVote(_ context.Context, r domainMessage.PollVoteRequest) (domainMessage.GenericResponse, error) {
	s.voted = &r
	return domainMessage.GenericResponse{MessageID: "V1"}, nil
}

func TestHandleMessageDispatch(t *testing.T) {
	base := map[string]any{"phone": "628", "message_id": "M1"}
	withAction := func(action string, extra map[string]any) map[string]any {
		m := map[string]any{"action": action}
		for k, v := range base {
			m[k] = v
		}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}

	t.Run("vote requires an explicit selection", func(t *testing.T) {
		svc := &stubMessageService{}
		h := InitMcpMessage(svc, &stubResolver{})
		for _, options := range []any{nil, []any{1}, "Lunch"} {
			res, err := h.handleMessage(deviceCtx(), callReq(withAction("poll_vote", map[string]any{"options": options})))
			require.NoError(t, err)
			require.True(t, res.IsError)
			require.Nil(t, svc.voted)
		}
		_, err := h.handleMessage(deviceCtx(), callReq(withAction("poll_vote", map[string]any{"options": []any{}})))
		require.NoError(t, err)
		require.Equal(t, &domainMessage.PollVoteRequest{Phone: "628@s.whatsapp.net", MessageID: "M1", Options: []string{}}, svc.voted)
	})

	t.Run("react", func(t *testing.T) {
		svc := &stubMessageService{}
		h := InitMcpMessage(svc, &stubResolver{})
		_, err := h.handleMessage(deviceCtx(), callReq(withAction("react", map[string]any{"emoji": "👍"})))
		require.NoError(t, err)
		require.NotNil(t, svc.reacted)
		assert.Equal(t, "👍", svc.reacted.Emoji)
	})

	t.Run("edit", func(t *testing.T) {
		svc := &stubMessageService{}
		h := InitMcpMessage(svc, &stubResolver{})
		_, err := h.handleMessage(deviceCtx(), callReq(withAction("edit", map[string]any{"message": "new"})))
		require.NoError(t, err)
		require.NotNil(t, svc.updated)
		assert.Equal(t, "new", svc.updated.Message)
	})

	t.Run("edit with link", func(t *testing.T) {
		svc := &stubMessageService{}
		h := InitMcpMessage(svc, &stubResolver{})
		_, err := h.handleMessage(deviceCtx(), callReq(withAction("edit", map[string]any{"message": "new", "link": "https://example.com"})))
		require.NoError(t, err)
		require.NotNil(t, svc.updated)
		assert.Equal(t, "new", svc.updated.Message)
		assert.Equal(t, "https://example.com", svc.updated.Link)
	})

	t.Run("edit with media_type", func(t *testing.T) {
		svc := &stubMessageService{}
		h := InitMcpMessage(svc, &stubResolver{})
		_, err := h.handleMessage(deviceCtx(), callReq(withAction("edit", map[string]any{"message": "new caption", "media_type": "image"})))
		require.NoError(t, err)
		require.NotNil(t, svc.updated)
		assert.Equal(t, "new caption", svc.updated.Message)
		assert.Equal(t, "image", svc.updated.MediaType)
	})

	t.Run("revoke", func(t *testing.T) {
		svc := &stubMessageService{}
		h := InitMcpMessage(svc, &stubResolver{})
		_, err := h.handleMessage(deviceCtx(), callReq(withAction("revoke", nil)))
		require.NoError(t, err)
		require.NotNil(t, svc.revoked)
		assert.False(t, svc.revoked.AsGroupStatus)

		_, err = h.handleMessage(deviceCtx(), callReq(withAction("revoke", map[string]any{"as_group_status": true})))
		require.NoError(t, err)
		assert.True(t, svc.revoked.AsGroupStatus)
	})

	t.Run("delete", func(t *testing.T) {
		svc := &stubMessageService{}
		h := InitMcpMessage(svc, &stubResolver{})
		_, err := h.handleMessage(deviceCtx(), callReq(withAction("delete", nil)))
		require.NoError(t, err)
		require.NotNil(t, svc.deleted)
	})

	t.Run("mark_read", func(t *testing.T) {
		svc := &stubMessageService{}
		h := InitMcpMessage(svc, &stubResolver{})
		_, err := h.handleMessage(deviceCtx(), callReq(withAction("mark_read", nil)))
		require.NoError(t, err)
		require.NotNil(t, svc.marked)
	})

	t.Run("mark_played", func(t *testing.T) {
		svc := &stubMessageService{}
		h := InitMcpMessage(svc, &stubResolver{})
		_, err := h.handleMessage(deviceCtx(), callReq(withAction("mark_played", nil)))
		require.NoError(t, err)
		require.NotNil(t, svc.played)
	})

	t.Run("star and unstar", func(t *testing.T) {
		svc := &stubMessageService{}
		h := InitMcpMessage(svc, &stubResolver{})
		_, err := h.handleMessage(deviceCtx(), callReq(withAction("star", nil)))
		require.NoError(t, err)
		require.NotNil(t, svc.starred)
		assert.True(t, svc.starred.IsStarred)

		_, err = h.handleMessage(deviceCtx(), callReq(withAction("unstar", nil)))
		require.NoError(t, err)
		assert.False(t, svc.starred.IsStarred)
	})

	t.Run("pin and unpin", func(t *testing.T) {
		svc := &stubMessageService{}
		h := InitMcpMessage(svc, &stubResolver{})
		// Keep the wire order: a second case-insensitive decode would let
		// the trailing aliases override the validated fields.
		req := callReq(nil)
		require.NoError(t, json.Unmarshal([]byte(`{"arguments":{
			"action":"pin","phone":"628","message_id":"M1","duration":86400,
			"MESSAGE_ID":"other","DURATION":604800
		}}`), &req.Params))
		_, err := h.handleMessage(deviceCtx(), req)
		require.NoError(t, err)
		require.NotNil(t, svc.pinned)
		assert.True(t, svc.pinned.IsPinned)
		assert.Equal(t, "M1", svc.pinned.MessageID)
		assert.Equal(t, "628@s.whatsapp.net", svc.pinned.Phone)
		require.NotNil(t, svc.pinned.Duration)
		assert.Equal(t, domainMessage.PinDuration24Hours, *svc.pinned.Duration)

		_, err = h.handleMessage(deviceCtx(), callReq(withAction("unpin", nil)))
		require.NoError(t, err)
		assert.False(t, svc.pinned.IsPinned)
		assert.Nil(t, svc.pinned.Duration)

		svc.pinned = nil
		result, err := h.handleMessage(deviceCtx(), callReq(withAction("pin", map[string]any{"duration": 86400.5})))
		require.NoError(t, err)
		require.True(t, result.IsError)
		require.Nil(t, svc.pinned)
	})
}

func TestS3InlineMedia(t *testing.T) {
	t.Chdir(t.TempDir())
	previous := mediastore.Remote
	t.Cleanup(func() { mediastore.Remote = previous })
	data := []byte("\x89PNG\r\n\x1a\nimage")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/bucket/gowa/media/123/photo.png", r.URL.Path)
		http.ServeContent(w, r, "photo.png", time.Time{}, bytes.NewReader(data))
	}))
	defer server.Close()
	remote, err := mediastore.NewS3(mediastore.S3Config{
		Endpoint: server.URL, Bucket: "bucket", AccessKeyID: "id", SecretAccessKey: "secret", ForcePathStyle: true,
	})
	require.NoError(t, err)
	mediastore.Remote = remote
	svc := &stubMessageService{media: domainMessage.DownloadMediaResponse{
		MediaType: "image", Filename: "photo.png", FilePath: "statics/media/123/photo.png",
	}}
	h := InitMcpMessage(svc, &stubResolver{})
	ctx := context.WithValue(deviceCtx(), inlineMediaAuthKey{}, true)
	res, err := h.handleMessage(ctx, callReq(map[string]any{
		"action": "download_media", "phone": "628", "message_id": "M1", "return": "content",
	}))
	require.NoError(t, err)
	require.False(t, res.IsError, resultText(t, res))
	wire, err := json.Marshal(res)
	require.NoError(t, err)
	require.Contains(t, string(wire), base64.StdEncoding.EncodeToString(data))
	require.NotContains(t, string(wire), "statics/")
	require.NotContains(t, string(wire), server.URL)
}

func TestDownloadMediaResult(t *testing.T) {
	previous := config.PathMedia
	config.PathMedia = t.TempDir()
	t.Cleanup(func() { config.PathMedia = previous })

	path := filepath.Join(config.PathMedia, "download")
	svc := &stubMessageService{media: domainMessage.DownloadMediaResponse{Filename: "download", FilePath: path, Status: "Media downloaded successfully to " + path}}
	h := InitMcpMessage(svc, &stubResolver{})
	args := map[string]any{"action": "download_media", "phone": "628", "message_id": "M1"}

	// Legacy callers receive a path without the handler having to open the file.
	for _, mode := range []string{"", "path"} {
		if mode != "" {
			args["return"] = mode
		}
		res, err := h.handleMessage(deviceCtx(), callReq(args))
		require.NoError(t, err)
		require.False(t, res.IsError)
		require.Len(t, res.Content, 1)
		require.Contains(t, resultText(t, res), path)
		require.Equal(t, svc.media, res.StructuredContent)
	}

	args["return"] = "content"
	svc.downloaded = nil
	res, err := h.handleMessage(deviceCtx(), callReq(args))
	require.NoError(t, err)
	require.True(t, res.IsError)
	require.Nil(t, svc.downloaded)
	authCtx := context.WithValue(deviceCtx(), inlineMediaAuthKey{}, true)
	for _, tc := range []struct{ media, block, storedMIME, mime, data string }{
		{"image", "image", "image/jpeg", "image/png", "\x89PNG\r\n\x1a\nimage"},
		{"audio", "audio", "audio/ogg", "audio/ogg", "OggS\x00audio"},
		{"document", "resource", "application/pdf", "application/pdf", "%PDF-1.7\ndocument"},
	} {
		t.Run(tc.media, func(t *testing.T) {
			svc.media.MediaType = tc.media
			svc.media.MIMEType = tc.storedMIME
			require.NoError(t, os.WriteFile(path, []byte(tc.data), 0600))
			res, err := h.handleMessage(authCtx, callReq(args))
			require.NoError(t, err)
			require.False(t, res.IsError, resultText(t, res))
			require.Equal(t, &domainMessage.DownloadMediaRequest{MessageID: "M1", Phone: "628@s.whatsapp.net", Inline: true}, svc.downloaded)
			require.Len(t, res.Content, 2)
			require.NotEmpty(t, resultText(t, res))
			require.NotNil(t, res.StructuredContent)

			encoded := base64.StdEncoding.EncodeToString([]byte(tc.data))
			wire, err := json.Marshal(res)
			require.NoError(t, err)
			require.NotContains(t, string(wire), path)
			require.Equal(t, 1, bytes.Count(wire, []byte(encoded)), "media bytes must appear exactly once")
			var result struct{ Content []map[string]any }
			require.NoError(t, json.Unmarshal(wire, &result))
			block := result.Content[1]
			require.Equal(t, tc.block, block["type"])
			payloadKey := "data"
			if tc.block == "resource" {
				resource, ok := block["resource"].(map[string]any)
				require.True(t, ok)
				require.NotEmpty(t, resource["uri"])
				block, payloadKey = resource, "blob"
			}
			require.Equal(t, tc.mime, block["mimeType"])
			require.Equal(t, encoded, block[payloadKey])
		})
	}

	t.Run("size limit uses the actual file", func(t *testing.T) {
		require.NoError(t, os.WriteFile(path, nil, 0600))
		require.NoError(t, os.Truncate(path, (5<<20)+1))
		svc.media.MediaType, svc.media.MIMEType, svc.media.FileSize = "document", "application/pdf", 1
		res, err := h.handleMessage(authCtx, callReq(args))
		require.NoError(t, err)
		require.True(t, res.IsError)
		require.Len(t, res.Content, 1)
		require.Contains(t, resultText(t, res), "document is 5242881 bytes")
	})

	t.Run("file outside the media directory", func(t *testing.T) {
		svc.media = domainMessage.DownloadMediaResponse{
			FilePath: filepath.Join(t.TempDir(), "outside.pdf"), MediaType: "document", MIMEType: "application/pdf",
		}
		require.NoError(t, os.WriteFile(svc.media.FilePath, []byte("%PDF-1.7"), 0600))
		res, err := h.handleMessage(authCtx, callReq(args))
		require.NoError(t, err)
		require.True(t, res.IsError)
		require.Len(t, res.Content, 1)
	})

	t.Run("invalid requests never download", func(t *testing.T) {
		svc.downloaded = nil
		res, err := h.handleMessage(t.Context(), callReq(args))
		require.NoError(t, err)
		require.True(t, res.IsError)
		require.Nil(t, svc.downloaded)

		args["return"] = "unsupported"
		res, err = h.handleMessage(authCtx, callReq(args))
		require.NoError(t, err)
		require.True(t, res.IsError)
		require.Nil(t, svc.downloaded)
	})
}
