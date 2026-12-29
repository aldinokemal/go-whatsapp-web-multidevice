package usecase

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	db "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

func TestBlastRejectsUnusableSharedMedia(t *testing.T) {
	for _, tc := range []struct{ kind, mime string }{{"image", "image/png"}, {"video", "video/mp4"}} {
		t.Run(tc.kind, func(t *testing.T) {
			s, ctx, req := blastFixture(t, nil, 3)
			f, cleanup, err := utils.NewMultipartFile(tc.kind, "sample", tc.mime, strings.NewReader("corrupt"))
			require.NoError(t, err)
			t.Cleanup(cleanup)
			req.MessageType, req.Media = tc.kind, f
			_, err = s.Preview(ctx, req)
			if _, ffmpegErr := mediaToolPath(defaultFFmpeg, sendFFmpegPathEnv); tc.kind == "video" && ffmpegErr != nil {
				require.ErrorContains(t, err, "ffmpeg not installed")
			} else {
				require.ErrorAs(t, err, new(pkgError.ValidationError))
			}
			_, err = s.Create(ctx, req)
			require.Error(t, err)
			page, err := s.List(ctx, send.BlastFilter{})
			require.NoError(t, err)
			require.Empty(t, page.Data)
			require.NoDirExists(t, s.root)
		})
	}
}

func TestBlastAttachmentDoesNotDependOnClientFilename(t *testing.T) {
	withSendItemsDir(t)
	var jpg, pngData bytes.Buffer
	src := image.NewRGBA(image.Rect(0, 0, 4, 3))
	require.NoError(t, jpeg.Encode(&jpg, src, nil))
	require.NoError(t, png.Encode(&pngData, src))
	for _, tc := range []struct {
		kind, filename, mime string
		data                 []byte
	}{
		{"image", "photo.jfif", "image/jpeg", jpg.Bytes()},
		{"image", "photo", "image/png", pngData.Bytes()},
		{"image", strings.Repeat("a", 225) + ".png", "image/png", pngData.Bytes()},
		{"file", strings.Repeat("b", 247) + ".txt", "text/plain", []byte("original")},
		{"video", "clip", "video/x-matroska", nil},
	} {
		t.Run(tc.filename, func(t *testing.T) {
			if tc.kind == "video" {
				tc.data = testVideoClip(t, "mpeg4", "matroska")
			}
			s, ctx, req := blastFixture(t, nil, 1)
			s.online = func(*whatsmeow.Client) bool { return true }
			sender := NewSendService(s.repo.(db.IChatStorageRepository))
			s.base = sender
			sender.validateRecipient = func(_ *whatsmeow.Client, phone string) (types.JID, error) {
				return utils.ParseJID(phone)
			}
			var uploaded []byte
			sender.uploadMediaFn = func(_ context.Context, _ *whatsmeow.Client, _ whatsmeow.MediaType, data []byte, _ types.JID) (whatsmeow.UploadResponse, error) {
				uploaded = data
				return whatsmeow.UploadResponse{DirectPath: "/media"}, nil
			}
			var sent *waE2E.Message
			sender.sendMessage = func(_ *whatsmeow.Client, _ context.Context, _ types.JID, msg *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
				sent = msg
				return whatsmeow.SendResponse{ID: extra[0].ID, Timestamp: scheduleTestNow}, nil
			}
			file, cleanup, err := utils.NewMultipartFile(tc.kind, tc.filename, tc.mime, bytes.NewReader(tc.data))
			require.NoError(t, err)
			t.Cleanup(cleanup)
			req.MessageType, req.Media = tc.kind, file
			p, err := s.Preview(ctx, req)
			require.NoError(t, err)
			_, err = s.Create(ctx, req)
			require.NoError(t, err)
			s.runDue(t.Context())
			s.writes.Wait()
			sender.Wait()
			require.NotNil(t, sent)
			switch tc.kind {
			case "video":
				video := sent.GetVideoMessage()
				require.Equal(t, tc.data, uploaded)
				require.Equal(t, tc.mime, video.GetMimetype())
				require.Equal(t, p.Previews[0].Message, video.GetCaption())
				require.Equal(t, "/media", video.GetDirectPath())
				_, err = jpeg.Decode(bytes.NewReader(video.GetJPEGThumbnail()))
				require.NoError(t, err)
				require.Nil(t, video.ThumbnailDirectPath)
				require.Nil(t, video.ThumbnailSHA256)
				require.Nil(t, video.ThumbnailEncSHA256)
			case "file":
				require.Equal(t, tc.data, uploaded)
				require.Equal(t, tc.filename, sent.GetDocumentMessage().GetFileName())
				require.Equal(t, p.Previews[0].Message, sent.GetDocumentMessage().GetCaption())
			case "image":
				require.Equal(t, tc.mime, http.DetectContentType(uploaded))
				require.Equal(t, p.Previews[0].Message, sent.GetImageMessage().GetCaption())
			}
		})
	}
}

