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
	"testing/synctest"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/voip/wire"
	"github.com/sirupsen/logrus"
	logrustest "github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Appended to the fixture executable to make it report another version.
const fakeVersion = "fake-worker-version:"

// The fixture executable uses only the public wire contract.
func TestMain(m *testing.M) {
	if strings.HasPrefix(filepath.Base(os.Args[0]), "gowa-voip-") {
		version := pinnedVersion
		if exe, err := os.ReadFile(os.Args[0]); err == nil {
			if v, ok := bytes.CutPrefix(exe[len(exe)-len(fakeVersion+"0.0.0"):], []byte(fakeVersion)); ok {
				version = string(v)
			}
		}
		wire.Write(os.Stdout, wire.Message{Op: "hello", Version: version, Protocol: wire.Protocol, Video: version == pinnedVersion})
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
	return &loader{root: t.TempDir(), key: key}, priv, release(t, priv, pinnedVersion, bin)
}

func release(t *testing.T, priv ed25519.PrivateKey, version string, bin []byte) map[string][]byte {
	t.Helper()
	hash := sha256.Sum256(bin)
	data, err := json.Marshal(manifest{Version: version, Protocol: wire.Protocol, OS: runtime.GOOS, Arch: runtime.GOARCH, SHA256: hex.EncodeToString(hash[:])})
	require.NoError(t, err)
	name := assetName()
	return map[string][]byte{name: bin, name + ".json": data, name + ".sig": ed25519.Sign(priv, data)}
}

// cachePrevious leaves the root as an earlier GOWA release did: one older
// working version, recorded as last-good. It returns that worker's path.
func cachePrevious(t *testing.T, l *loader, priv ed25519.PrivateKey, bin []byte) string {
	t.Helper()
	dir := filepath.Join(l.root, "0.0.9")
	require.NoError(t, os.MkdirAll(dir, 0700))
	for name, data := range release(t, priv, "0.0.9", append(bytes.Clone(bin), fakeVersion+"0.0.9"...)) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), data, 0600))
	}
	require.NoError(t, os.WriteFile(filepath.Join(l.root, "last-good"), []byte("0.0.9"), 0600))
	return filepath.Join(dir, assetName())
}

func serve(t *testing.T, l *loader, files map[string][]byte) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, ok := files[strings.TrimPrefix(r.URL.Path, "/v"+pinnedVersion+"/")]
		if !ok {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write(data)
	}))
	t.Cleanup(srv.Close)
	l.base = srv.URL
	return srv
}

