package voip

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sync"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/voip/wire"
	"github.com/sirupsen/logrus"
)

const (
	pinnedVersion = "0.2.0"
	publicKey     = "pcrIRyeMbj3z7k/MTXwP354zVhZjBTBLBJjkJB+H94I="
	releases      = "https://github.com/aldinokemal/gowa-voip-releases/releases/download"
	maxBinary     = 32 << 20
)

var versionRE = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
var errInvalid = errors.New("invalid voice artifact")
var errUnavailable = errors.New("voice worker unavailable")

type Info struct {
	Video     bool   `json:"-"`
	Enabled   bool   `json:"enabled"`
	Available bool   `json:"available"`
	State     string `json:"state"`
	Version   string `json:"version,omitempty"`
}

type manifest struct {
	Version  string `json:"version"`
	Protocol int    `json:"protocol"`
	OS       string `json:"os"`
	Arch     string `json:"arch"`
	SHA256   string `json:"sha256"`
}

type loader struct {
	root, override, base string
	key                  ed25519.PublicKey
	mu                   sync.RWMutex
	info                 Info
	path                 string
	ctx                  context.Context
}

var current loader

func Status(enabled bool) Info {
	if !enabled {
		return Info{State: "disabled"}
	}
	current.mu.RLock()
	defer current.mu.RUnlock()
	if current.info.State == "" {
		return Info{Enabled: true, State: "unavailable"}
	}
	return current.info
}

func Available() bool { return Status(true).State == "available" }

func (s Info) VideoAvailable() bool { return s.State == "available" && s.Video }
func VideoAvailable() bool          { return Status(true).VideoAvailable() }

// Start runs once during REST startup, before connecting the devices.
// Failure is local to voice and never delays the main HTTP listener.
func Start(ctx context.Context, storage, override string) {
	key, _ := base64.StdEncoding.DecodeString(publicKey)
	current = loader{root: filepath.Join(storage, "voip", runtime.GOOS+"-"+runtime.GOARCH), override: override, base: releases, key: key, ctx: ctx, info: Info{Enabled: true, State: "checking"}}
	go current.prepare(ctx)
}

func (l *loader) set(info Info, path string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.info, l.path = info, path
}

func (l *loader) prepare(ctx context.Context) {
	path, info, err := l.install(ctx)
	if err == nil {
		l.set(info, path)
		return
	}
	// Leave an older version that install put in use as it is, crashed or not.
	l.mu.RLock()
	previous := l.info.Version
	l.mu.RUnlock()
	if previous != "" {
		logrus.Warnf("Voice plugin v%s could not be installed (%v), using the previously installed v%s", pinnedVersion, err, previous)
		return
	}
	state := "unavailable"
	switch {
	case errors.Is(err, errProtocol):
		state = "incompatible"
	case errors.Is(err, errInvalid), errors.Is(err, errProcess):
		state = "failed"
	}
	logrus.Warn("Voice plugin " + state)
	l.set(Info{Enabled: true, State: state}, "")
}

func Open(ctx context.Context) (*Process, error) {
	current.mu.RLock()
	info, path := current.info, current.path
	current.mu.RUnlock()
	if info.State != "available" {
		return nil, errUnavailable
	}
	p, _, err := current.run(ctx, path, info.Version)
	if err != nil {
		if ctx.Err() == nil {
			crashed(path)
		}
	} else {
		stop := context.AfterFunc(current.ctx, p.Close)
		go func() { <-p.done; stop() }()
	}
	return p, err
}

// Crashed reports that this worker stopped on its own.
func (p *Process) Crashed() { crashed(p.path) }