func TestBlastUploadsSharedAttachmentOnce(t *testing.T) {
	withSendItemsDir(t)
	s, ctx, req := blastFixture(t, nil, 3)
	s.online = func(*whatsmeow.Client) bool { return true }
	now := scheduleTestNow
	s.now = func() time.Time { return now }
	sender := NewSendService(s.repo.(db.IChatStorageRepository))
	s.base = sender
	sender.validateRecipient = func(_ *whatsmeow.Client, phone string) (types.JID, error) { return utils.ParseJID(phone) }
	uploads := 0
	sender.uploadMediaFn = func(context.Context, *whatsmeow.Client, whatsmeow.MediaType, []byte, types.JID) (whatsmeow.UploadResponse, error) {
		uploads++
		return whatsmeow.UploadResponse{DirectPath: fmt.Sprintf("/media/%d", uploads)}, nil
	}
	var paths, captions []string
	sender.sendMessage = func(_ *whatsmeow.Client, _ context.Context, _ types.JID, msg *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		paths = append(paths, msg.GetDocumentMessage().GetDirectPath())
		captions = append(captions, msg.GetDocumentMessage().GetCaption())
		return whatsmeow.SendResponse{ID: extra[0].ID, Timestamp: now}, nil
	}
	send := func(name, contents string) {
		file, cleanup, err := utils.NewMultipartFile("file", "notes.txt", "text/plain", strings.NewReader(contents))
		require.NoError(t, err)
		t.Cleanup(cleanup)
		req.Name, req.MessageType, req.Media = name, "file", file
		_, err = s.Create(ctx, req)
		require.NoError(t, err)
		for range 3 {
			s.runDue(t.Context())
			s.writes.Wait()
			sender.Wait()
			now = now.Add(time.Minute)
		}
	}

	send("first", "same bytes")
	slot, _ := whatsapp.DeviceFromContext(ctx)
	_, cached := s.uploads.Load(slot)
	require.False(t, cached, "completed blast should release the upload")
	require.Equal(t, []string{"Hi Person 1", "Hi Person 2", "Hi Person 3"}, captions)
	require.Equal(t, []string{"/media/1", "/media/1", "/media/1"}, paths)

	// Another blast has its own stored asset, so even equal bytes upload again.
	send("second", "same bytes")
	require.Equal(t, []string{"/media/2", "/media/2", "/media/2"}, paths[3:])

	send("third", "other bytes")
	require.Equal(t, []string{"/media/3", "/media/3", "/media/3"}, paths[6:])
}

func TestBlastUploadLifetime(t *testing.T) {
	for _, action := range []string{"text", "cancel", "expire", "purge", "logout", "re-pair"} {
		t.Run(action, func(t *testing.T) {
			s, ctx, req := blastFixture(t, &blastMediaFake{}, 2)
			slot, _ := whatsapp.DeviceFromContext(ctx)
			s.online = func(*whatsmeow.Client) bool { return true }
			if action == "text" {
				s.base = blastFake{send: func(context.Context, send.MessageRequest) error { return nil }}
				_, err := s.Create(ctx, req)
				require.NoError(t, err)
				s.runDue(ctx)
				s.writes.Wait()
				_, cached := s.uploads.Load(slot)
				require.False(t, cached)
				return
			}

			id, _ := createBlastAttachment(t, s, ctx, req)
			s.runDue(ctx)
			s.writes.Wait()
			_, cached := s.uploads.Load(slot)
			require.True(t, cached)
			switch action {
			case "cancel":
				_, err := s.Action(ctx, id, "cancel")
				require.NoError(t, err)
			case "expire":
				_, err := s.Action(ctx, id, "pause")
				require.NoError(t, err)
				s.now = func() time.Time { return scheduleTestNow.Add(24 * time.Hour) }
			case "logout":
				slot.SetClient(nil)
			case "purge":
				slot.SetClient(nil)
				require.NoError(t, s.manager.PurgeDevice(ctx, slot.ID()))
			case "re-pair":
				jid := types.NewJID("15559999999", types.DefaultUserServer)
				slot.SetClient(&whatsmeow.Client{Store: &store.Device{ID: &jid}})
			}
			s.runDue(ctx)
			s.writes.Wait()
			_, cached = s.uploads.Load(slot)
			require.False(t, cached)
		})
	}
}

