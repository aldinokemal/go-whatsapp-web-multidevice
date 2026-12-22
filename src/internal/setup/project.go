// Package setup prepares a new project in a dedicated working directory.
package setup

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net"
	"net/url"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/internal/cli"
	"github.com/spf13/viper"
)

type Options struct {
	Target, Database, Version, DBURI, WebhookURL, Issuer string
	Integrations                                         []string
}

// Plan contains only public, reportable metadata, even after Apply.
type Plan struct {
	Files  []cli.File
	Checks []cli.Check
}

var (
	ErrDuplicate = errors.New("duplicate integration")
	ErrInput     = errors.New("invalid setup configuration")
	ErrConflict  = errors.New("existing project or conflicting file")
	ErrPartial   = errors.New("incomplete publication")
	ErrShadow    = errors.New("conflicting process environment")
)

func Preview(dir string, opts Options) (Plan, error) { return prepare(dir, opts, false) }
func Apply(dir string, opts Options) (Plan, error)   { return prepare(dir, opts, true) }

func prepare(dir string, o Options, apply bool) (Plan, error) {
	plan := Plan{Files: []cli.File{{Path: ".env", Action: "create"}}}
	settings := map[string]string{
		"APP_HOST":                 "127.0.0.1",
		"APP_PORT":                 "3000",
		"APP_STATICS_REQUIRE_AUTH": "true",
		"APP_BASIC_AUTH":           "",
		"WHATSAPP_WEBHOOK_SECRET":  "",
		"DB_URI":                   "file:storages/whatsapp.db",
	}
	contents := [][]byte{nil} // Fill .env only on first apply.
	switch o.Target {
	case "compose":
		compose, err := renderCompose(o.Version)
		if err != nil {
			return Plan{}, err
		}
		settings["APP_HOST"] = "0.0.0.0"
		plan.Files = append(plan.Files, cli.File{Path: "compose.gowa.yaml", Action: "create"})
		contents = append(contents, compose)
	case "native":
	default:
		return Plan{}, ErrInput
	}
	if err := plan.addIntegrations(o, settings); err != nil {
		return Plan{}, err
	}
	switch o.Database {
	case "postgres":
		if _, err := whatsapp.PostgresDSN(o.DBURI); err != nil {
			return Plan{}, ErrInput
		}
		settings["DB_URI"] = o.DBURI
	case "sqlite":
	default:
		return Plan{}, ErrInput
	}
	if !roundTrips(settings) {
		return Plan{}, ErrInput
	}

	info, err := os.Lstat(dir)
	if err != nil {
		return Plan{}, err
	}
	if !info.IsDir() || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
		return Plan{}, ErrConflict
	}
	if runtime.GOOS == "windows" {
		plan.Checks = append(plan.Checks, cli.Check{ID: "permissions", Status: "warn", Code: "PRIVATE_DIRECTORY"})
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Plan{}, err
	}
	defer root.Close()
	existing, err := inspect(root, plan.Files)
	if err != nil {
		return plan, err
	}
	if existing != nil {
		if !restoreSecrets(existing[0], settings) || !bytes.Equal(existing[0], renderEnv(settings)) ||
			!slices.EqualFunc(existing[1:], contents[1:], bytes.Equal) {
			return plan, ErrConflict
		}
		for i := range plan.Files {
			plan.Files[i].Action = "unchanged"
		}
	}
	if plan.checkEnvironment(settings, apply) {
		return plan, ErrShadow
	}
	if !apply || existing != nil {
		return plan, nil
	}

	settings["APP_BASIC_AUTH"] = "admin:" + secret()
	settings["WHATSAPP_WEBHOOK_SECRET"] = secret()
	contents[0] = renderEnv(settings)
	err = publish(root, plan.Files, contents)
	return plan, err
}

func (p *Plan) addIntegrations(o Options, settings map[string]string) error {
	for i, name := range o.Integrations {
		if slices.Contains(o.Integrations[:i], name) {
			return ErrDuplicate
		}
	}
	for _, name := range o.Integrations {
		switch name {
		case "n8n":
			u, ok := integrationURL(o.WebhookURL)
			if !ok || strings.Contains(o.WebhookURL, ",") {
				return ErrInput
			}
			host := strings.TrimSuffix(u.Hostname(), ".")
			if o.Target == "compose" && (strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()) {
				p.Checks = append(p.Checks, cli.Check{ID: "webhook", Status: "warn", Code: "WEBHOOK_LOOPBACK"})
			}
			settings["WHATSAPP_WEBHOOK"] = o.WebhookURL
		case "mcp":
			u, ok := integrationURL(o.Issuer)
			if !ok || u.Scheme != "https" || u.RawQuery != "" || u.ForceQuery || (u.EscapedPath() != "" && u.EscapedPath() != "/") {
				return ErrInput
			}
			settings["MCP_ENABLED"] = "true"
			settings["MCP_OAUTH_ENABLED"] = "true"
			settings["MCP_OAUTH_ISSUER_URL"] = o.Issuer
		default:
			return ErrInput
		}
	}
	return nil
}

func integrationURL(raw string) (*url.URL, bool) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || strings.HasSuffix(u.Host, ":") {
		return nil, false
	}
	if u.Port() != "" {
		port, err := strconv.ParseUint(u.Port(), 10, 16)
		if err != nil || port == 0 {
			return nil, false
		}
	}
	return u, true
}

