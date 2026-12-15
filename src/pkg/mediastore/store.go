// Package mediastore keeps GOWA's statics/media paths independent of the
// storage backend. Other static files and private working files stay local.
package mediastore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"golang.org/x/time/rate"
)

// Remote is set once at startup, before any clients or workers start.
// Its zero value keeps the local-only behavior.
var Remote *S3

var ErrPublicReadLimit = errors.New("public S3 download limit reached")

type S3 struct {
	client      *s3.Client
	bucket      string
	prefix      string
	publicReads *rate.Limiter
}

type S3Config struct {
	Bucket, Region, Endpoint, Prefix           string
	AccessKeyID, SecretAccessKey, SessionToken string
	ForcePathStyle                             bool
}

func NewS3(cfg S3Config) (*S3, error) {
	bucket := strings.TrimSpace(cfg.Bucket)
	if bucket == "" || bucket == "." || bucket == ".." || strings.ContainsAny(bucket, "/\\:?#@ \t\r\n") {
		return nil, errors.New("S3_BUCKET must be a bucket name")
	}
	if strings.TrimSpace(cfg.AccessKeyID) == "" || strings.TrimSpace(cfg.SecretAccessKey) == "" {
		return nil, errors.New("S3_ACCESS_KEY_ID and S3_SECRET_ACCESS_KEY are required for S3 media storage")
	}
	prefix := strings.Trim(strings.TrimSpace(cfg.Prefix), "/")
	if prefix == "" {
		prefix = "gowa"
	}
	if !validPath(prefix) {
		return nil, errors.New("S3_PREFIX must be a relative path without . or .. segments")
	}
	region := strings.TrimSpace(cfg.Region)
	if region == "" {
		region = "us-east-1"
	}
	// Bound connection setup and time to first response, not the time a
	// client needs to stream a large verified file.
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{Timeout: 10 * time.Second}).DialContext
	transport.ResponseHeaderTimeout = 10 * time.Second
	opts := s3.Options{
		Region:       region,
		Credentials:  credentials.NewStaticCredentialsProvider(cfg.AccessKeyID, cfg.SecretAccessKey, cfg.SessionToken),
		UsePathStyle: cfg.ForcePathStyle,
		// Some compatible providers do not support optional AWS checksum trailers.
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
		HTTPClient: &http.Client{
			Transport:     &s3Transport{Transport: transport, readTimeout: 30 * time.Second},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	if endpoint := strings.TrimSpace(cfg.Endpoint); endpoint != "" {
		u, err := url.Parse(endpoint)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" ||
			u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
			return nil, errors.New("S3_ENDPOINT must be an HTTP(S) URL without credentials, query or fragment")
		}
		opts.BaseEndpoint = aws.String(strings.TrimRight(endpoint, "/"))
	}
	return &S3{
		client: s3.New(opts), bucket: bucket, prefix: prefix + "/media/",
		publicReads: rate.NewLimiter(32, 64),
	}, nil
}

// Wrap the HTTP response before the SDK reads it, including error bodies.
// A deadline on the connection would also affect other HTTP/2 streams.
type s3Transport struct {
	*http.Transport
	readTimeout time.Duration
}

func (t *s3Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx, cancel := context.WithCancel(req.Context())
	resp, err := t.Transport.RoundTrip(req.WithContext(ctx))
	if err != nil {
		cancel()
		return nil, err
	}
	resp.Body = &s3Body{ReadCloser: resp.Body, cancel: cancel, timeout: t.readTimeout}
	return resp, nil
}

type s3Body struct {
	io.ReadCloser
	cancel  context.CancelFunc
	timeout time.Duration
	timer   *time.Timer
}

func (b *s3Body) Read(p []byte) (int, error) {
	// Only time a blocked read. The downstream client may take longer
	// than this to consume a chunk, even when S3 is healthy.
	if b.timer == nil {
		b.timer = time.AfterFunc(b.timeout, b.cancel)
	} else {
		b.timer.Reset(b.timeout)
	}
	n, err := b.ReadCloser.Read(p)
	if !b.timer.Stop() {
		return n, context.DeadlineExceeded
	}
	return n, err
}

func (b *s3Body) Close() error {
	b.cancel()
	return b.ReadCloser.Close()
}

