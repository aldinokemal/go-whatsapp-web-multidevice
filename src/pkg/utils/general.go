package utils

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	stddraw "image/draw"
	_ "image/gif" // Register GIF format
	"image/jpeg"
	_ "image/png" // For PNG encoding
	"io"
	"math"
	"math/rand"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/PuerkitoBio/goquery"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/disintegration/imaging"
	"github.com/sirupsen/logrus"
	_ "golang.org/x/image/webp" // Register WebP format
)

// RemoveFile is removing file with delay
func RemoveFile(delaySecond int, paths ...string) error {
	if delaySecond > 0 {
		time.Sleep(time.Duration(delaySecond) * time.Second)
	}

	for _, path := range paths {
		if path != "" {
			err := os.Remove(path)
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// CreateFolder create new folder and sub folder if not exist
func CreateFolder(folderPath ...string) error {
	for _, folder := range folderPath {
		newFolder := filepath.Join(".", folder)
		err := os.MkdirAll(newFolder, os.ModePerm)
		if err != nil {
			return err
		}
	}
	return nil
}

// PanicIfNeeded passes a failed operation to the transport's recovery handler.
func PanicIfNeeded(err error) {
	if err != nil {
		panic(err)
	}
}

func StrToFloat64(text string) float64 {
	var result float64
	if text != "" {
		result, _ = strconv.ParseFloat(strings.TrimSpace(text), 64)
	}
	return result
}

type Metadata struct {
	Title       string
	Description string
	Image       string
	ImageThumb  []byte
	JPEGThumb   []byte
	Height      *uint32
	Width       *uint32
}

const (
	linkPreviewMaxImageDimension = 1024
	linkPreviewMaxJPEGDimension  = 400
	linkPreviewImageQuality      = 85
	linkPreviewJPEGQuality       = 80
	// MaxPreviewHTMLBytes caps the decompressed preview document; only that
	// prefix is parsed. Go's HTTP client gunzips before Body is read, so this
	// limit applies to the decoded stream.
	MaxPreviewHTMLBytes = 2 * 1024 * 1024
)

func resizeWithinBounds(src image.Image, maxDimension int) image.Image {
	bounds := src.Bounds()
	width := bounds.Dx()
	height := bounds.Dy()
	if width <= maxDimension && height <= maxDimension {
		return src
	}
	if width >= height {
		return imaging.Resize(src, maxDimension, 0, imaging.Lanczos)
	}
	return imaging.Resize(src, 0, maxDimension, imaging.Lanczos)
}

func encodeJPEGWithBackground(src image.Image, quality int) ([]byte, error) {
	bounds := src.Bounds()
	canvas := image.NewRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	stddraw.Draw(canvas, canvas.Bounds(), &image.Uniform{C: color.White}, image.Point{}, stddraw.Src)
	stddraw.Draw(canvas, canvas.Bounds(), src, bounds.Min, stddraw.Over)

	var buffer bytes.Buffer
	if err := jpeg.Encode(&buffer, canvas, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func (meta *Metadata) SetPreviewImage(data []byte) error {
	img, _, err := DecodeImageWithinBudget(bytes.NewReader(data))
	if err != nil {
		return err
	}
	preview := resizeWithinBounds(img, linkPreviewMaxImageDimension)
	thumb, err := encodeJPEGWithBackground(preview, linkPreviewImageQuality)
	if err != nil {
		return err
	}
	inline, err := encodeJPEGWithBackground(resizeWithinBounds(img, linkPreviewMaxJPEGDimension), linkPreviewJPEGQuality)
	if err != nil {
		return err
	}
	meta.ImageThumb, meta.JPEGThumb = thumb, inline
	meta.Width, meta.Height = new(uint32(preview.Bounds().Dx())), new(uint32(preview.Bounds().Dy()))
	return nil
}

// newBrowserRequest creates an HTTP request with browser-like headers
// to avoid being blocked by anti-scraping protections during metadata extraction.
func newBrowserRequest(method, reqURL string) (*http.Request, error) {
	req, err := http.NewRequest(method, reqURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	req.Header.Set("Referer", reqURL)
	req.Header.Set("Connection", "keep-alive")
	return req, nil
}

// isRetryableStatus returns true for HTTP status codes where a retry may succeed.
func isRetryableStatus(statusCode int) bool {
	switch statusCode {
	case http.StatusForbidden,
		http.StatusRequestTimeout,
		http.StatusTooManyRequests,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func GetMetaDataFromURL(urlStr string) (meta Metadata, err error) {
	// Caller-selected preview URLs cannot target loopback, private, or
	// link-local addresses. The same client is used for the metadata image.
	client := newUntrustedHTTPClient(15 * time.Second)

	// Parse the base URL for resolving relative URLs later
	baseURL, err := url.Parse(urlStr)
	if err != nil {
		return meta, fmt.Errorf("invalid URL: %v", err)
	}

	// Send an HTTP GET request with browser-like headers and retry on transient blocks
	const maxRetries = 3
	var response *http.Response
	for attempt := range maxRetries {
		req, err := newBrowserRequest(http.MethodGet, urlStr)
		if err != nil {
			return meta, err
		}
		response, err = doUntrusted(client, req)
		if err != nil {
			return meta, err
		}
		if !isRetryableStatus(response.StatusCode) || attempt == maxRetries-1 {
			break
		}
		response.Body.Close()
		// Exponential backoff with jitter: 500ms, 1s, 2s base + random jitter
		backoff := time.Duration(1<<uint(attempt)) * 500 * time.Millisecond
		jitter := time.Duration(rand.Int63n(int64(backoff / 2)))
		logrus.Warnf("Metadata fetch got %s, retrying (%d/%d)...", response.Status, attempt+1, maxRetries)
		time.Sleep(backoff + jitter)
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return meta, fmt.Errorf("HTTP request failed with status: %s", response.Status)
	}

	// Parse only a prefix of the decompressed body. The HTTP transport gunzips
	// before this read, so a small gzip payload cannot expand into an unbounded
	// token, and the og: and title tags in <head> still yield a preview.
	document, err := goquery.NewDocumentFromReader(io.LimitReader(response.Body, MaxPreviewHTMLBytes))
	if err != nil {
		return meta, err
	}

	document.Find("meta[name='description']").Each(func(index int, element *goquery.Selection) {
		meta.Description, _ = element.Attr("content")
	})

	// find title - try multiple sources
	// First try og:title
	document.Find("meta[property='og:title']").Each(func(index int, element *goquery.Selection) {
		if content, exists := element.Attr("content"); exists && content != "" {
			meta.Title = content
		}
	})
	// If og:title not found, try regular title tag
	if meta.Title == "" {
		document.Find("title").Each(func(index int, element *goquery.Selection) {
			meta.Title = element.Text()
		})
	}

	// Try to find image URL from various sources
	// First try og:image
	document.Find("meta[property='og:image']").Each(func(index int, element *goquery.Selection) {
		if content, exists := element.Attr("content"); exists && content != "" {
			meta.Image = content
		}
	})

	// If og:image not found, try twitter:image
	if meta.Image == "" {
		document.Find("meta[name='twitter:image']").Each(func(index int, element *goquery.Selection) {
			if content, exists := element.Attr("content"); exists && content != "" {
				meta.Image = content
			}
		})
	}

	// If an image URL is found, resolve it if it's relative
	if meta.Image != "" {
		imgURL, err := url.Parse(meta.Image)
		if err != nil {
			logrus.Warnf("Invalid image URL: %v", err)
		} else {
			// Resolve relative URLs against the base URL
			meta.Image = baseURL.ResolveReference(imgURL).String()
		}

		// Download the image with browser-like headers (override Accept for image content)
		imgReq, err := newBrowserRequest(http.MethodGet, meta.Image)
		if err != nil {
			logrus.Warnf("Failed to create image request: %v", err)
		} else {
			imgReq.Header.Set("Accept", "image/avif,image/webp,image/png,image/jpeg,*/*;q=0.8")
			imgResponse, err := doUntrusted(client, imgReq)
			if err != nil {
				logrus.Warnf("Failed to download image: %v", err)
			} else {
				defer imgResponse.Body.Close()

				if imgResponse.StatusCode != http.StatusOK {
					logrus.Warnf("Image download failed with status: %s", imgResponse.Status)
				} else {
					// Check content type
					contentType := imgResponse.Header.Get("Content-Type")
					if !strings.HasPrefix(contentType, "image/") {
						logrus.Warnf("URL returned non-image content type: %s", contentType)
					} else {
						// Read image data with strict size enforcement
						maxImageSize := int64(config.WhatsappSettingMaxImageSize)
						limit := maxImageSize
						if limit < math.MaxInt64 {
							limit++
						}
						imageData, err := io.ReadAll(&io.LimitedReader{R: imgResponse.Body, N: limit})
						if err != nil {
							logrus.Warnf("Failed to read image data: %v", err)
						} else if len(imageData) == 0 {
							logrus.Warn("Downloaded image data is empty")
						} else if int64(len(imageData)) > maxImageSize {
							logrus.Warnf("Downloaded image exceeds max size: %d > %d", len(imageData), maxImageSize)
						} else if err := meta.SetPreviewImage(imageData); err != nil {
							logrus.Warnf("Failed to prepare link preview thumbnail: %v", err)
						}
					}
				}
			}
		}
	}

	return meta, nil
}

// ContainsMention is checking if message contains mention, then return only mention without @
func ContainsMention(message string) []string {
	// Regular expression to find all phone numbers after the @ symbol
	re := regexp.MustCompile(`@(\d+)`)
	matches := re.FindAllStringSubmatch(message, -1)

	var phoneNumbers []string
	// Loop through the matches and extract the phone numbers
	for _, match := range matches {
		if len(match) > 1 {
			phoneNumbers = append(phoneNumbers, match[1])
		}
	}
	return phoneNumbers
}

func DownloadImageFromURL(ctx context.Context, rawURL string) ([]byte, string, error) {
	return downloadMediaBytes(ctx, rawURL, "image")
}

// DownloadStickerFromURL also accepts GIF sources for the sticker converter.
func DownloadStickerFromURL(ctx context.Context, rawURL string) ([]byte, string, error) {
	return downloadMediaBytes(ctx, rawURL, "sticker")
}

func DownloadAudioFromURL(ctx context.Context, rawURL string) ([]byte, string, error) {
	return downloadMediaBytes(ctx, rawURL, "audio")
}

func DownloadVideoFromURL(ctx context.Context, rawURL string) ([]byte, string, error) {
	return downloadMediaBytes(ctx, rawURL, "video")
}

func DownloadFileFromURL(ctx context.Context, rawURL string) ([]byte, string, error) {
	return downloadMediaBytes(ctx, rawURL, "file")
}

func downloadMediaBytes(ctx context.Context, rawURL, kind string) ([]byte, string, error) {
	var buf bytes.Buffer
	name, err := downloadMedia(ctx, rawURL, kind, &buf)
	if err != nil {
		return nil, "", err
	}
	return buf.Bytes(), name, nil
}

// DownloadVideoToFile stages the source for ffmpeg without buffering a second
// copy in memory. The caller supplies a fresh path in its private work directory.
func DownloadVideoToFile(ctx context.Context, rawURL, path string) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = downloadMedia(ctx, rawURL, "video", file)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}

// MediaDownloadError contains only local descriptions and numeric values.
// Other download errors can include signed URLs and must stay private.
type MediaDownloadError string

func (e MediaDownloadError) Error() string { return string(e) }

func downloadMedia(ctx context.Context, rawURL, kind string, dst io.Writer) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	resp, err := doUntrusted(newUntrustedHTTPClient(30*time.Second), req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", MediaDownloadError(fmt.Sprintf("HTTP request failed with status: %d", resp.StatusCode))
	}

	// Use the path alone. A signed query can contain slashes and secrets.
	path := strings.ReplaceAll(req.URL.Path, "\\", "/")
	name := filepath.Base(path)
	// URL.Path is already decoded. WhatsApp displays document names verbatim.
	// Keep the escaped form for other media and unsafe document names.
	if kind != "file" || !utf8.ValidString(name) || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		name = url.PathEscape(name)
	}
	if path == "" || strings.HasSuffix(path, "/") || name == "." || name == ".." {
		name = fmt.Sprintf("%s_%d", kind, time.Now().Unix())
		if kind == "video" {
			name += ".mp4"
		}
	}
	contentType, _, _ := strings.Cut(resp.Header.Get("Content-Type"), ";")
	contentType = strings.ToLower(strings.TrimSpace(contentType))
	switch kind {
	case "image", "sticker":
		// CDN paths need not include an extension. Use the supported MIME
		// type to supply one for image encoding and reject other formats.
		ext := map[string]string{
			"image/jpeg": ".jpg", "image/jpg": ".jpg", "image/png": ".png", "image/webp": ".webp",
		}[contentType]
		if kind == "sticker" && contentType == "image/gif" {
			ext = ".gif"
		}
		if !strings.HasPrefix(contentType, "image/") {
			return "", MediaDownloadError("invalid content type: expected an image")
		}
		if ext == "" {
			return "", MediaDownloadError("unsupported file type for image download")
		}
		current := strings.ToLower(filepath.Ext(name))
		if current != ext && !(current == ".jpeg" && ext == ".jpg") {
			name = kind + ext
		}
	case "video":
		switch contentType {
		case "video/mp4", "video/x-matroska", "video/avi", "video/x-msvideo":
		default:
			return "", fmt.Errorf("invalid content type: %s", contentType)
		}
	case "audio":
		// Chatwoot can serve audio with a generic or container content type.
		// Leave detection to resolveAudioMIME, as for inline uploads.
		containers := []string{"video/mp4", "video/webm", "application/ogg", "application/x-mpeg"}
		if !strings.HasPrefix(contentType, "audio/") && !slices.Contains(containers, contentType) {
			logrus.Warnf("DownloadAudioFromURL: unexpected content type '%s', proceeding anyway", contentType)
		}
	}

	maxSize := min(config.MediaUploadLimit(kind), config.WhatsappSettingMaxDownloadSize)
	if resp.ContentLength > maxSize {
		return "", MediaDownloadError(fmt.Sprintf("%s size %d exceeds maximum allowed size %d", kind, resp.ContentLength, maxSize))
	}
	// Content-Length can be missing or inaccurate, including after decompression.
	limit := maxSize
	if limit < math.MaxInt64 {
		limit++
	}
	if buf, ok := dst.(*bytes.Buffer); ok && resp.ContentLength > 0 {
		// Limit what an untrusted header can reserve before any data arrives.
		// Halve the hint so the buffer's doubling still lands near the file size.
		hint := resp.ContentLength
		for hint > (256<<10)-bytes.MinRead {
			hint /= 2
		}
		// The spare bytes let ReadFrom see EOF without doubling the buffer.
		buf.Grow(int(hint) + bytes.MinRead)
	}
	n, err := io.Copy(dst, io.LimitReader(resp.Body, limit))
	if err != nil {
		return "", err
	}
	if n > maxSize {
		return "", MediaDownloadError(fmt.Sprintf("%s exceeds maximum allowed size %d", kind, maxSize))
	}
	return name, nil
}

// FormatBusinessHourTime converts minutes after midnight, as WhatsApp sends business hours (e.g., 540, 1080), to HH:MM format (e.g., "09:00", "18:00")
func FormatBusinessHourTime(timeValue any) string {
	var timeInt int

	switch v := timeValue.(type) {
	case int:
		timeInt = v
	case int32:
		timeInt = int(v)
	case int64:
		timeInt = int(v)
	case uint:
		timeInt = int(v)
	case uint32:
		timeInt = int(v)
	case uint64:
		timeInt = int(v)
	case string:
		parsed, err := strconv.Atoi(v)
		if err != nil {
			return v // Return as-is if it's already a string and can't be parsed
		}
		timeInt = parsed
	default:
		return fmt.Sprintf("%v", timeValue) // Return as-is for unknown types
	}

	// Extract hours and minutes
	hours := timeInt / 60
	minutes := timeInt % 60

	return fmt.Sprintf("%02d:%02d", hours, minutes)
}

// UniqueStrings removes duplicate strings from a slice while preserving order
func UniqueStrings(input []string) []string {
	seen := make(map[string]bool)
	result := []string{}
	for _, s := range input {
		if !seen[s] {
			seen[s] = true
			result = append(result, s)
		}
	}
	return result
}