// One recovery probe per crash, no call replay and no crash loop. A call can
// outlive the version it runs on, so only the version in use is checked.
func crashed(path string) {
	current.mu.Lock()
	if current.info.State != "available" || current.path != path {
		current.mu.Unlock()
		return
	}
	ctx, v := current.ctx, current.info.Version
	// A single crash must not disable other active device sessions.
	current.info.State = "checking"
	current.mu.Unlock()
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
		_, err := current.probe(ctx, path, v)
		current.mu.Lock()
		defer current.mu.Unlock()
		if current.path != path {
			return // the pinned version replaced this one in the meantime
		}
		if err == nil {
			current.info.State = "available"
		} else {
			current.info.Available = false
			current.info.State = "failed"
		}
	}()
}

func assetName() string {
	name := "gowa-voip-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return name
}

func limited(r io.Reader, max int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || int64(len(data)) > max {
		return nil, errInvalid
	}
	return data, nil
}

func readFile(name string, max int64) ([]byte, error) {
	st, err := os.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > max {
		return nil, errInvalid
	}
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	// Allocate once at the bounded file size. ReadAll growth otherwise
	// leaves multiple executable-sized buffers resident after a probe.
	data := make([]byte, st.Size())
	if _, err = io.ReadFull(f, data); err != nil {
		return nil, err
	}
	var extra [1]byte
	if _, err = f.Read(extra[:]); err != io.EOF {
		return nil, errInvalid
	}
	return data, nil
}

func (l *loader) verify(path, version string) ([]byte, manifest, error) {
	var m manifest
	data, err := readFile(path+".json", 4096)
	if err != nil {
		return nil, m, err
	}
	sig, err := readFile(path+".sig", ed25519.SignatureSize)
	if err != nil {
		return nil, m, err
	}
	if len(l.key) != ed25519.PublicKeySize || !ed25519.Verify(l.key, data, sig) || json.Unmarshal(data, &m) != nil || !versionRE.MatchString(m.Version) {
		return nil, m, errInvalid
	}
	if m.OS != runtime.GOOS || m.Arch != runtime.GOARCH || m.Protocol != wire.Protocol || version != "" && m.Version != version {
		return nil, m, errProtocol
	}
	bin, err := readFile(path, maxBinary)
	if err != nil {
		return nil, m, err
	}
	sum := sha256.Sum256(bin)
	if hex.EncodeToString(sum[:]) != m.SHA256 {
		return nil, m, errInvalid
	}
	return bin, m, nil
}

// Execute a private copy of the verified bytes, never a mutable download path.
func (l *loader) run(ctx context.Context, path, version string) (*Process, string, error) {
	data, m, err := l.verify(path, version)
	if err != nil {
		return nil, "", err
	}
	dir, err := os.MkdirTemp(l.root, ".run-")
	if err != nil {
		return nil, "", err
	}
	bin, err := filepath.Abs(filepath.Join(dir, assetName()))
	if err == nil {
		err = os.WriteFile(bin, data, 0500)
	}
	if err != nil {
		os.RemoveAll(dir)
		return nil, "", err
	}
	p, err := launch(ctx, bin, m.Version)
	if err != nil {
		os.RemoveAll(dir)
		return nil, "", err
	}
	p.path = path
	go func() { <-p.done; os.RemoveAll(dir) }()
	return p, m.Version, nil
}

func (l *loader) probe(ctx context.Context, path, version string) (Info, error) {
	p, v, err := l.run(ctx, path, version)
	if err != nil {
		return Info{}, err
	}
	p.Close()
	<-p.done
	return Info{Enabled: true, Available: true, State: "available", Version: v, Video: p.SupportsVideo()}, nil
}

func (l *loader) cached(ctx context.Context, version string) (string, Info, error) {
	path := filepath.Join(l.root, version, assetName())
	info, err := l.probe(ctx, path, version)
	return path, info, err
}