// failingBlastReads fails status reads without affecting claims or writes.
type failingBlastReads struct {
	db.BlastRepository
	fail bool
}

func (r *failingBlastReads) GetBlast(deviceID, id string) (*db.Blast, error) {
	if r.fail {
		return nil, errors.New("read failed")
	}
	return r.BlastRepository.GetBlast(deviceID, id)
}

func (r *failingBlastReads) ChangeBlastStatus(deviceID, id, action string) (bool, error) {
	changed, err := r.BlastRepository.ChangeBlastStatus(deviceID, id, action)
	r.fail = action == "cancel"
	return changed, err
}

func (r *failingBlastReads) FinishBlastRecipient(deviceID, id, messageID, status, reason string, at time.Time) error {
	r.fail = true
	return r.BlastRepository.FinishBlastRecipient(deviceID, id, messageID, status, reason, at)
}

func TestBlastUploadIsReleasedWhenCleanupReadFails(t *testing.T) {
	for _, action := range []string{"cancel", "deliver"} {
		t.Run(action, func(t *testing.T) {
			s, ctx, req := blastFixture(t, &blastMediaFake{}, 2)
			s.online = func(*whatsmeow.Client) bool { return true }
			slot, _ := whatsapp.DeviceFromContext(ctx)
			id, _ := createBlastAttachment(t, s, ctx, req)
			repo := &failingBlastReads{BlastRepository: s.repo}
			if action == "deliver" {
				s.repo = repo
			}
			s.runDue(ctx)
			s.writes.Wait()
			if action == "cancel" {
				_, cached := s.uploads.Load(slot)
				require.True(t, cached)
				s.repo = repo
				_, err := s.Action(ctx, id, "cancel")
				require.ErrorContains(t, err, "read failed")
			}
			require.True(t, repo.fail)
			_, cached := s.uploads.Load(slot)
			require.False(t, cached)
		})
	}
}

func TestBlastUploadIsNotReusedAfterPairingTheSameNumberAgain(t *testing.T) {
	s, ctx, req := blastFixture(t, &blastMediaFake{}, 2)
	s.online = func(*whatsmeow.Client) bool { return true }
	slot, _ := whatsapp.DeviceFromContext(ctx)
	pair := func(companion uint16) {
		jid := types.JID{User: "15550000000", Device: companion, Server: types.DefaultUserServer}
		slot.SetClient(&whatsmeow.Client{Store: &store.Device{ID: &jid}})
	}
	pair(1)
	createBlastAttachment(t, s, ctx, req)
	s.runDue(ctx)
	s.writes.Wait()
	first, cached := s.uploads.Load(slot)
	require.True(t, cached)

	pair(1)                                                              // Reconnecting the same companion keeps the upload.
	s.now = func() time.Time { return scheduleTestNow.Add(time.Second) } // before the next recipient is due
	s.runDue(ctx)
	s.writes.Wait()
	kept, _ := s.uploads.Load(slot)
	require.Same(t, first, kept)

	pair(2)
	s.runDue(ctx)
	s.writes.Wait()
	_, cached = s.uploads.Load(slot)
	require.False(t, cached)
}

func TestBlastStorageFailureOmitsPrivatePaths(t *testing.T) {
	s, ctx, req := blastFixture(t, nil, 1)
	require.NoError(t, os.WriteFile(s.root, nil, 0600))
	file, cleanup, err := utils.NewMultipartFile("file", "private.txt", "text/plain", strings.NewReader("contents"))
	require.NoError(t, err)
	t.Cleanup(cleanup)
	req.MessageType, req.Media = "file", file
	_, err = s.Create(ctx, req)
	require.ErrorAs(t, err, new(pkgError.InternalServerError))
	require.NotContains(t, err.Error(), s.root)
	require.NotContains(t, err.Error(), file.Filename)
}