func (p *Plan) checkEnvironment(settings map[string]string, apply bool) bool {
	// Extra storage overrides would silently split a new deployment across stores.
	expected := maps.Clone(settings)
	for _, key := range []string{"DB_KEYS_URI", "CHAT_STORAGE_URI", "MCP_OAUTH_DB_URI"} {
		expected[key] = ""
	}
	if issuer := settings["MCP_OAUTH_ISSUER_URL"]; issuer != "" {
		expected["MCP_OAUTH_RESOURCE_URL"] = strings.TrimSuffix(issuer, "/") + "/mcp"
		expected["APP_BASE_PATH"] = ""
	}
	conflict := false
	for _, key := range slices.Sorted(maps.Keys(expected)) {
		if value := os.Getenv(key); value != "" {
			check := cli.Check{ID: key, Status: "warn", Code: "ENV_SHADOW"}
			if apply && value != expected[key] {
				check.Status = "fail"
				conflict = true
			}
			p.Checks = append(p.Checks, check)
		}
	}
	return conflict
}

const secretBytes = 32

func secret() string {
	var b [secretBytes]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// Use a conservative common subset of dotenv syntax. Check the actual
// decoder in isolation, without process overrides or global Viper state.
func roundTrips(settings map[string]string) bool {
	for _, s := range settings {
		if !utf8.ValidString(s) || strings.ContainsAny(s, "$#'\"\\") || strings.ContainsFunc(s, unicode.IsControl) || strings.ContainsFunc(s, unicode.IsSpace) {
			return false
		}
	}
	env := renderEnv(settings)
	v := viper.New()
	v.SetConfigType("env")
	const credentialSize = len("admin:") + 2*2*secretBytes
	if len(env)+credentialSize > maxFileSize || v.ReadConfig(bytes.NewReader(env)) != nil {
		return false
	}
	for key, value := range settings {
		if v.GetString(key) != value {
			return false
		}
	}
	return true
}

const marker = "# Generated by GOWA setup v1 "
const maxFileSize = 64 << 10

func renderEnv(settings map[string]string) []byte {
	var body strings.Builder
	for _, k := range slices.Sorted(maps.Keys(settings)) {
		fmt.Fprintf(&body, "%s=%s\n", k, settings[k])
	}
	// Detect accidental edits to credentials that still look like valid hex.
	return fmt.Appendf(nil, "%s%x\n%s", marker, sha256.Sum256([]byte(body.String())), body.String())
}

func restoreSecrets(data []byte, settings map[string]string) bool {
	if !bytes.HasPrefix(data, []byte(marker)) {
		return false
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		key, value, _ := strings.Cut(line, "=")
		if key == "APP_BASIC_AUTH" || key == "WHATSAPP_WEBHOOK_SECRET" {
			settings[key] = value
		}
	}
	password, ok := strings.CutPrefix(settings["APP_BASIC_AUTH"], "admin:")
	signingKey := settings["WHATSAPP_WEBHOOK_SECRET"]
	if !ok || password == signingKey {
		return false
	}
	for _, raw := range []string{password, signingKey} {
		if b, err := hex.DecodeString(raw); err != nil || len(b) != secretBytes {
			return false
		}
	}
	return true
}

// Empty on first use. On replay permit only the exact generated file set
// plus runtime directories, without inspecting session data inside them.
func inspect(root *os.Root, files []cli.File) ([][]byte, error) {
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil || len(entries) == 0 {
		return nil, err
	}
	found := make([][]byte, len(files))
	for _, entry := range entries {
		name := entry.Name()
		if (name == "statics" || name == "storages") && entry.IsDir() {
			continue
		}
		i := slices.IndexFunc(files, func(f cli.File) bool { return f.Path == name })
		if i < 0 {
			return nil, ErrConflict
		}
		data, err := readPrivate(root, name)
		if err != nil {
			return nil, err
		}
		found[i] = data
	}
	for _, data := range found {
		if data == nil {
			return nil, ErrConflict
		}
	}
	return found, nil
}

func readPrivate(root *os.Root, name string) ([]byte, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxFileSize || (runtime.GOOS != "windows" && info.Mode().Perm() != 0600) {
		return nil, ErrConflict
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(info, opened) {
		return nil, ErrConflict
	}
	return io.ReadAll(io.LimitReader(f, maxFileSize+1))
}

// Close every private staging file before linking any final name. Link is
// atomic and never replaces a competing writer, even after preflight.
func publish(root *os.Root, files []cli.File, contents [][]byte) (err error) {
	names := make([]string, len(files))
	for i, data := range contents {
		name := ".gowa-setup-" + rand.Text()
		f, e := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return e
		}
		defer func() {
			if e := root.Remove(name); e != nil {
				err = ErrPartial
			}
		}()
		names[i] = name
		if runtime.GOOS != "windows" {
			e = f.Chmod(0600) // A restrictive umask may have cleared owner permissions.
		}
		if e == nil {
			_, e = f.Write(data)
		}
		if closeErr := f.Close(); e == nil {
			e = closeErr
		}
		if e != nil {
			return e
		}
	}
	for i, name := range names {
		if e := root.Link(name, files[i].Path); e != nil {
			if errors.Is(e, fs.ErrExist) {
				files[i].Action = "conflict"
				e = ErrConflict
			}
			if i > 0 {
				return ErrPartial
			}
			return e
		}
		files[i].Action = "created"
	}
	return nil
}