func (l *loader) install(ctx context.Context) (string, Info, error) {
	if err := os.MkdirAll(l.root, 0700); err != nil {
		return "", Info{}, err
	}
	if l.override != "" {
		info, err := l.probe(ctx, l.override, "")
		return l.override, info, err
	}
	if path, info, err := l.cached(ctx, pinnedVersion); err == nil {
		return path, info, nil
	}
	// A working older version keeps serving calls until the pinned one is ready.
	inUse, usedPath := Info{Enabled: true, State: "downloading"}, ""
	if prev, err := readFile(filepath.Join(l.root, "last-good"), 64); err == nil && versionRE.Match(prev) && string(prev) != pinnedVersion {
		if path, info, err := l.cached(ctx, string(prev)); err == nil {
			inUse, usedPath = info, path
		}
	}
	l.set(inUse, usedPath)
	return l.installPinned(ctx)
}

func (l *loader) installPinned(ctx context.Context) (string, Info, error) {
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "linux/amd64", "linux/arm64", "linux/arm", "darwin/amd64", "darwin/arm64", "windows/amd64":
	default:
		return "", Info{}, errProtocol
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	lock := filepath.Join(l.root, ".install")
	for {
		err := os.Mkdir(lock, 0700)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrExist) {
			return "", Info{}, err
		}
		if st, e := os.Stat(lock); e == nil && time.Since(st.ModTime()) > 2*time.Minute {
			_ = os.Remove(lock)
		}
		select {
		case <-ctx.Done():
			return "", Info{}, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	defer os.Remove(lock)
	if path, info, err := l.cached(ctx, pinnedVersion); err == nil {
		return path, info, nil
	}
	stage, err := os.MkdirTemp(l.root, ".stage-")
	if err != nil {
		return "", Info{}, err
	}
	defer os.RemoveAll(stage)
	asset := assetName()
	if err := l.fetch(ctx, stage, "", false); err != nil {
		return "", Info{}, err
	}
	info, err := l.probe(ctx, filepath.Join(stage, asset), pinnedVersion)
	if err != nil {
		return "", Info{}, err
	}
	dest := filepath.Join(l.root, info.Version)
	// Move an invalid prior installation aside only after verifying its replacement.
	var prior string
	if _, e := os.Lstat(dest); e == nil {
		prior, err = os.MkdirTemp(l.root, ".old-")
		if err != nil {
			return "", Info{}, err
		}
		if err = os.Rename(dest, filepath.Join(prior, "bad")); err != nil {
			_ = os.Remove(prior)
			return "", Info{}, err
		}
	}
	if err = os.Rename(stage, dest); err != nil {
		if prior != "" {
			_ = os.Rename(filepath.Join(prior, "bad"), dest)
			_ = os.Remove(prior)
		}
		return "", Info{}, err
	}
	if prior != "" {
		_ = os.RemoveAll(prior)
	}
	tmp := filepath.Join(l.root, filepath.Base(stage)+".version")
	if os.WriteFile(tmp, []byte(info.Version), 0600) == nil {
		_ = os.Rename(tmp, filepath.Join(l.root, "last-good"))
		_ = os.Remove(tmp)
	}
	return filepath.Join(dest, asset), info, nil
}

// fetch stages only the current platform's signed assets. A Docker build
// may supply a local directory of release files for an offline build.
func (l *loader) fetch(ctx context.Context, dest, source string, notices bool) error {
	asset := assetName()
	files := map[string]int64{asset + ".json": 4096, asset + ".sig": ed25519.SignatureSize, asset: maxBinary}
	if notices {
		files["THIRD_PARTY_NOTICES.txt"] = 1 << 20
	}
	for name, limit := range files {
		var data []byte
		var err error
		if source == "" {
			data, err = download(ctx, l.base+"/v"+pinnedVersion+"/"+name, limit)
		} else {
			data, err = readFile(filepath.Join(source, name), limit)
		}
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dest, name), data, 0600); err != nil {
			return err
		}
	}
	return nil
}

func download(ctx context.Context, url string, max int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	client := http.Client{CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 5 || r.URL.Scheme != "https" {
			return errInvalid
		}
		return nil
	}}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, errUnavailable
	}
	return limited(res.Body, max)
}