func validPath(rel string) bool {
	return rel != "." && fs.ValidPath(rel) && !strings.ContainsAny(rel, "\\\x00\r\n")
}

// relative returns a slash-separated path within the downloaded media tree.
func relative(name string) (string, bool) {
	rel, err := filepath.Rel(config.PathMedia, name)
	rel = filepath.ToSlash(rel)
	return rel, err == nil && validPath(rel)
}

func IsRemoteDir(dir string) bool {
	if Remote == nil {
		return false
	}
	_, child := relative(dir)
	return child || filepath.Clean(dir) == filepath.Clean(config.PathMedia)
}

func (s *S3) Put(ctx context.Context, name string, body io.ReadSeeker, size int64, contentType string) error {
	rel, ok := relative(name)
	if !ok {
		return fs.ErrInvalid
	}
	// A sender may supply an invalid MIME type or add arbitrary parameters.
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil || !strings.Contains(mediaType, "/") {
		mediaType = "application/octet-stream"
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	_, err = s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:        &s.bucket,
		Key:           aws.String(s.prefix + rel),
		Body:          body,
		ContentLength: aws.Int64(size),
		ContentType:   aws.String(mediaType),
	})
	return storageError(ctx, "upload", err)
}

// File is an open local file or streaming object. The caller owns Close.
type File struct {
	io.ReadCloser
	Size    int64
	ModTime time.Time
}

// OpenStatic also serves GOWA's shortcut for public static URLs.
func OpenStatic(ctx context.Context, root, rel string) (*File, error) {
	return open(ctx, root, rel, !config.AppStaticsRequireAuth)
}

// OpenMedia confines inline downloads to the media tree.
func OpenMedia(ctx context.Context, name string) (*File, error) {
	rel, ok := relative(name)
	if !ok {
		return nil, fs.ErrInvalid
	}
	return open(ctx, config.PathMedia, rel, false)
}

// open checks the original local path first so previously issued URLs and
// queued attachments continue to work after switching to S3.
func open(ctx context.Context, root, rel string, public bool) (*File, error) {
	if !validPath(filepath.ToSlash(rel)) {
		return nil, fs.ErrInvalid
	}
	file, err := os.OpenInRoot(root, rel)
	if err == nil {
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() {
			file.Close()
			return nil, fs.ErrNotExist
		}
		return &File{ReadCloser: file, Size: info.Size(), ModTime: info.ModTime()}, nil
	}
	if Remote == nil || !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	key, ok := relative(filepath.Join(root, rel))
	if !ok {
		return nil, err
	}
	// Even a missing object incurs a signed request. Only public lookups
	// share this budget. Local files, MCP and Chatwoot never consume it.
	if public && !Remote.publicReads.Allow() {
		return nil, ErrPublicReadLimit
	}
	obj, err := Remote.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: &Remote.bucket,
		Key:    aws.String(Remote.prefix + key),
	})
	if err != nil {
		// Compatible services may return 404 without a NoSuchKey XML body.
		if resp, ok := errors.AsType[*smithyhttp.ResponseError](err); ok && resp.HTTPStatusCode() == http.StatusNotFound {
			return nil, fs.ErrNotExist
		}
		return nil, storageError(ctx, "download", err)
	}
	if obj.ContentLength == nil || *obj.ContentLength < 0 {
		obj.Body.Close()
		return nil, errors.New("S3 response missing object size")
	}
	return &File{ReadCloser: obj.Body, Size: *obj.ContentLength, ModTime: aws.ToTime(obj.LastModified)}, nil
}

// OpenAttachment also accepts private Chatwoot staging and history files.
func OpenAttachment(ctx context.Context, name string) (io.ReadCloser, error) {
	if rel, ok := relative(name); ok {
		return open(ctx, config.PathMedia, rel, false)
	}
	return os.Open(name)
}

// SDK errors may contain object names, endpoint URLs and provider messages.
func storageError(ctx context.Context, op string, err error) error {
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if resp, ok := errors.AsType[*smithyhttp.ResponseError](err); ok {
		return fmt.Errorf("S3 %s failed (HTTP %d)", op, resp.HTTPStatusCode())
	}
	return fmt.Errorf("S3 %s failed", op)
}
