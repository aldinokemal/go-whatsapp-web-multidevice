package voip

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/voip/wire"
	"github.com/stretchr/testify/require"
)

// The fixture executable uses only the public wire contract.
func TestMain(m *testing.M) {
	if strings.HasPrefix(filepath.Base(os.Args[0]), "gowa-voip-") {
		version := pinnedVersion
		if strings.Contains(os.Args[0], "fallback-version") {
			version = "0.0.9"
		}
		wire.Write(os.Stdout, wire.Message{Op: "hello", Version: version, Protocol: wire.Protocol})
		for {
			msg, err := wire.Read(os.Stdin)
			if err != nil {
				os.Exit(0)
			}
			if msg.Op != "ping" {
				os.Exit(4)
			}
			wire.Write(os.Stdout, wire.Message{Op: "pong"})
		}
	}
	os.Exit(m.Run())
}

func fixture(t *testing.T) (*loader, ed25519.PrivateKey, map[string][]byte) {
	t.Helper()
	key, priv, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	file, err := os.Executable()
	require.NoError(t, err)
	bin, err := os.ReadFile(file)
	require.NoError(t, err)
	hash := sha256.Sum256(bin)
	data, err := json.Marshal(manifest{Version: pinnedVersion, Protocol: wire.Protocol, OS: runtime.GOOS, Arch: runtime.GOARCH, SHA256: hex.EncodeToString(hash[:])})
	require.NoError(t, err)
	name := assetName()
	return &loader{root: t.TempDir(), key: key}, priv, map[string][]byte{name: bin, name + ".json": data, name + ".sig": ed25519.Sign(priv, data)}
}

func TestCacheIntegrityAndCompatibility(t *testing.T) {
	l, priv, artifacts := fixture(t)
	path := filepath.Join(l.root, assetName())
	l.override = path
	for name, data := range artifacts {
		require.NoError(t, os.WriteFile(filepath.Join(l.root, name), data, 0600))
	}
	ctx := t.Context()
	_, v, err := l.install(ctx)
	require.NoError(t, err)
	require.Equal(t, pinnedVersion, v)
	require.NoError(t, os.WriteFile(path, []byte("corrupt"), 0600))
	_, _, err = l.install(ctx)
	require.ErrorIs(t, err, errInvalid)
	require.NoError(t, os.WriteFile(path+".sig", make([]byte, 64), 0600))
	_, _, err = l.install(ctx)
	require.ErrorIs(t, err, errInvalid)
	var m manifest
	require.NoError(t, json.Unmarshal(artifacts[assetName()+".json"], &m))
	m.Protocol++
	data, _ := json.Marshal(m)
	require.NoError(t, os.WriteFile(path+".json", data, 0600))
	require.NoError(t, os.WriteFile(path+".sig", ed25519.Sign(priv, data), 0600))
	_, _, err = l.install(ctx)
	require.ErrorIs(t, err, errProtocol)
	require.NoError(t, os.Remove(path+".json"))
	_, _, err = l.install(ctx)
	require.ErrorIs(t, err, os.ErrNotExist)
	_, err = limited(strings.NewReader("overflow"), 4)
	require.ErrorIs(t, err, errInvalid)
}

func TestConcurrentInstallAndOfflineRestart(t *testing.T) {
	l, _, artifacts := fixture(t)
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		file := strings.TrimPrefix(r.URL.Path, "/v"+pinnedVersion+"/")
		data, ok := artifacts[file]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	}))
	t.Cleanup(srv.Close)
	l.base = srv.URL
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			_, _, err := l.install(t.Context())
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	require.EqualValues(t, 3, requests.Load())
	srv.Close()
	path, v, err := l.install(t.Context())
	require.NoError(t, err)
	p, _, err := l.run(t.Context(), path, v)
	require.NoError(t, err)
	require.NoError(t, p.Send(wire.Message{Op: "crash"}))
	<-p.done
	require.Error(t, p.Send(wire.Message{Op: "ping"}))
	require.NoError(t, os.Rename(filepath.Dir(path), filepath.Join(l.root, "missing")))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, _, err = l.install(ctx)
	require.Error(t, err)
}

func TestBadHandshake(t *testing.T) {
	l, _, files := fixture(t)
	path := filepath.Join(l.root, assetName())
	require.NoError(t, os.WriteFile(path, files[assetName()], 0700))
	_, err := launch(t.Context(), path, "9.0.0")
	require.ErrorIs(t, err, errProtocol)
}

