package usecase

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	db "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
)

func createBlastAttachment(t *testing.T, s *BlastService, ctx context.Context, req send.BlastRequest) (id, path string) {
	t.Helper()
	file, cleanup, err := utils.NewMultipartFile("file", "notice.txt", "text/plain", strings.NewReader("test"))
	require.NoError(t, err)
	t.Cleanup(cleanup)
	req.MessageType, req.Media = "file", file
	job, err := s.Create(ctx, req)
	require.NoError(t, err)
	stored, err := s.lookup(ctx, job.ID)
	require.NoError(t, err)
	var asset scheduledAsset
	require.NoError(t, json.Unmarshal([]byte(stored.AssetJSON), &asset))
	require.FileExists(t, asset.Path)
	return job.ID, asset.Path
}

func TestBlastStartupRemovesOnlyOrphanUploads(t *testing.T) {
	s, ctx, req := blastFixture(t, nil, 1)
	live, path := createBlastAttachment(t, s, ctx, req)
	_, err := s.Action(ctx, live, "pause")
	require.NoError(t, err)

	orphan, keyed := uuid.NewString(), strings.Repeat("a0", 32)
	mixed := filepath.Join(uuid.NewString(), uuid.NewString())
	unowned := []string{
		filepath.Join("annual-invoices", "january.csv"),
		filepath.Join("annual-invoices", uuid.NewString(), "attachment"),
		filepath.Join(uuid.NewString(), "backup", "attachment"),
		filepath.Join(uuid.NewString(), uuid.NewString(), "january.csv"),
		filepath.Join(mixed, "file-notes.csv"),
		filepath.Join(mixed, "attachment"),
	}
	for _, name := range append(unowned,
		filepath.Join(orphan, uuid.NewString(), "attachment"),
		filepath.Join(keyed, uuid.NewString(), "file-invoice.pdf"),
		filepath.Join(keyed, uuid.NewString(), "image-photo.jpeg"),
		filepath.Join(keyed, uuid.NewString(), "video-clip.mp4"),
	) {
		path := filepath.Join(s.root, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
		require.NoError(t, os.WriteFile(path, []byte("demo"), 0600))
	}
	worker, cancel := context.WithCancel(ctx)
	defer cancel()
	done, err := s.Start(worker)
	require.NoError(t, err)
	cancel()
	<-done

	require.NoDirExists(t, filepath.Join(s.root, orphan))
	require.NoDirExists(t, filepath.Join(s.root, keyed))
	require.FileExists(t, path)
	for _, path := range unowned {
		require.FileExists(t, filepath.Join(s.root, path))
	}
}

func TestBlastPurgeRemovesOnlyOwnedUploads(t *testing.T) {
	s, ctx, req := blastFixture(t, nil, 1)
	slot, _ := whatsapp.DeviceFromContext(ctx)
	s.manager = whatsapp.NewDeviceManager(nil, nil, s.repo.(db.IChatStorageRepository))
	s.manager.AddDevice(slot)
	id, path := createBlastAttachment(t, s, ctx, req)
	stored, err := s.Action(ctx, id, "pause")
	require.NoError(t, err)
	require.Equal(t, "paused", stored.Status)
	// An upload in progress for the same id owns a different generation.
	other := filepath.Join(s.root, id, uuid.NewString(), "attachment")
	require.NoError(t, os.MkdirAll(filepath.Dir(other), 0700))
	require.NoError(t, os.WriteFile(other, []byte("other"), 0600))
	slot.SetClient(nil)
	require.NoError(t, s.manager.PurgeDevice(ctx, slot.ID()))
	require.NoDirExists(t, filepath.Dir(path))
	require.FileExists(t, other)
}

func TestBlastRejectsTruncatedAttachmentBeforeSending(t *testing.T) {
	for _, size := range []int64{0, 3} {
		sender := &scheduleSendStub{sendFile: func(send.FileRequest) { t.Error("sent a truncated attachment") }}
		s, ctx, req := blastFixture(t, sender, 1)
		s.online = func(*whatsmeow.Client) bool { return true }
		id, path := createBlastAttachment(t, s, ctx, req)
		require.NoError(t, os.Truncate(path, size))
		s.runDue(ctx)
		s.writes.Wait()
		result, err := s.Get(ctx, id)
		require.NoError(t, err)
		require.Equal(t, 1, result.Failed)
		require.Equal(t, errBlastAttachment.Error(), result.LastError)
	}
}

func TestBlastAssetCleanupStaysWithinManagedRoot(t *testing.T) {
	t.Chdir(t.TempDir())
	cleanup := BlastAssetCleanup("storages")
	upload := uuid.NewString()
	root := filepath.Join("storages", "blasts")
	file := filepath.Join("outside", upload, "attachment")
	job, otherID := uuid.NewString(), uuid.NewString()
	other := filepath.Join(root, otherID, upload, "file-sample.txt")
	for _, path := range []string{file, other} {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
		require.NoError(t, os.WriteFile(path, []byte("keep"), 0600))
		asset, err := json.Marshal(scheduledAsset{Path: path})
		require.NoError(t, err)
		cleanup(job, string(asset))
		require.FileExists(t, path)
	}
	legacy, err := json.Marshal(scheduledAsset{Path: other})
	require.NoError(t, err)
	cleanup(otherID, string(legacy))
	require.NoDirExists(t, filepath.Dir(other))
	if err := os.Symlink(filepath.Join("..", "..", "outside"), filepath.Join(root, job)); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}
	asset, err := json.Marshal(scheduledAsset{Path: filepath.Join(root, job, upload, "attachment")})
	require.NoError(t, err)
	cleanup(job, string(asset))
	require.FileExists(t, file)

	// A generation and a file link can also point elsewhere inside the root.
	backup := filepath.Join(root, "backup", "attachment")
	require.NoError(t, os.MkdirAll(filepath.Dir(backup), 0700))
	require.NoError(t, os.WriteFile(backup, []byte("keep"), 0600))
	generation := filepath.Join(root, otherID, upload)
	link := filepath.Join(root, otherID, uuid.NewString(), "attachment")
	require.NoError(t, os.MkdirAll(filepath.Dir(link), 0700))
	require.NoError(t, os.Symlink(filepath.Join("..", "backup"), generation))
	require.NoError(t, os.Symlink(filepath.Join("..", "..", "backup", "attachment"), link))
	garbageCollectSendAssets(root, func() ([]string, error) { return nil, nil }, removeOrphanBlastAssets)
	require.FileExists(t, backup)
	require.FileExists(t, link)
	require.FileExists(t, filepath.Join(generation, "attachment"))
	require.FileExists(t, filepath.Join(root, job, upload, "attachment"))
}