func TestCacheIntegrityAndCompatibility(t *testing.T) {
	l, priv, artifacts := fixture(t)
	path := filepath.Join(l.root, assetName())
	l.override = path
	for name, data := range artifacts {
		require.NoError(t, os.WriteFile(filepath.Join(l.root, name), data, 0600))
	}
	ctx := t.Context()
	_, info, err := l.install(ctx)
	require.NoError(t, err)
	require.Equal(t, pinnedVersion, info.Version)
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
	path, info, err := l.install(t.Context())
	require.NoError(t, err)
	p, _, err := l.run(t.Context(), path, info.Version)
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

func TestPinnedVersionReplacesPrevious(t *testing.T) {
	l, priv, files := fixture(t)
	previous := cachePrevious(t, l, priv, files[assetName()])
	srv := serve(t, l, files)
	for range 2 {
		path, info, err := l.install(t.Context())
		require.NoError(t, err)
		require.Equal(t, pinnedVersion, info.Version)
		require.Equal(t, filepath.Join(l.root, pinnedVersion, assetName()), path)
		srv.Close() // the restart uses the cache
	}
	lastGood, err := readFile(filepath.Join(l.root, "last-good"), 64)
	require.NoError(t, err)
	require.Equal(t, pinnedVersion, string(lastGood))
	require.FileExists(t, previous)
}

func TestPreviousVersionWhenPinnedFails(t *testing.T) {
	bad := func(bin []byte) []byte { return append(bytes.Clone(bin), "changed"...) }
	for name, publish := range map[string]func(*testing.T, *loader, ed25519.PrivateKey, map[string][]byte){
		"offline":       func(t *testing.T, l *loader, _ ed25519.PrivateKey, _ map[string][]byte) { serve(t, l, nil).Close() },
		"not published": func(t *testing.T, l *loader, _ ed25519.PrivateKey, _ map[string][]byte) { serve(t, l, nil) },
		"corrupt download": func(t *testing.T, l *loader, _ ed25519.PrivateKey, files map[string][]byte) {
			files[assetName()] = bad(files[assetName()])
			serve(t, l, files)
		},
		"failed probe": func(t *testing.T, l *loader, priv ed25519.PrivateKey, files map[string][]byte) {
			serve(t, l, release(t, priv, pinnedVersion, append(bytes.Clone(files[assetName()]), fakeVersion+"9.9.9"...)))
		},
	} {
		t.Run(name, func(t *testing.T) {
			l, priv, files := fixture(t)
			previous := cachePrevious(t, l, priv, files[assetName()])
			publish(t, l, priv, files)
			logs := logrustest.NewGlobal()
			t.Cleanup(func() { logrus.StandardLogger().ReplaceHooks(logrus.LevelHooks{}) })
			for range 2 {
				logs.Reset()
				l.prepare(t.Context())
				require.Equal(t, Info{Enabled: true, Available: true, State: "available", Version: "0.0.9"}, l.info)
				require.Equal(t, previous, l.path)
				require.Len(t, logs.AllEntries(), 1)
				require.Contains(t, logs.LastEntry().Message, "0.0.9")
				require.Contains(t, logs.LastEntry().Message, pinnedVersion)
			}
			items, err := os.ReadDir(l.root)
			require.NoError(t, err)
			var names []string
			for _, item := range items {
				if !strings.HasPrefix(item.Name(), ".run-") { // removed once the probe exits
					names = append(names, item.Name())
				}
			}
			require.Equal(t, []string{"0.0.9", "last-good"}, names)
			lastGood, err := readFile(filepath.Join(l.root, "last-good"), 64)
			require.NoError(t, err)
			require.Equal(t, "0.0.9", string(lastGood))

			require.NoError(t, os.WriteFile(previous, bad(files[assetName()]), 0600))
			l.prepare(t.Context())
			require.NotEqual(t, "available", l.info.State)
			require.False(t, l.info.Available)
			require.NoDirExists(t, filepath.Join(l.root, pinnedVersion))
		})
	}
}

// A slow or blocked download must not take voice away from an install that has it.
func TestPreviousVersionServesDuringDownload(t *testing.T) {
	l, priv, files := fixture(t)
	previous := cachePrevious(t, l, priv, files[assetName()])
	started, resume := make(chan struct{}, 3), make(chan struct{}) // one slot per file
	published := serve(t, l, files).Config.Handler
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-resume
		published.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	l.base = srv.URL
	state := func() (Info, string) {
		l.mu.RLock()
		defer l.mu.RUnlock()
		return l.info, l.path
	}
	done := make(chan struct{})
	go func() { defer close(done); l.prepare(t.Context()) }()
	select {
	case <-started:
	case <-done:
		t.Fatal("the loader never requested the pinned version")
	}
	info, path := state()
	assert.Equal(t, Info{Enabled: true, Available: true, State: "available", Version: "0.0.9"}, info)
	assert.Equal(t, previous, path)
	close(resume)
	<-done
	info, path = state()
	require.Equal(t, Info{Video: true, Enabled: true, Available: true, State: "available", Version: pinnedVersion}, info)
	require.Equal(t, filepath.Join(l.root, pinnedVersion, assetName()), path)
}

// The pinned version can replace an older one between its crash and its probe.
func TestCrashOfReplacedVersion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		current = loader{root: t.TempDir(), ctx: t.Context()}
		t.Cleanup(func() { current = loader{} })
		pinned := Info{Video: true, Enabled: true, Available: true, State: "available", Version: pinnedVersion}
		for _, replaced := range []bool{true, false} {
			current.set(Info{Enabled: true, Available: true, State: "available", Version: "0.0.9"}, "missing")
			crashed("missing")
			if replaced {
				current.set(pinned, "pinned")
				crashed("missing") // a call that still runs on the older version
				require.Equal(t, pinned, Status(true))
			}
			time.Sleep(6 * time.Second)
			if replaced {
				require.Equal(t, pinned, Status(true))
			} else {
				require.Equal(t, "failed", Status(true).State)
			}
		}
	})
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