func TestDockerBundle(t *testing.T) {
	l, _, files := fixture(t)
	files["THIRD_PARTY_NOTICES.txt"] = []byte("notice")
	files["unrelated.go"] = []byte("must not be bundled")
	source := t.TempDir()
	for name, data := range files {
		require.NoError(t, os.WriteFile(filepath.Join(source, name), data, 0600))
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		file, ok := strings.CutPrefix(r.URL.Path, "/v"+pinnedVersion+"/")
		if !ok || files[file] == nil {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(files[file])
	}))
	defer srv.Close()
	l.base = srv.URL
	for _, src := range []string{"", source} {
		dir := filepath.Join(t.TempDir(), "bundle")
		require.NoError(t, l.bundle(t.Context(), src, dir))
		items, err := os.ReadDir(dir)
		require.NoError(t, err)
		require.Len(t, items, 4)
		require.FileExists(t, filepath.Join(dir, "THIRD_PARTY_NOTICES.txt"))
		_, _, err = l.verify(filepath.Join(dir, "worker"), pinnedVersion)
		require.NoError(t, err)
	}
	require.NoError(t, os.WriteFile(filepath.Join(source, assetName()), []byte("wrong"), 0600))
	require.ErrorIs(t, l.bundle(t.Context(), source, filepath.Join(t.TempDir(), "bad")), errInvalid)
}

func TestVerifiedFallbackAndFailedDownload(t *testing.T) {
	l, priv, files := fixture(t)
	l.root = filepath.Join(l.root, "fallback-version")
	previous := "0.0.9"
	name := assetName()
	var m manifest
	require.NoError(t, json.Unmarshal(files[name+".json"], &m))
	m.Version = previous
	data, _ := json.Marshal(m)
	dir := filepath.Join(l.root, previous)
	require.NoError(t, os.MkdirAll(dir, 0700))
	path := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(path, files[name], 0600))
	require.NoError(t, os.WriteFile(path+".json", data, 0600))
	require.NoError(t, os.WriteFile(path+".sig", ed25519.Sign(priv, data), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(l.root, "last-good"), []byte(previous), 0600))
	got, v, err := l.install(t.Context())
	require.NoError(t, err)
	require.Equal(t, previous, v)
	require.Equal(t, path, got)
	require.NoError(t, os.WriteFile(path, []byte("changed"), 0600))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	defer srv.Close()
	l.base = srv.URL
	l.prepare(t.Context())
	require.Equal(t, "unavailable", l.info.State)
	require.False(t, l.info.Available)
	require.NoDirExists(t, filepath.Join(l.root, pinnedVersion))
}

func TestVideoDoesNotDisruptVoice(t *testing.T) {
	s := Info{State: "checking", Available: true, Video: true}
	require.False(t, s.VideoAvailable())
	s.State = "available"
	require.True(t, s.VideoAvailable())
	p := &Process{commands: make(chan wire.Message, 16), video: true, stop: make(chan struct{})}
	require.NoError(t, p.Send(wire.Message{Op: "pcm"}))
	require.NoError(t, p.Send(wire.Message{Op: "ping"}))
	require.ErrorIs(t, p.Send(wire.Message{Op: "video", Frame: []byte{0, 0, 0, 1, 0x65, 2}}), ErrVideoDropped)
	require.NoError(t, p.Send(wire.Message{Op: "pcm"}))
	require.Len(t, p.commands, 3)
}

func TestDroppedVideoRequestsKeyframe(t *testing.T) {
	p := &Process{events: make(chan wire.Message, 16), commands: make(chan wire.Message, 16), stop: make(chan struct{})}
	var worker bytes.Buffer
	for range 3 {
		require.NoError(t, wire.Write(&worker, wire.Message{Op: "video", ID: "A", Frame: []byte{0, 0, 0, 1, 0x65, 2}}))
	}
	require.NoError(t, wire.Write(&worker, wire.Message{Op: "speaker", ID: "A"}))
	p.receive(&worker)
	require.Len(t, p.events, 3, "audio still follows the two queued pictures")
	require.Equal(t, wire.Message{Op: "keyframe", ID: "A"}, <-p.commands)
	require.Empty(t, p.commands)
}
