package usecase

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"math"
	"math/bits"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	domainSend "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/metrics"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/validations"
	"github.com/disintegration/imaging"
	fiberUtils "github.com/gofiber/utils/v2"
	"github.com/sirupsen/logrus"
	"github.com/valyala/fasthttp"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

// webpCanvasSizeRegex is compiled once at package level for efficiency
var webpCanvasSizeRegex = regexp.MustCompile(`Canvas size:\s*(\d+)\s*x\s*(\d+)`)

const hdImageMaxEdge = 2560

// compressedImageMaxEdge is the width of the legacy compress=true send. The
// derived height is capped at hdImageMaxEdge so a narrow source cannot grow a
// fixed width into a multi-megapixel height.
const compressedImageMaxEdge = 600

// stickerMaxEdge is the longest side of a static sticker before WebP conversion.
const stickerMaxEdge = 512

type videoMetadata struct {
	Width   uint32
	Height  uint32
	Seconds uint32
}

func resizeImageForHD(src image.Image) image.Image {
	return imaging.Fit(src, hdImageMaxEdge, hdImageMaxEdge, imaging.Lanczos)
}

func prepareImageForSend(src image.Image, compress, hd bool) (image.Image, bool) {
	if hd {
		return resizeImageForHD(src), true
	}
	if compress {
		return utils.FitBox(src, compressedImageMaxEdge, hdImageMaxEdge), true
	}
	return src, false
}

// Encode using the decoded format. Upload names can be long, extensionless
// or use a valid alias such as .jfif, and need never become local paths.
func prepareImageUpload(data []byte, compress, hd bool) ([]byte, image.Image, error) {
	src, format, err := utils.DecodeImageWithinBudget(bytes.NewReader(data), imaging.AutoOrientation(hd))
	if err != nil {
		// Original mode may send an oversized image without a thumbnail.
		if !compress && !hd && format != "webp" && errors.Is(err, utils.ErrImageTooLarge) {
			return data, nil, nil
		}
		return nil, nil, err
	}
	prepared, processed := prepareImageForSend(src, compress, hd)
	if !processed && format != "webp" {
		return data, src, nil
	}
	// WebP URLs are converted to PNG. HD always uses JPEG quality 92.
	output := imaging.PNG
	if hd || format == "jpeg" {
		output = imaging.JPEG
	}
	var opts []imaging.EncodeOption
	if hd {
		opts = append(opts, imaging.JPEGQuality(92))
	}
	var encoded bytes.Buffer
	if err := imaging.Encode(&encoded, prepared, output, opts...); err != nil {
		return nil, nil, err
	}
	// The thumbnail needs far fewer pixels than even the resized image.
	return encoded.Bytes(), prepared, nil
}

// videoThumbnailFFmpegArgs extracts one frame already fitted inside the
// 100x512 thumbnail box. force_original_aspect_ratio=decrease does not
// enlarge a short edge to fill the box.
func videoThumbnailFFmpegArgs(inputPath, outputPath string) []string {
	return []string{
		"-protocol_whitelist", "file",
		"-format_whitelist", "mov,matroska,avi",
		// One frame needs one decoder. FFmpeg otherwise buffers a frame per CPU.
		"-threads", "1",
		"-i", inputPath,
		"-vframes", "1",
		"-vf", "scale=100:512:force_original_aspect_ratio=decrease",
		outputPath,
	}
}

func extractVideoThumbnail(ctx context.Context, source string) (image.Image, error) {
	frame := filepath.Join(filepath.Dir(source), "frame.png")
	cmd, err := sendFFmpegCommand(ctx, videoThumbnailFFmpegArgs(source, frame)...)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", exec.ErrNotFound, err)
	}
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return openVideoThumbnail(frame)
}

// openVideoThumbnail decodes a frame only after its header fits the shared
// pixel budget, then fits it inside the thumbnail box.
func openVideoThumbnail(path string) (image.Image, error) {
	img, err := utils.DecodeImageFileWithinBudget(path)
	if err != nil {
		return nil, err
	}
	return utils.FitThumbnail(img), nil
}

// openStickerImage decodes a sticker only after its header fits the shared
// pixel budget.
func openStickerImage(path string) (image.Image, error) {
	return utils.DecodeImageFileWithinBudget(path)
}

func buildHDVideoFFmpegArgs(inputPath, outputPath string) []string {
	return []string{
		"-i", inputPath,
		"-c:v", "libx264",
		"-crf", "23",
		"-preset", "fast",
		"-vf", "scale='min(1280,iw)':'min(1280,ih)':force_original_aspect_ratio=decrease:force_divisible_by=2",
		"-pix_fmt", "yuv420p",
		"-c:a", "aac",
		"-b:a", "128k",
		"-movflags", "+faststart",
		"-y",
		outputPath,
	}
}

// buildStickerWebPFFmpegArgs converts a single still PNG into a static WebP sticker.
// It must not pass -vsync: ffmpeg deprecated it in 5.1 and removed it in 9.0, and
// frame-rate sync does nothing for a one-frame input anyway.
func buildStickerWebPFFmpegArgs(inputPath, outputPath string) []string {
	return []string{
		"-y",
		"-i", inputPath,
		"-vcodec", "libwebp",
		"-lossless", "0",
		"-compression_level", "6",
		"-q:v", "60",
		"-preset", "default",
		"-loop", "0",
		"-an",
		outputPath,
	}
}

func buildVideoTranscodeArgs(inputPath, outputPath string, compress, hd bool) ([]string, bool) {
	if hd {
		return buildHDVideoFFmpegArgs(inputPath, outputPath), true
	}
	if !compress {
		return nil, false
	}
	return []string{
		"-i", inputPath,
		"-c:v", "libx264",
		"-crf", "28",
		"-preset", "fast",
		"-vf", "scale=720:-2",
		"-c:a", "aac",
		"-b:a", "128k",
		"-movflags", "+faststart",
		"-y",
		outputPath,
	}, true
}

func parseVideoMetadata(data []byte) (videoMetadata, error) {
	var probe struct {
		Streams []struct {
			Width    uint32 `json:"width"`
			Height   uint32 `json:"height"`
			Duration string `json:"duration"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return videoMetadata{}, err
	}

	var metadata videoMetadata
	if len(probe.Streams) > 0 {
		metadata.Width = probe.Streams[0].Width
		metadata.Height = probe.Streams[0].Height
	}
	durationText := probe.Format.Duration
	if durationText == "" || durationText == "N/A" {
		if len(probe.Streams) > 0 {
			durationText = probe.Streams[0].Duration
		}
	}
	if duration, err := strconv.ParseFloat(durationText, 64); err == nil && duration > 0 {
		metadata.Seconds = uint32(duration)
	}
	return metadata, nil
}

func getVideoMetadata(ctx context.Context, videoPath string) videoMetadata {
	output, err := runFFProbe(ctx,
		"-v", "error",
		"-select_streams", "v:0",
		"-show_entries", "stream=width,height,duration:format=duration",
		"-of", "json",
		videoPath,
	)
	if err != nil {
		logrus.Warnf("Failed to get video metadata: %v", err)
		return videoMetadata{}
	}
	metadata, err := parseVideoMetadata(output)
	if err != nil {
		logrus.Warnf("Failed to parse video metadata: %v", err)
		return videoMetadata{}
	}
	return metadata
}

type sendStore interface {
	messageLookup
	GetMessageByIDChatAndDevice(deviceID, chatJID, id string) (*domainChatStorage.Message, error)
	domainChatStorage.SentMessageStore
	domainChatStorage.MediaUpdater
	domainChatStorage.SendPacingStore
}

// A pacing lookup failed before dispatch. Keep the original API error text.
type pacingReadError struct{ error }

func (e pacingReadError) Unwrap() error { return e.error }

type serviceSend struct {
	chatStorageRepo sendStore
	pending         sync.WaitGroup
	webhookSlots    chan struct{}
	pacing          *whatsapp.SendPacing

	validateRecipient func(*whatsmeow.Client, string) (types.JID, error)
	sendMessage       func(*whatsmeow.Client, context.Context, types.JID, *waE2E.Message, ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error)

	// Forward re-upload seams; nil uses the real whatsmeow/CDN implementations.
	extractMediaFn         extractMediaFunc
	requestMediaReuploadFn requestMediaReuploadFunc
	fetchReuploadedMediaFn fetchReuploadedMediaFunc
	uploadMediaFn          func(ctx context.Context, client *whatsmeow.Client, mediaType whatsmeow.MediaType, media []byte, recipient types.JID) (whatsmeow.UploadResponse, error)
}

func NewSendService(chatStorageRepo sendStore) *serviceSend {
	service := &serviceSend{
		sendMessage:     whatsapp.SendMessage,
		chatStorageRepo: chatStorageRepo,
		pacing:          whatsapp.Pacing,
	}
	if config.WhatsappWebhookIncludeOutgoing {
		// Match the incoming pool's capacity without taking slots from device events.
		service.webhookSlots = make(chan struct{}, 64)
	}
	return service
}

// Wait drains acknowledged sends after the HTTP server and scheduler stop.
func (s *serviceSend) Wait() { s.pending.Wait() }

// sendRequestExtras returns the options a send carries in its context, merged
// with any caller-supplied extra. whatsmeow accepts only one SendRequestExtra.
// A caller may pin the WhatsApp message id (the Chatwoot bridge and the
// scheduler derive it before dispatch); otherwise whatsmeow generates one.
// Caller fields, such as interactive additional nodes, are kept. A caller id
// wins over the context id.
func sendRequestExtras(ctx context.Context, extra ...whatsmeow.SendRequestExtra) []whatsmeow.SendRequestExtra {
	if len(extra) == 0 {
		if messageID := whatsapp.SendMessageIDFromContext(ctx); messageID != "" {
			return []whatsmeow.SendRequestExtra{{ID: messageID}}
		}
		return nil
	}
	merged := append([]whatsmeow.SendRequestExtra(nil), extra...)
	if merged[0].ID == "" {
		if messageID := whatsapp.SendMessageIDFromContext(ctx); messageID != "" {
			merged[0].ID = messageID
		}
	}
	return merged
}

// Snapshot the sender before network I/O. The slot can be re-paired while
// SendMessage is running or before the background writer acquires SQLite.
func sentMessageDevice(ctx context.Context, client *whatsmeow.Client) *whatsapp.DeviceInstance {
	slot, _ := whatsapp.DeviceFromContext(ctx)
	if slot == nil {
		slot = whatsapp.NewDeviceInstance("", client, nil)
	}
	sender := slot.PairedSender()
	if sender == nil || sender.GetClient() != client {
		return nil
	}
	return sender
}

// wrapSendMessage sends the message and stores it after acknowledgement.
// whatsmeow handles the trusted-contact (tctoken) lifecycle internally; a 463
// "reach-out timelock" rejection is a WhatsApp server-side restriction that the
// client cannot retry around, so it is surfaced as-is via normalizeSendError.
func (service *serviceSend) wrapSendMessage(ctx context.Context, client *whatsmeow.Client, recipient types.JID, msg *waE2E.Message, content string, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
	return service.sendAndStore(ctx, client, recipient, msg, content, nil, extra...)
}

func (service *serviceSend) sendAndStore(ctx context.Context, client *whatsmeow.Client, recipient types.JID, msg *waE2E.Message, content string, file []byte, extra ...whatsmeow.SendRequestExtra) (ts whatsmeow.SendResponse, err error) {
	sender := sentMessageDevice(ctx, client)
	releaseSender, ok := sender.BeginSend()
	if !ok {
		return whatsmeow.SendResponse{}, pkgError.ErrNotLoggedIn
	}
	// Transfer both reservations to the writer only after a successful send.
	// A panic recovered by REST or the worker must also release them.
	release := releaseSender
	writing := false
	defer func() {
		if !writing {
			release()
		}
	}()
	attempt, _ := ctx.Value(blastAttemptKey{}).(*blastAttempt)
	if attempt != nil {
		// Never send a blast twice to one WhatsApp recipient, even from two rows.
		reserved, err := attempt.repo.ReserveBlastRecipient(sender.ID(), attempt.id,
			whatsapp.SendMessageIDFromContext(ctx), recipient.ToNonAD().String())
		if err != nil {
			logrus.WithError(err).WithField("blast_id", attempt.id).Warn("failed to reserve blast recipient")
			return whatsmeow.SendResponse{}, errBlastReservation
		}
		if !reserved {
			return whatsmeow.SendResponse{}, errBlastDuplicate
		}
	}
	// Bound pre-dispatch waits by the invite lifetime, but let an in-flight
	// send wait for its acknowledgement under the original request deadline.
	dispatchCtx := ctx
	invite := msg.GetGroupInviteMessage()
	if invite != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadlineCause(ctx, time.Unix(invite.GetInviteExpiration(), 0), whatsapp.ErrSendExpired)
		defer cancel()
		defer func() {
			if errors.Is(err, context.DeadlineExceeded) && context.Cause(ctx) == whatsapp.ErrSendExpired {
				err = whatsapp.ErrSendExpired
			}
		}()
	}
	// An Idempotency-Key pins the message id; a repeat returns the first send.
	ctx, prior, finish, err := beginIdempotentSend(ctx, service.chatStorageRepo, sender.JID(), recipient)
	if err != nil {
		return whatsmeow.SendResponse{}, err
	}
	var acknowledged *sentRecord
	defer func() { finish(acknowledged) }()

	store := func(ts whatsmeow.SendResponse, text string, payload *waE2E.Message) error {
		storeCtx, cancel := context.WithTimeout(whatsapp.ContextWithDevice(context.WithoutCancel(ctx), sender), 15*time.Second)
		defer cancel()
		return whatsapp.StoreSentMessage(storeCtx, service.chatStorageRepo, ts.ID, sender.JID(), recipient.String(), text, ts.Timestamp, payload)
	}
	poll := msg.GetPollCreationMessage() != nil
	if prior != nil {
		// Repair only the original acknowledged poll. A changed retry payload
		// must never replace its options or cause another send or webhook.
		if p := prior.pendingPoll; poll && p != nil {
			err := store(prior.resp, "📊 "+p.GetName(), &waE2E.Message{PollCreationMessage: p})
			if errors.Is(err, whatsapp.ErrStoreSentMessage) {
				return prior.resp, err
			}
			prior.pendingPoll = nil
			acknowledged = prior
		}
		if utils.IsGroupStatus(msg) {
			return prior.resp, prior.storeErr
		}
		return prior.resp, nil
	}
	if poll && whatsapp.IdempotencyKeyFromContext(ctx) != "" {
		if err := pinPollSecret(ctx, sender, recipient, msg); err != nil {
			return whatsmeow.SendResponse{}, err
		}
	}
	// Reserve capacity before sending. A full pool must not strand an
	// acknowledged message or leave an unbounded queue of waiting writers.
	var hook *whatsapp.OutgoingWebhook
	if service.webhookSlots != nil {
		select {
		case service.webhookSlots <- struct{}{}:
			release = func() {
				<-service.webhookSlots
				releaseSender()
			}
		case <-ctx.Done():
			return whatsmeow.SendResponse{}, ctx.Err()
		}
		hook = whatsapp.PrepareOutgoingWebhook(ctx, sender)
	}
	if err := ctx.Err(); err != nil {
		return whatsmeow.SendResponse{}, err
	}
	// Last step before dispatch, so a replay or a local failure costs no allowance.
	ctx = whatsapp.ContextWithPacingID(ctx, sender, extra...)
	hold, err := service.pacing.Reserve(ctx, service.chatStorageRepo, sender, recipient)
	if err != nil {
		if _, limited := errors.AsType[pkgError.SendPacingError](err); limited {
			return whatsmeow.SendResponse{}, err
		}
		if attempt != nil {
			logrus.WithError(err).WithField("blast_id", attempt.id).Warn("failed to read the send allowance of a blast recipient")
			return whatsmeow.SendResponse{}, errBlastReservation
		}
		return whatsmeow.SendResponse{}, pacingReadError{err}
	}
	if invite != nil {
		if time.Now().Unix() >= invite.GetInviteExpiration() {
			hold.Finish(whatsmeow.SendResponse{}, whatsapp.ErrSendExpired)
			return whatsmeow.SendResponse{}, whatsapp.ErrSendExpired
		}
		ctx = whatsapp.ContextWithSendMessageID(dispatchCtx, whatsapp.SendMessageIDFromContext(ctx))
	}
	if attempt != nil {
		attempt.dispatched = true
	}
	ts, err = service.sendMessage(client, ctx, recipient, msg, sendRequestExtras(ctx, extra...)...)
	hold.Finish(ts, err)
	if err != nil {
		// In the pinned whatsmeow SendMessage, a phone-to-LID lookup wraps
		// its error after setting ID, before setting Chat/Sender or writing a
		// message. A disconnect during retryFrame already has a Chat.
		if attempt != nil && recipient.Server == types.DefaultUserServer &&
			ts.ID != "" && ts.ID == whatsapp.SendMessageIDFromContext(ctx) &&
			ts.Chat.IsEmpty() && ts.Sender.IsEmpty() && errors.Unwrap(err) != nil && offlineBeforeSend(err) {
			attempt.dispatched = false
		}
		err = normalizeSendError(err)
		// A 463 can arrive without a restriction event. Pause the account
		// captured before SendMessage, even if the slot has since re-paired.
		// A Blast persists the pause in the same transaction as its outcome.
		if attempt == nil && errors.Is(err, pkgError.ErrWaReachoutTimelock) {
			if repo := sender.GetChatStorage(); repo != nil {
				if pauseErr := repo.PauseBlastsByAccount(sender.JID(), blastReachoutReason); pauseErr != nil {
					logrus.WithError(pauseErr).Warn("blast account pause pending")
				}
			}
		}
		return whatsmeow.SendResponse{}, err
	}
	acknowledged = &sentRecord{resp: ts, recipient: recipient.String(), animatedSticker: msg.GetStickerMessage().GetIsAnimated()}
	metrics.Inc(metrics.MessagesSent, "device_id", sender.ID())

	mirror := whatsapp.PrepareRESTSendMirror(ctx, recipient, msg, ts, file)

	// Preserve the acknowledgement even if local storage is unavailable.
	// Only failed polls need their original options for a storage-only replay.
	var storeErr error
	if poll {
		if err := store(ts, content, msg); err != nil {
			logrus.WithError(err).Warn("Failed to store sent poll")
			if errors.Is(err, whatsapp.ErrStoreSentMessage) {
				p := msg.GetPollCreationMessage()
				acknowledged.pendingPoll = &waE2E.PollCreationMessage{
					Name: p.Name, Options: p.Options, SelectableOptionsCount: p.SelectableOptionsCount,
				}
				storeErr = err
			}
		}
		if mirror == nil && hook == nil {
			return ts, storeErr
		}
	}
	stored := poll
	if utils.IsGroupStatus(msg) {
		// A revoke finds out from the stored row that the target is a group status,
		// so write it before the caller learns the ID. A failed write is retried below.
		err := store(ts, content, msg)
		stored = err == nil
		if errors.Is(err, whatsapp.ErrStoreSentMessage) {
			storeErr = err
			acknowledged.storeErr = err
		}
	}
	service.pending.Go(func() {
		defer release()
		if !stored {
			err := store(ts, content, msg)
			if err != nil && mirror != nil {
				err = store(ts, content, msg)
			}
			if err != nil {
				logrus.Warnf("Failed to store sent message %s to %s: %v", ts.ID, recipient.String(), err)
			}
		}
		if mirror != nil {
			mirror()
		}
		if hook == nil {
			return
		}
		webhookCtx, cancel := context.WithTimeout(whatsapp.ContextWithDevice(context.WithoutCancel(ctx), sender), whatsapp.MessageWebhookTimeout)
		defer cancel()
		if err := hook.ForwardSentMessage(webhookCtx, client, recipient, msg, ts); err != nil {
			logrus.Warnf("Failed to forward sent message %s to webhook: %v", ts.ID, err)
		}
	})
	writing = true

	return ts, storeErr
}

// normalizeStoredSender renders a stored sender in the plain user form a quote's
// Participant requires.
//
// The reader cannot trust what is persisted. Rows written before senders were
// normalised on the way in still carry AD/device identity
// ("628123456789:32@s.whatsapp.net"), and a device-suffixed JID matches no
// participant of a chat, so the recipient cannot attribute the quoted message.
// Normalising here covers those rows without a migration, and mirrors
// RevokeMessage, which parses and LID-normalises a stored sender for the same
// reason. A value that will not parse is passed through untouched.
func normalizeStoredSender(ctx context.Context, sender string) string {
	// ParseJID does not report failure on a malformed value — it appends the
	// default server, so "not-a-jid" becomes "not-a-jid@s.whatsapp.net". Only
	// touch a value that already carries one, so anything else survives verbatim
	// instead of being rewritten into a different unusable form.
	if !strings.Contains(sender, "@") {
		return sender
	}
	parsed, err := utils.ParseJID(sender)
	if err != nil {
		logrus.Warnf("Could not parse stored sender %q for reply context: %v", sender, err)
		return sender
	}
	return whatsapp.NormalizeJIDFromLID(ctx, parsed, whatsapp.ClientFromContext(ctx)).ToNonAD().String()
}

// sendContext applies the same device-scoped chat timer to every message type.
// An explicit zero overrides the chat timer, including for scheduled sends.
func (service *serviceSend) sendContext(ctx context.Context, recipient types.JID, request domainSend.BaseRequest, replyID *string) *waE2E.ContextInfo {
	info := &waE2E.ContextInfo{}
	if request.Duration != nil {
		info.Expiration = proto.Uint32(uint32(*request.Duration))
	} else if expiration := service.getDefaultEphemeralExpiration(ctx, chatKeys(request.Phone, recipient)...); expiration != 0 {
		info.Expiration = proto.Uint32(expiration)
	}
	if request.IsForwarded {
		info.IsForwarded = proto.Bool(true)
		info.ForwardingScore = proto.Uint32(100)
	}
	return service.mergeReplyContext(ctx, info, replyID, recipient)
}

// A selection must quote a menu in the recipient's chat. Message IDs alone
// can match unrelated chats on the same device.
func (service *serviceSend) interactiveReplyContext(ctx context.Context, req domainSend.InteractiveReplyRequest, to types.JID) (*waE2E.ContextInfo, error) {
	deviceID := storageDeviceID(ctx)
	client := whatsapp.ClientFromContext(ctx)
	if deviceID == "" || service.chatStorageRepo == nil || client == nil || client.Store == nil {
		return nil, fmt.Errorf("cannot quote a menu without device-scoped chat storage")
	}
	to = to.ToNonAD()
	alias, aliasErr := counterpartJID(ctx, client.Store.LIDs, to)
	// Live timer updates follow the resolved chat. The menu itself can
	// still belong to the LID explicitly selected by the caller.
	timerKeys := [2]types.JID{to, alias.ToNonAD()}
	menuKeys := timerKeys
	if requested := utils.FormatJID(req.Phone); requested.Server == types.HiddenUserServer && requested != to {
		if aliasErr != nil {
			return nil, aliasErr
		}
		if requested != timerKeys[1] {
			return nil, pkgError.ValidationError("reply chat no longer matches the recipient")
		}
		menuKeys = [2]types.JID{requested, to}
	}

	var message *domainChatStorage.Message
	var settings *domainChatStorage.Chat
	var err error
	for i, chat := range menuKeys {
		if chat.IsEmpty() {
			break
		}
		if message == nil {
			message, err = service.chatStorageRepo.GetMessageByIDChatAndDevice(deviceID, chat.String(), req.ReplyMessageID)
			if err != nil {
				return nil, err
			}
		}
		// A known zero explicitly disables disappearing messages.
		if settings == nil || settings.TimerPending {
			settings, err = service.chatStorageRepo.GetChatByDevice(deviceID, timerKeys[i].String())
			if err != nil {
				return nil, err
			}
		}
	}
	// An exact match with a known timer needs no reverse mapping.
	if aliasErr != nil && (message == nil || settings == nil || settings.TimerPending) {
		return nil, aliasErr
	}
	if message == nil {
		return nil, pkgError.ValidationError("reply_message_id not found for this device and chat")
	}
	info := &waE2E.ContextInfo{
		StanzaID:      proto.String(req.ReplyMessageID),
		Participant:   proto.String(normalizeStoredSender(ctx, message.Sender)),
		QuotedMessage: &waE2E.Message{Conversation: proto.String(message.Content)},
	}
	if settings != nil && !settings.TimerPending && settings.EphemeralExpiration != 0 {
		info.Expiration = proto.Uint32(settings.EphemeralExpiration)
	}
	return info, nil
}

// mergeReplyContext quotes a stored message. When that message lives in a group
// and the reply goes to another chat ("reply privately" in WhatsApp), the quote
// also carries the group as RemoteJID, so the recipient's client labels it with
// the group and tapping it opens the original message there.
func (service *serviceSend) mergeReplyContext(ctx context.Context, contextInfo *waE2E.ContextInfo, replyMessageID *string, recipient types.JID) *waE2E.ContextInfo {
	if replyMessageID == nil || *replyMessageID == "" {
		return contextInfo
	}

	// Scope the reply lookup to the active device so a message ID from another
	// device cannot be bound as quote context (see usecase AGENTS.md).
	message, err := service.chatStorageRepo.GetMessageByIDAndDevice(storageDeviceID(ctx), *replyMessageID)
	if err != nil {
		logrus.Warnf("Error retrieving reply message ID %s: %v, continuing without reply context", *replyMessageID, err)
		return contextInfo
	}
	if message == nil {
		logrus.Warnf("Reply message ID %s not found in storage, continuing without reply context", *replyMessageID)
		return contextInfo
	}

	if !whatsapp.ReplyChatAllowed(ctx, recipient.String(), message.ChatJID) {
		return contextInfo
	}

	if contextInfo == nil {
		contextInfo = &waE2E.ContextInfo{}
	}
	contextInfo.StanzaID = replyMessageID
	contextInfo.Participant = proto.String(normalizeStoredSender(ctx, message.Sender))
	contextInfo.QuotedMessage = &waE2E.Message{
		Conversation: proto.String(message.Content),
	}
	if remote := privateReplyRemoteJID(message.ChatJID, recipient); remote != "" {
		contextInfo.RemoteJID = proto.String(remote)
	}
	return contextInfo
}

// privateReplyRemoteJID returns the group JID of a quoted group message when
// the reply is sent to a different chat. Replies inside the same chat, and
// quotes from 1:1 chats (stored under either the phone or the LID JID), keep
// RemoteJID empty.
func privateReplyRemoteJID(quotedChatJID string, recipient types.JID) string {
	quoted, err := types.ParseJID(quotedChatJID)
	if err != nil || quoted.Server != types.GroupServer {
		return ""
	}
	if quoted.ToNonAD() == recipient.ToNonAD() {
		return ""
	}
	return quoted.ToNonAD().String()
}

// withAllowReshare marks a status post as reshareable. Without
// FeatureEligibilities.CanBeReshared, viewers get no reshare button, even when
// the poster's status privacy allows resharing.
func withAllowReshare(contextInfo *waE2E.ContextInfo, allowReshare bool) *waE2E.ContextInfo {
	if !allowReshare {
		return contextInfo
	}
	if contextInfo == nil {
		contextInfo = &waE2E.ContextInfo{}
	}
	contextInfo.FeatureEligibilities = &waE2E.ContextInfo_FeatureEligibilities{CanBeReshared: proto.Bool(true)}
	return contextInfo
}

func normalizeSendError(err error) error {
	if err == nil {
		return nil
	}
	if whatsapp.IsReachoutTimelockError(err) {
		return pkgError.ErrWaReachoutTimelock
	}
	if errors.Is(err, whatsmeow.ErrNoPermissionInGroup) {
		return pkgError.GroupAdminRequiredError("only admins can post a status in this group")
	}
	return err
}

// Validated status colors are opaque RGB. Omitted fields leave WhatsApp defaults intact.
func statusColor(color string) *uint32 {
	if color == "" {
		return nil
	}
	rgb, _ := strconv.ParseUint(color[1:], 16, 24)
	return proto.Uint32(0xff000000 | uint32(rgb))
}

func (service *serviceSend) SendText(ctx context.Context, request domainSend.MessageRequest) (response domainSend.GenericResponse, err error) {
	err = validations.ValidateSendMessage(ctx, request)
	if err != nil {
		return response, err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return response, pkgError.ErrWaCLI
	}

	dataWaRecipient, err := service.resolveRecipient(ctx, client, request.BaseRequest.Phone)
	if err != nil {
		return response, err
	}

	info := service.sendContext(ctx, dataWaRecipient, request.BaseRequest, request.ReplyMessageID)
	info.MentionedJID = service.resolveMentions(ctx, request.Message, request.Mentions, dataWaRecipient)
	msg := &waE2E.Message{
		ExtendedTextMessage: &waE2E.ExtendedTextMessage{
			Text:           proto.String(request.Message),
			BackgroundArgb: statusColor(request.BackgroundColor),
			TextArgb:       statusColor(request.TextColor),
			ContextInfo:    withAllowReshare(info, request.AllowReshare),
		},
	}

	if request.Font != "" {
		msg.ExtendedTextMessage.Font = waE2E.ExtendedTextMessage_FontType(waE2E.ExtendedTextMessage_FontType_value[strings.ToUpper(request.Font)]).Enum()
	}
	var extra whatsmeow.SendRequestExtra
	if request.AsGroupStatus {
		msg, extra = asGroupStatus(msg)
	}
	ts, err := service.wrapSendMessage(ctx, client, dataWaRecipient, msg, request.Message, extra)
	if errors.Is(err, whatsapp.ErrStoreSentMessage) {
		return unstoredGroupStatus(ts, dataWaRecipient), nil
	}
	if err != nil {
		return response, err
	}

	response.RecipientJID = dataWaRecipient.String()
	response.MessageID = ts.ID
	response.Status = fmt.Sprintf("Message sent to %s (server timestamp: %s)", request.Phone, ts.Timestamp.String())
	return response, nil
}

func mediaReceipt(ts whatsmeow.SendResponse, action, phone, recipient string) domainSend.GenericResponse {
	return domainSend.GenericResponse{MessageID: ts.ID, RecipientJID: recipient,
		Status: fmt.Sprintf("%s %s (server timestamp: %s)", action, phone, ts.Timestamp.String())}
}

func (service *serviceSend) SendImage(ctx context.Context, request domainSend.ImageRequest) (response domainSend.GenericResponse, err error) {
	err = validations.ValidateSendImage(ctx, request)
	if err != nil {
		return response, err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return response, pkgError.ErrWaCLI
	}

	dataWaRecipient, err := service.resolveRecipient(ctx, client, request.Phone)
	if err != nil {
		return response, err
	}
	if prior, err := service.completedSend(ctx, client, dataWaRecipient); err != nil {
		return response, err
	} else if prior != nil {
		if prior.storeErr != nil {
			return unstoredGroupStatus(prior.resp, dataWaRecipient), nil
		}
		return mediaReceipt(prior.resp, "Message sent to", request.Phone, dataWaRecipient.String()), nil
	}

	var data []byte
	if request.ImageURL != nil && *request.ImageURL != "" {
		data, _, err = utils.DownloadImageFromURL(ctx, *request.ImageURL)
	} else {
		data, err = utils.ReadMultipartFile(request.Image)
	}
	if err != nil {
		return response, pkgError.InternalServerError("could not read the image")
	}
	dataWaImage, srcImage, err := prepareImageUpload(data, request.Compress, request.HD)
	if err != nil {
		return response, pkgError.InternalServerError(fmt.Sprintf("failed to prepare image: %v", err))
	}
	imageMsg, err := imageMessageForUpload(dataWaImage, srcImage)
	if err != nil {
		return response, pkgError.InternalServerError(err.Error())
	}
	uploadedImage, err := service.uploadMedia(ctx, client, whatsmeow.MediaImage, dataWaImage, dataWaRecipient)
	if err != nil {
		return response, err
	}
	imageMsg.Caption = proto.String(request.Caption)
	imageMsg.ViewOnce = proto.Bool(request.ViewOnce)
	imageMsg.URL = proto.String(uploadedImage.URL)
	imageMsg.DirectPath = proto.String(uploadedImage.DirectPath)
	imageMsg.MediaKey = uploadedImage.MediaKey
	imageMsg.FileEncSHA256 = uploadedImage.FileEncSHA256
	imageMsg.FileSHA256 = uploadedImage.FileSHA256
	msg := &waE2E.Message{ImageMessage: imageMsg}

	info := service.sendContext(ctx, dataWaRecipient, request.BaseRequest, request.ReplyMessageID)
	info.MentionedJID = service.resolveMentions(ctx, request.Caption, request.Mentions, dataWaRecipient)
	msg.ImageMessage.ContextInfo = withAllowReshare(info, request.AllowReshare)

	caption := "🖼️ Image"
	if request.Caption != "" {
		caption = request.Caption
	}
	extra := whatsmeow.SendRequestExtra{MediaHandle: uploadedImage.Handle}
	if request.AsGroupStatus {
		msg, extra = asGroupStatus(msg)
	}
	ts, err := service.wrapSendMessage(ctx, client, dataWaRecipient, msg, caption, extra)
	if errors.Is(err, whatsapp.ErrStoreSentMessage) {
		return unstoredGroupStatus(ts, dataWaRecipient), nil
	}
	if err != nil {
		return response, err
	}

	return mediaReceipt(ts, "Message sent to", request.Phone, dataWaRecipient.String()), nil
}

func imageMessageForUpload(data []byte, thumbnailSource image.Image) (*waE2E.ImageMessage, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("failed to read sent image dimensions: %w", err)
	}
	msg := &waE2E.ImageMessage{
		Mimetype:   proto.String(http.DetectContentType(data)),
		FileLength: proto.Uint64(uint64(len(data))),
		Width:      proto.Uint32(uint32(cfg.Width)),
		Height:     proto.Uint32(uint32(cfg.Height)),
	}
	if thumbnailSource != nil {
		msg.JPEGThumbnail, err = encodeJPEGThumbnail(thumbnailSource)
		if err != nil {
			return nil, fmt.Errorf("failed to encode image thumbnail: %w", err)
		}
	}
	return msg, nil
}

func encodeJPEGThumbnail(src image.Image) ([]byte, error) {
	var encoded bytes.Buffer
	if err := imaging.Encode(&encoded, utils.FitThumbnail(src), imaging.JPEG); err != nil {
		return nil, err
	}
	return encoded.Bytes(), nil
}

func (service *serviceSend) SendFile(ctx context.Context, request domainSend.FileRequest) (response domainSend.GenericResponse, err error) {
	err = validations.ValidateSendFile(ctx, request)
	if err != nil {
		return response, err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return response, pkgError.ErrWaCLI
	}

	dataWaRecipient, err := service.resolveRecipient(ctx, client, request.BaseRequest.Phone)
	if err != nil {
		return response, err
	}
	if prior, err := service.completedSend(ctx, client, dataWaRecipient); err != nil {
		return response, err
	} else if prior != nil {
		return mediaReceipt(prior.resp, "Document sent to", request.Phone, dataWaRecipient.String()), nil
	}

	var (
		fileBytes []byte
		fileName  string
	)

	if request.FileURL != nil && *request.FileURL != "" {
		fileBytes, fileName, err = utils.DownloadFileFromURL(ctx, *request.FileURL)
		if err != nil {
			return response, pkgError.InternalServerError(fmt.Sprintf("failed to download file from URL: %v", err))
		}
	} else if request.File != nil {
		fileBytes, err = utils.ReadMultipartFile(request.File)
		if err != nil {
			return response, pkgError.InternalServerError(fmt.Sprintf("failed to read uploaded document: %v", err))
		}
		fileName = request.File.Filename
	}

	// Send to WA server
	uploadedFile, err := service.uploadMedia(ctx, client, whatsmeow.MediaDocument, fileBytes, dataWaRecipient)
	if err != nil {
		return response, err
	}

	msg := &waE2E.Message{DocumentMessage: buildDocumentMessage(request, fileName, fileBytes, uploadedFile)}

	info := service.sendContext(ctx, dataWaRecipient, request.BaseRequest, request.ReplyMessageID)
	info.MentionedJID = service.resolveMentions(ctx, request.Caption, request.Mentions, dataWaRecipient)
	msg.DocumentMessage.ContextInfo = info

	caption := "📄 Document"
	if fileName != "" {
		caption = "📄 " + fileName
	}
	if request.Caption != "" {
		caption = request.Caption
	}
	ts, err := service.sendAndStore(ctx, client, dataWaRecipient, msg, caption, fileBytes, whatsmeow.SendRequestExtra{MediaHandle: uploadedFile.Handle})
	if err != nil {
		return response, err
	}

	return mediaReceipt(ts, "Document sent to", request.Phone, dataWaRecipient.String()), nil
}

func buildDocumentMessage(request domainSend.FileRequest, fileName string, fileBytes []byte, uploadedFile whatsmeow.UploadResponse) *waE2E.DocumentMessage {
	fileMimeType := request.MIMEType
	if fileMimeType == "" || (request.FileURL != nil && *request.FileURL != "") {
		fileMimeType = resolveDocumentMIME(fileName, fileBytes)
	}
	return &waE2E.DocumentMessage{
		URL:           proto.String(uploadedFile.URL),
		Mimetype:      proto.String(fileMimeType),
		Title:         proto.String(fileName),
		FileSHA256:    uploadedFile.FileSHA256,
		FileLength:    proto.Uint64(uploadedFile.FileLength),
		MediaKey:      uploadedFile.MediaKey,
		FileName:      proto.String(fileName),
		FileEncSHA256: uploadedFile.FileEncSHA256,
		DirectPath:    proto.String(uploadedFile.DirectPath),
		Caption:       proto.String(request.Caption),
		JPEGThumbnail: generateDocumentThumbnail(fileBytes, fileMimeType),
	}
}

// generateDocumentThumbnail creates a JPEG thumbnail for document preview in WhatsApp.
// Supports PDF (via ImageMagick convert or pdftoppm) and image files sent as documents.
// Returns nil if thumbnail generation fails (non-fatal).
func generateDocumentThumbnail(fileBytes []byte, mimeType string) []byte {
	switch {
	case mimeType == "application/pdf":
		return generatePDFThumbnail(fileBytes)
	case strings.HasPrefix(mimeType, "image/"):
		return generateImageDocThumbnail(fileBytes)
	default:
		return nil
	}
}

// generatePDFThumbnail renders the first page of a PDF as a JPEG thumbnail.
// Tries pdftoppm first (from poppler-utils), falls back to ImageMagick convert.
func generatePDFThumbnail(pdfBytes []byte) []byte {
	// Keep the full PDF and any partial renderer output outside /statics.
	dir, err := os.MkdirTemp("", "gowa-pdf-*")
	if err != nil {
		return nil
	}
	defer os.RemoveAll(dir)
	tempPDF := filepath.Join(dir, "source.pdf")
	if err := os.WriteFile(tempPDF, pdfBytes, 0600); err != nil {
		return nil
	}

	pxW, pxH, ok := pdfApprovedRasterPixels(tempPDF)
	if !ok {
		logrus.Warnf("skipping PDF thumbnail: page exceeds render budget or size is unknown")
		return nil
	}

	// Four times the thumbnail box keeps it sharp without rendering, compressing
	// and decoding a full 150 DPI page.
	pxW, pxH = utils.FitBoxSize(pxW, pxH, 4*utils.ThumbnailMaxWidth, 4*utils.ThumbnailMaxHeight)

	// pdftoppm is pinned to an approved pixel size. A missing or failed
	// pdfinfo measurement never reaches this command.
	pdftoppmOut := filepath.Join(dir, "page")
	tempPNG := pdftoppmOut + ".png"
	cmdCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pdftoppm, renderErr := mediaCommand(exec.CommandContext(cmdCtx, "/usr/bin/pdftoppm",
		pdfPopplerArgs(tempPDF, pdftoppmOut, pxW, pxH)...), pdftoppmPathEnv)
	if renderErr == nil {
		renderErr = runExternal(pdftoppm)
	}

	// Fallback to ImageMagick convert. Density and a shrink-only geometry keep
	// the fallback from expanding a narrow page into a tall raster.
	if _, err := os.Stat(tempPNG); renderErr != nil || err != nil {
		convert, err := mediaCommand(exec.CommandContext(cmdCtx, "/usr/bin/convert",
			"-density", "72", "-limit", "width", "8192", "-limit", "height", "8192",
			tempPDF+"[0]", "-resize", "100x512>", "-quality", "85", tempPNG), convertPathEnv)
		if err != nil {
			return nil
		}
		if err := runExternal(convert); err != nil {
			return nil
		}
	}

	// Resize to thumbnail. Reject a render that exceeds the shared pixel budget
	// instead of allocating it.
	srcImage, err := utils.DecodeImageFileWithinBudget(tempPNG)
	if err != nil {
		return nil
	}
	thumb, _ := encodeJPEGThumbnail(srcImage)
	return thumb
}

// generateImageDocThumbnail creates a thumbnail for image files sent as documents.
func generateImageDocThumbnail(imageBytes []byte) []byte {
	srcImage, _, err := utils.DecodeImageWithinBudget(bytes.NewReader(imageBytes))
	if err != nil {
		return nil
	}

	thumb, _ := encodeJPEGThumbnail(srcImage)
	return thumb
}

func resolveDocumentMIME(filename string, fileBytes []byte) string {
	extension := strings.ToLower(filepath.Ext(filename))
	if extension != "" {
		if mimeType, ok := utils.KnownDocumentMIMEByExtension(extension); ok {
			return mimeType
		}

		if mimeType := mime.TypeByExtension(extension); mimeType != "" {
			return mimeType
		}
	}

	return http.DetectContentType(fileBytes)
}

// resolveAudioMIME determines the correct MIME type for audio files.
// It prioritizes file extension-based detection over content sniffing because
// Go's http.DetectContentType returns "application/ogg" for OGG files instead
// of "audio/ogg", which WhatsApp doesn't recognize as a valid audio format.
func resolveAudioMIME(filename string, audioBytes []byte) string {
	extension := strings.ToLower(filepath.Ext(filename))
	if extension != "" {
		if mimeType := mime.TypeByExtension(extension); mimeType != "" {
			return mimeType
		}
	}

	// Fall back to content detection
	detectedMime := http.DetectContentType(audioBytes)

	// Fix known issue: Go's DetectContentType returns "application/ogg" for OGG files
	// but WhatsApp requires "audio/ogg" to recognize it as audio
	if detectedMime == "application/ogg" {
		return "audio/ogg"
	}

	return detectedMime
}

func runFFProbe(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	ffprobe, err := mediaCommand(exec.CommandContext(ctx, "/usr/bin/ffprobe", args...), ffprobePathEnv)
	if err != nil {
		return nil, err
	}
	return ffprobe.Output()
}

// getAudioDuration returns the duration of an audio file in seconds using ffprobe.
// If ffprobe is not available or fails, it returns 0.
func getAudioDuration(ctx context.Context, audioPath string) uint32 {
	output, err := runFFProbe(ctx,
		"-hide_banner",
		"-show_entries", "format=duration",
		"-of", "default=noprint_wrappers=1:nokey=1",
		audioPath,
	)
	if err != nil {
		logrus.Warnf("Failed to get audio duration: %v", err)
		return 0
	}

	// Parse duration string (e.g., "36.266500")
	durationStr := strings.TrimSpace(string(output))
	duration, err := strconv.ParseFloat(durationStr, 64)
	if err != nil {
		logrus.Warnf("Failed to parse audio duration '%s': %v", durationStr, err)
		return 0
	}

	return uint32(duration)
}

// generateWaveform generates a waveform visualization for voice notes using ffmpeg.
// Returns a []byte with 64 amplitude samples (0-100) for WhatsApp UI visualization.
func generateWaveform(ctx context.Context, audioPath string, durationSeconds uint32) []byte {
	// Extract signed 8-bit PCM sized to span the whole note. The reader keeps
	// at most waveformMaxPCMBytes so a highly compressed recording cannot
	// expand into an unbounded buffer.
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd, err := sendFFmpegCommand(ctx, waveformFFmpegArgs(audioPath, durationSeconds)...)
	if err != nil {
		logrus.Warnf("Failed to generate waveform: %v", err)
		return generateDefaultWaveform()
	}
	cmd.Stderr = io.Discard
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		logrus.Warnf("Failed to generate waveform: %v", err)
		return generateDefaultWaveform()
	}
	if err := cmd.Start(); err != nil {
		logrus.Warnf("Failed to generate waveform: %v", err)
		return generateDefaultWaveform()
	}
	samples, readErr := readWaveformPCM(stdout, waveformMaxPCMBytes)
	_ = stdout.Close()
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	if len(samples) == 0 {
		logrus.Warnf("Failed to generate waveform: read=%v wait=%v", readErr, waitErr)
		return generateDefaultWaveform()
	}

	return downsampleToWaveform(samples, 64)
}

// downsampleToWaveform converts raw PCM samples to a fixed number of amplitude peaks.
// WhatsApp expects 64 bytes with values 0-100 (percentage of max amplitude).
// Uses RMS (Root Mean Square) for better dynamic range representation.
func downsampleToWaveform(samples []byte, numPoints int) []byte {
	if len(samples) == 0 {
		return generateDefaultWaveform()
	}

	waveform := make([]byte, numPoints)
	samplesPerPoint := len(samples) / numPoints
	if samplesPerPoint == 0 {
		samplesPerPoint = 1
	}

	// Calculate RMS for each segment
	rmsValues := make([]float64, numPoints)
	var maxRMS float64 = 0

	for i := 0; i < numPoints; i++ {
		start := i * samplesPerPoint
		end := start + samplesPerPoint
		if end > len(samples) {
			end = len(samples)
		}

		// Calculate RMS (Root Mean Square) for this segment
		var sumSquares float64
		for j := start; j < end; j++ {
			amp := float64(int8(samples[j]))
			sumSquares += amp * amp
		}
		rms := math.Sqrt(sumSquares / float64(end-start))
		rmsValues[i] = rms

		if rms > maxRMS {
			maxRMS = rms
		}
	}

	if maxRMS == 0 {
		maxRMS = 1 // Avoid division by zero
	}

	// Normalize to 0-100 scale with slight boost for visibility
	for i := 0; i < numPoints; i++ {
		// Apply slight curve to enhance dynamic range visibility
		normalized := rmsValues[i] / maxRMS
		// Use power curve to make quieter parts more visible while preserving peaks
		waveform[i] = byte(math.Pow(normalized, 0.7) * 100)
	}

	return waveform
}

// generateDefaultWaveform returns a simple waveform when ffmpeg is unavailable.
// Values are 0-100 as expected by WhatsApp.
func generateDefaultWaveform() []byte {
	waveform := make([]byte, 64)
	for i := range waveform {
		// Create a simple sine-like pattern with values 0-100
		waveform[i] = byte(50 + 30*math.Sin(float64(i)*0.3))
	}
	return waveform
}

// preparedVideo stays on disk so an upload never holds the whole file in memory.
type preparedVideo struct {
	directory string // private; the caller removes it after the upload
	path      string
	mimeType  string
	thumbnail []byte
	metadata  videoMetadata
}

func (v *preparedVideo) cleanup() { removeVideoDirectory(v.directory) }

func removeVideoDirectory(directory string) {
	if err := os.RemoveAll(directory); err != nil {
		logrus.Warnf("Failed to clean up video working directory %s: %v", directory, err)
	}
}

// prepareVideoForSend removes the source, extracted frames and transcode output
// on failure, including partial files. On success the caller must call cleanup.
func prepareVideoForSend(ctx context.Context, request domainSend.VideoRequest) (prepared *preparedVideo, err error) {
	directory, err := os.MkdirTemp("", "gowa-video-*")
	if err != nil {
		return nil, fmt.Errorf("create video working directory: %w", err)
	}
	defer func() {
		if prepared == nil {
			removeVideoDirectory(directory)
		}
	}()
	oriVideoPath := filepath.Join(directory, "source")
	// Determine source of video (URL or uploaded file)
	if request.VideoURL != nil && *request.VideoURL != "" {
		if err := utils.DownloadVideoToFile(ctx, *request.VideoURL, oriVideoPath); err != nil {
			return nil, pkgError.InternalServerError(fmt.Sprintf("failed to download video from URL %v", err))
		}
	} else if request.Video != nil {
		// Save uploaded video to server
		err = fasthttp.SaveMultipartFile(request.Video, oriVideoPath)
		if err != nil {
			return nil, pkgError.InternalServerError(fmt.Sprintf("failed to store video in server %v", err))
		}
	} else {
		// This should not happen due to validation, but guard anyway
		return nil, pkgError.ValidationError("either Video or VideoURL must be provided")
	}

	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	srcImage, err := extractVideoThumbnail(ctx, oriVideoPath)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, exec.ErrNotFound) {
			return nil, pkgError.InternalServerError("ffmpeg not installed")
		}
		return nil, pkgError.InternalServerError("failed to create video thumbnail")
	}
	thumbnail, err := encodeJPEGThumbnail(srcImage)
	if err != nil {
		return nil, pkgError.InternalServerError(fmt.Sprintf("failed to encode thumbnail %v", err))
	}

	transcodedVideoPath := filepath.Join(directory, "transcoded.mp4")
	videoPath := oriVideoPath
	transcodeArgs, shouldTranscode := buildVideoTranscodeArgs(oriVideoPath, transcodedVideoPath, request.Compress, request.HD)
	if shouldTranscode {
		cmd, err := sendFFmpegCommand(ctx, transcodeArgs...)
		if err != nil {
			return nil, pkgError.InternalServerError("ffmpeg not installed")
		}
		if err := cmd.Run(); err != nil {
			if request.HD {
				return nil, pkgError.InternalServerError(fmt.Sprintf("failed to convert video to HD: %v", err))
			}
			return nil, pkgError.InternalServerError(fmt.Sprintf("failed to compress video: %v", err))
		}
		videoPath = transcodedVideoPath
	}

	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	video, err := root.Open(filepath.Base(videoPath))
	if err != nil {
		return nil, err
	}
	defer video.Close()
	// Type detection never looks past the first 512 bytes.
	header, err := io.ReadAll(io.LimitReader(video, 512))
	if err != nil {
		return nil, err
	}
	return &preparedVideo{directory: directory, path: videoPath, mimeType: resolveVideoMIME(header),
		thumbnail: thumbnail, metadata: getVideoMetadata(ctx, videoPath)}, nil
}

func resolveVideoMIME(data []byte) string {
	detected := http.DetectContentType(data)
	if detected != "video/webm" {
		return detected
	}
	// Go labels all EBML files as WebM. The DocType element (0x4282)
	// precedes its value with a variable-width size in the final video.
	_, doc, _ := bytes.Cut(data[:min(len(data), 512)], []byte{0x42, 0x82})
	if len(doc) == 0 {
		return detected
	}
	width := bits.LeadingZeros8(doc[0]) + 1
	if width <= 8 && len(doc) >= width && bytes.HasPrefix(doc[width:], []byte("matroska")) {
		return "video/x-matroska"
	}
	return detected
}

func (service *serviceSend) SendVideo(ctx context.Context, request domainSend.VideoRequest) (response domainSend.GenericResponse, err error) {
	err = validations.ValidateSendVideo(ctx, request)
	if err != nil {
		return response, err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return response, pkgError.ErrWaCLI
	}

	dataWaRecipient, err := service.resolveRecipient(ctx, client, request.BaseRequest.Phone)
	if err != nil {
		return response, err
	}
	if prior, err := service.completedSend(ctx, client, dataWaRecipient); err != nil {
		return response, err
	} else if prior != nil {
		if prior.storeErr != nil {
			return unstoredGroupStatus(prior.resp, dataWaRecipient), nil
		}
		return mediaReceipt(prior.resp, "Video sent to", request.Phone, dataWaRecipient.String()), nil
	}

	video, err := prepareVideoForSend(ctx, request)
	if err != nil {
		return response, err
	}
	defer video.cleanup()
	uploaded, err := service.uploadMediaFile(ctx, client, whatsmeow.MediaVideo, video.path, dataWaRecipient)
	if err != nil {
		return response, err
	}

	msg := &waE2E.Message{VideoMessage: &waE2E.VideoMessage{
		URL:           proto.String(uploaded.URL),
		Mimetype:      proto.String(video.mimeType),
		Caption:       proto.String(request.Caption),
		FileLength:    proto.Uint64(uploaded.FileLength),
		FileSHA256:    uploaded.FileSHA256,
		FileEncSHA256: uploaded.FileEncSHA256,
		MediaKey:      uploaded.MediaKey,
		DirectPath:    proto.String(uploaded.DirectPath),
		ViewOnce:      proto.Bool(request.ViewOnce),
		GifPlayback:   proto.Bool(request.GifPlayback),
		JPEGThumbnail: video.thumbnail,
	}}
	if video.metadata.Width > 0 {
		msg.VideoMessage.Width = proto.Uint32(video.metadata.Width)
	}
	if video.metadata.Height > 0 {
		msg.VideoMessage.Height = proto.Uint32(video.metadata.Height)
	}
	if video.metadata.Seconds > 0 {
		msg.VideoMessage.Seconds = proto.Uint32(video.metadata.Seconds)
	}

	info := service.sendContext(ctx, dataWaRecipient, request.BaseRequest, request.ReplyMessageID)
	info.MentionedJID = service.resolveMentions(ctx, request.Caption, request.Mentions, dataWaRecipient)
	msg.VideoMessage.ContextInfo = withAllowReshare(info, request.AllowReshare)
	if request.AsNote {
		msg = &waE2E.Message{PtvMessage: msg.VideoMessage}
	}

	caption := "🎥 Video"
	if request.Caption != "" {
		caption = "🎥 " + request.Caption
	}
	extra := whatsmeow.SendRequestExtra{MediaHandle: uploaded.Handle}
	if request.AsGroupStatus {
		msg, extra = asGroupStatus(msg)
	}
	ts, err := service.wrapSendMessage(ctx, client, dataWaRecipient, msg, caption, extra)
	if errors.Is(err, whatsapp.ErrStoreSentMessage) {
		return unstoredGroupStatus(ts, dataWaRecipient), nil
	}
	if err != nil {
		return response, err
	}

	return mediaReceipt(ts, "Video sent to", request.Phone, dataWaRecipient.String()), nil
}

func (service *serviceSend) SendContact(ctx context.Context, request domainSend.ContactRequest) (response domainSend.GenericResponse, err error) {
	err = validations.ValidateSendContact(ctx, request)
	if err != nil {
		return response, err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return response, pkgError.ErrWaCLI
	}

	dataWaRecipient, err := service.resolveRecipient(ctx, client, request.BaseRequest.Phone)
	if err != nil {
		return response, err
	}

	contactName := strings.TrimSpace(request.ContactName)
	contactPhone := utils.CleanPhoneForWhatsApp(request.ContactPhone)
	msgVCard := fmt.Sprintf("BEGIN:VCARD\nVERSION:3.0\nN:;%v;;;\nFN:%v\nTEL;type=CELL;waid=%v:+%v\nEND:VCARD",
		contactName, contactName, contactPhone, contactPhone)
	msg := &waE2E.Message{ContactMessage: &waE2E.ContactMessage{
		DisplayName: proto.String(contactName),
		Vcard:       proto.String(msgVCard),
	}}

	msg.ContactMessage.ContextInfo = service.sendContext(ctx, dataWaRecipient, request.BaseRequest, nil)

	content := "👤 " + contactName
	if contactPhone != "" {
		content = fmt.Sprintf("👤 %s (+%s)", contactName, contactPhone)
	}

	ts, err := service.wrapSendMessage(ctx, client, dataWaRecipient, msg, content)
	if err != nil {
		return response, err
	}

	response.MessageID = ts.ID
	response.Status = fmt.Sprintf("Contact sent to %s (server timestamp: %s)", request.BaseRequest.Phone, ts.Timestamp.String())
	return response, nil
}

func (service *serviceSend) SendLink(ctx context.Context, request domainSend.LinkRequest) (response domainSend.GenericResponse, err error) {
	err = validations.ValidateSendLink(ctx, request)
	if err != nil {
		return response, err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return response, pkgError.ErrWaCLI
	}

	dataWaRecipient, err := service.resolveRecipient(ctx, client, request.BaseRequest.Phone)
	if err != nil {
		return response, err
	}
	if prior, err := service.completedSend(ctx, client, dataWaRecipient); err != nil {
		return response, err
	} else if prior != nil {
		return mediaReceipt(prior.resp, "Link sent to", request.Phone, ""), nil
	}

	messageText := buildLinkMessageText(request.Caption, request.Link)

	msg, err := buildLinkPreviewMessage(ctx, client, dataWaRecipient, messageText, request)
	if err != nil {
		return response, err
	}

	msg.ExtendedTextMessage.ContextInfo = service.sendContext(ctx, dataWaRecipient, request.BaseRequest, nil)

	ts, err := service.wrapSendMessage(ctx, client, dataWaRecipient, msg, messageText)
	if err != nil {
		return response, err
	}

	return mediaReceipt(ts, "Link sent to", request.Phone, ""), nil
}

// buildLinkPreviewMessage builds an ExtendedTextMessage carrying a rich preview for link.
// It is shared by SendLink and link-aware message edits.
func buildLinkPreviewMessage(ctx context.Context, client *whatsmeow.Client, recipient types.JID, text string, request domainSend.LinkRequest) (*waE2E.Message, error) {
	metadata := utils.Metadata{Title: request.PreviewTitle, Description: request.PreviewDescription}
	// A custom preview never fetches the linked page or mixes in its metadata.
	if request.PreviewThumbnailURL != "" {
		data, _, err := utils.DownloadImageFromURL(ctx, request.PreviewThumbnailURL)
		if err != nil {
			if reason, ok := err.(utils.MediaDownloadError); ok {
				return nil, pkgError.ValidationError("preview thumbnail: " + reason.Error())
			}
			return nil, pkgError.ValidationError("could not download preview thumbnail")
		}
		if err := metadata.SetPreviewImage(data); err != nil {
			return nil, pkgError.ValidationError("invalid preview thumbnail")
		}
	} else if metadata.Title == "" && metadata.Description == "" {
		var err error
		metadata, err = utils.GetMetaDataFromURL(request.Link)
		if err != nil {
			return nil, err
		}
	}

	msg := &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
		Text:          proto.String(text),
		Title:         proto.String(metadata.Title),
		MatchedText:   proto.String(request.Link),
		Description:   proto.String(metadata.Description),
		JPEGThumbnail: metadata.JPEGThumb,
		// Set the preview type explicitly for mobile thumbnail taps.
		PreviewType: waE2E.ExtendedTextMessage_NONE.Enum(),
	}}

	// If we have a thumbnail image, upload it to WhatsApp's servers
	if len(metadata.ImageThumb) > 0 {
		uploadedThumb, err := uploadMediaForRecipient(ctx, client, whatsmeow.MediaLinkThumbnail, metadata.ImageThumb, recipient)
		if err == nil {
			msg.ExtendedTextMessage.ThumbnailDirectPath = proto.String(uploadedThumb.DirectPath)
			msg.ExtendedTextMessage.ThumbnailSHA256 = uploadedThumb.FileSHA256
			msg.ExtendedTextMessage.ThumbnailEncSHA256 = uploadedThumb.FileEncSHA256
			msg.ExtendedTextMessage.MediaKey = uploadedThumb.MediaKey
			msg.ExtendedTextMessage.MediaKeyTimestamp = proto.Int64(time.Now().Unix())
			msg.ExtendedTextMessage.ThumbnailHeight = metadata.Height
			msg.ExtendedTextMessage.ThumbnailWidth = metadata.Width
		} else {
			logrus.Warn("Failed to upload thumbnail, continuing without it")
		}
	}

	return msg, nil
}

func buildLinkMessageText(caption, link string) string {
	caption = strings.TrimSpace(caption)
	link = strings.TrimSpace(link)

	if caption == "" {
		return link
	}

	return fmt.Sprintf("%s\n%s", caption, link)
}

func (service *serviceSend) SendLocation(ctx context.Context, request domainSend.LocationRequest) (response domainSend.GenericResponse, err error) {
	err = validations.ValidateSendLocation(ctx, request)
	if err != nil {
		return response, err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return response, pkgError.ErrWaCLI
	}

	dataWaRecipient, err := service.resolveRecipient(ctx, client, request.BaseRequest.Phone)
	if err != nil {
		return response, err
	}

	// Compose WhatsApp Proto
	msg := &waE2E.Message{
		LocationMessage: &waE2E.LocationMessage{
			DegreesLatitude:  proto.Float64(utils.StrToFloat64(request.Latitude)),
			DegreesLongitude: proto.Float64(utils.StrToFloat64(request.Longitude)),
		},
	}
	if request.Name != "" {
		msg.LocationMessage.Name = proto.String(request.Name)
	}
	if request.Address != "" {
		msg.LocationMessage.Address = proto.String(request.Address)
	}

	msg.LocationMessage.ContextInfo = service.sendContext(ctx, dataWaRecipient, request.BaseRequest, nil)

	content := utils.SentLocationPrefix + request.Latitude + ", " + request.Longitude
	for _, detail := range []string{request.Name, request.Address} {
		if text := strings.TrimSpace(detail); text != "" {
			content += " — " + text
		}
	}

	// Send WhatsApp Message Proto
	ts, err := service.wrapSendMessage(ctx, client, dataWaRecipient, msg, content)
	if err != nil {
		return response, err
	}

	response.MessageID = ts.ID
	response.Status = fmt.Sprintf("Send location success %s (server timestamp: %s)", request.BaseRequest.Phone, ts.Timestamp.String())
	return response, nil
}

func (service *serviceSend) SendAudio(ctx context.Context, request domainSend.AudioRequest) (response domainSend.GenericResponse, err error) {
	// Validate request
	err = validations.ValidateSendAudio(ctx, request)
	if err != nil {
		return response, err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return response, pkgError.ErrWaCLI
	}

	dataWaRecipient, err := service.resolveRecipient(ctx, client, request.BaseRequest.Phone)
	if err != nil {
		return response, err
	}
	if prior, err := service.completedSend(ctx, client, dataWaRecipient); err != nil {
		return response, err
	} else if prior != nil {
		return mediaReceipt(prior.resp, "Send audio success", request.Phone, dataWaRecipient.String()), nil
	}

	var audioBytes []byte
	var audioFilename, audioMimeType string
	if request.AudioURL != nil && *request.AudioURL != "" {
		audioBytes, audioFilename, err = utils.DownloadAudioFromURL(ctx, *request.AudioURL)
		if err != nil {
			return response, pkgError.InternalServerError(fmt.Sprintf("failed to download audio from URL %v", err))
		}
	} else {
		audioBytes, err = utils.ReadMultipartFile(request.Audio)
		if err != nil {
			return response, pkgError.InternalServerError(fmt.Sprintf("failed to read uploaded audio: %v", err))
		}
		audioFilename = request.Audio.Filename
		audioMimeType = request.MIMEType
	}
	if audioMimeType == "" || request.PTT {
		audioMimeType = resolveAudioMIME(audioFilename, audioBytes)
	}

	// Probe, generate the waveform and convert from the same private input file.
	inputPath := filepath.Join(config.PathSendItems, "temp_audio_"+fiberUtils.UUIDv4()+filepath.Ext(audioFilename))
	defer os.Remove(inputPath)
	var audioDuration uint32
	var waveformData []byte
	if err := os.WriteFile(inputPath, audioBytes, 0600); err != nil {
		if request.PTT {
			return response, pkgError.InternalServerError(fmt.Sprintf("failed to save voice note: %v", err))
		}
		logrus.Warnf("Could not probe audio duration: %v", err)
	} else {
		audioDuration = getAudioDuration(ctx, inputPath)
	}

	if request.PTT {
		waveformData = generateWaveform(ctx, inputPath, audioDuration)
		if !strings.HasPrefix(audioMimeType, "audio/ogg") && !strings.HasPrefix(audioMimeType, "application/ogg") {
			outputPath := inputPath + ".ogg"
			defer os.Remove(outputPath)
			convCtx, cancel := context.WithTimeout(ctx, time.Minute)
			defer cancel()
			cmd, err := sendFFmpegCommand(convCtx,
				"-i", inputPath,
				"-c:a", "libopus",
				"-b:a", "64k",
				"-vbr", "on",
				"-application", "voip",
				"-ar", "48000",
				"-ac", "1",
				"-y", outputPath,
			)
			if err != nil {
				return response, pkgError.InternalServerError("ffmpeg not installed")
			}
			if err := cmd.Run(); err != nil {
				return response, pkgError.InternalServerError(fmt.Sprintf("failed to convert audio to OGG Opus for PTT: %v", err))
			}
			audioBytes, err = os.ReadFile(outputPath)
			if err != nil {
				return response, pkgError.InternalServerError(fmt.Sprintf("failed to read converted audio: %v", err))
			}
		}
		audioMimeType = "audio/ogg; codecs=opus"
	}

	// upload to WhatsApp servers
	audioUploaded, err := service.uploadMedia(ctx, client, whatsmeow.MediaAudio, audioBytes, dataWaRecipient)
	if err != nil {
		return response, pkgError.WaUploadMediaError("Failed to upload audio")
	}

	msg := &waE2E.Message{
		AudioMessage: &waE2E.AudioMessage{
			URL:           proto.String(audioUploaded.URL),
			DirectPath:    proto.String(audioUploaded.DirectPath),
			Mimetype:      proto.String(audioMimeType),
			FileLength:    proto.Uint64(audioUploaded.FileLength),
			FileSHA256:    audioUploaded.FileSHA256,
			FileEncSHA256: audioUploaded.FileEncSHA256,
			MediaKey:      audioUploaded.MediaKey,
			PTT:           proto.Bool(request.PTT),
			Seconds:       proto.Uint32(audioDuration),
			Waveform:      waveformData,
		},
	}

	msg.AudioMessage.ContextInfo = service.sendContext(ctx, dataWaRecipient, request.BaseRequest, request.ReplyMessageID)

	content := "🎵 Audio"

	ts, err := service.wrapSendMessage(ctx, client, dataWaRecipient, msg, content, whatsmeow.SendRequestExtra{MediaHandle: audioUploaded.Handle})
	if err != nil {
		return response, err
	}

	return mediaReceipt(ts, "Send audio success", request.Phone, dataWaRecipient.String()), nil
}

// whatsmeow stores the first secret before delivery and ignores later inserts.
// Reuse it under the send lock, even after a failed send or a process restart.
func pinPollSecret(ctx context.Context, device *whatsapp.DeviceInstance, recipient types.JID, msg *waE2E.Message) error {
	id := whatsapp.SendMessageIDFromContext(ctx)
	secrets, sender := device.PollSecretStore()
	if id == "" || sender.IsEmpty() || secrets == nil {
		return errors.New("cannot pin poll secret without a message ID and secret store")
	}
	// Only whatsmeow knows whether the actual sender will be a phone or LID.
	// Reserving the real ID under the phone creates two possible authors for
	// BuildPollVote. Read that ID for old retries, but keep new reservations separate.
	secret, _, err := secrets.GetMessageSecret(ctx, recipient, sender, id)
	if err == nil && secret == nil {
		id = "gowa-poll-retry:" + id
		secret, _, err = secrets.GetMessageSecret(ctx, recipient, sender, id)
	}
	if err != nil {
		return fmt.Errorf("load poll secret: %w", err)
	}
	if secret != nil {
		msg.MessageContextInfo.MessageSecret = secret
	} else if err := secrets.PutMessageSecret(ctx, recipient, sender, id, msg.GetMessageContextInfo().GetMessageSecret()); err != nil {
		return fmt.Errorf("store poll secret: %w", err)
	}
	return nil
}

// buildPollCreation uses whatsmeow's builder and preserves the scheduled
// occurrence's secret, which its durable secret store associates with the ID.
func buildPollCreation(ctx context.Context, client *whatsmeow.Client, request domainSend.PollRequest) *waE2E.Message {
	msg := client.BuildPollCreation(request.Question, request.Options, request.MaxAnswer)
	if secret := whatsapp.PollSecretFromContext(ctx); len(secret) > 0 {
		msg.MessageContextInfo.MessageSecret = secret
	}
	return msg
}

func (service *serviceSend) SendPoll(ctx context.Context, request domainSend.PollRequest) (response domainSend.GenericResponse, err error) {
	err = validations.ValidateSendPoll(ctx, request)
	if err != nil {
		return response, err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return response, pkgError.ErrWaCLI
	}

	dataWaRecipient, err := service.resolveRecipient(ctx, client, request.BaseRequest.Phone)
	if err != nil {
		return response, err
	}

	content := "📊 " + request.Question

	msg := buildPollCreation(ctx, client, request)

	msg.PollCreationMessage.ContextInfo = service.sendContext(ctx, dataWaRecipient, request.BaseRequest, nil)

	ts, err := service.wrapSendMessage(ctx, client, dataWaRecipient, msg, content)
	if errors.Is(err, whatsapp.ErrStoreSentMessage) {
		// WhatsApp accepted this poll. A send error would make Scheduled
		// retry the network operation despite the acknowledgement.
		return domainSend.GenericResponse{MessageID: ts.ID, Status: "Poll sent, but local storage failed. Voting data is unavailable."}, nil
	}
	if err != nil {
		return response, err
	}

	response.MessageID = ts.ID
	response.Status = fmt.Sprintf("Send poll success %s (server timestamp: %s)", request.BaseRequest.Phone, ts.Timestamp.String())
	return response, nil
}

func (service *serviceSend) SendPresence(ctx context.Context, request domainSend.PresenceRequest) (response domainSend.GenericResponse, err error) {
	err = validations.ValidateSendPresence(ctx, request)
	if err != nil {
		return response, err
	}

	client := whatsapp.ClientFromContext(ctx)
	if err := utils.CheckLogin(client); err != nil {
		return response, err
	}

	err = client.SendPresence(ctx, types.Presence(request.Type))
	if err != nil {
		return response, err
	}

	response.MessageID = "presence"
	response.Status = fmt.Sprintf("Send presence success %s", request.Type)
	return response, nil
}

func (service *serviceSend) SendChatPresence(ctx context.Context, request domainSend.ChatPresenceRequest) (response domainSend.GenericResponse, err error) {
	err = validations.ValidateSendChatPresence(ctx, request)
	if err != nil {
		return response, err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return response, pkgError.ErrWaCLI
	}

	if err := utils.CheckLogin(client); err != nil {
		return response, err
	}
	userJid, err := chatPresenceRecipient(ctx, client, request.Phone)
	if err != nil {
		return response, err
	}

	state, media, label, err := chatPresenceState(request.Action)
	if err != nil {
		return response, err
	}
	if err = client.SendChatPresence(ctx, userJid, state, media); err != nil {
		return response, err
	}

	response.MessageID = "chat-presence-" + request.Action
	response.Status = fmt.Sprintf("Send chat presence %s success %s", label, request.Phone)
	return response, nil
}

// chatPresenceState maps an API action. WhatsApp has no recording state of its own:
// it is composing with audio as the media.
func chatPresenceState(action string) (state types.ChatPresence, media types.ChatPresenceMedia, label string, err error) {
	switch action {
	case "start":
		return types.ChatPresenceComposing, types.ChatPresenceMediaText, "start typing", nil
	case "recording":
		return types.ChatPresenceComposing, types.ChatPresenceMediaAudio, "start recording", nil
	case "stop":
		return types.ChatPresencePaused, types.ChatPresenceMediaText, "stop typing", nil
	default:
		return "", "", "", fmt.Errorf("invalid action: %s. Must be 'start', 'recording' or 'stop'", action)
	}
}

func chatPresenceRecipient(ctx context.Context, client *whatsmeow.Client, phone string) (types.JID, error) {
	jid, err := utils.ParseJID(phone)
	if err != nil {
		return types.EmptyJID, err
	}
	// Unlike SendMessage, SendChatPresence sends to the given JID as-is.
	// Preserve explicit LIDs and prefer the known LID for phone recipients.
	if lid := utils.ResolvePhoneToLID(ctx, jid, client); !lid.IsEmpty() {
		return lid, nil
	}
	return jid, nil
}

func (service *serviceSend) resolveRecipient(ctx context.Context, client *whatsmeow.Client, phone string) (types.JID, error) {
	jid, err := service.parseRecipient(ctx, client, phone)
	if err != nil {
		return types.EmptyJID, err
	}
	return service.registerRecipient(ctx, client, jid)
}

func (service *serviceSend) parseRecipient(ctx context.Context, client *whatsmeow.Client, phone string) (types.JID, error) {
	if err := ctx.Err(); err != nil {
		return types.EmptyJID, err
	}
	if service.validateRecipient != nil {
		return service.validateRecipient(client, phone)
	}
	return utils.ValidateJidWithLoginContext(ctx, client, phone)
}

func (service *serviceSend) registerRecipient(ctx context.Context, client *whatsmeow.Client, jid types.JID) (types.JID, error) {
	if service.validateRecipient != nil {
		return jid, nil
	}
	return registeredRecipient(ctx, client.Store.LIDs, lookupForSend(client), jid)
}

type recipientLookup interface {
	IsOnWhatsApp(ctx context.Context, phones []string) ([]types.IsOnWhatsAppResponse, error)
	GetUserInfo(ctx context.Context, jids []types.JID) (map[types.JID]types.UserInfo, error)
}

// exactLookup leaves out the phone-number lookup, the only one that can answer
// with another spelling.
type exactLookup struct{ recipientLookup }

func (exactLookup) IsOnWhatsApp(context.Context, []string) ([]types.IsOnWhatsAppResponse, error) {
	return nil, nil
}

func lookupForSend(lookup recipientLookup) recipientLookup {
	if config.WhatsappSendExactNumber {
		return exactLookup{lookup}
	}
	return lookup
}

// registeredRecipient returns the phone JID WhatsApp delivers to. Sending looks
// the number up exactly, but the phone-number lookup also answers with the
// spelling the account registered (Brazil's ninth digit, Mexico's 521 vs 52).
// A number with a known LID was already found, so it costs no lookup.
func registeredRecipient(ctx context.Context, lids store.LIDStore, lookup recipientLookup, jid types.JID) (types.JID, error) {
	if jid.Server != types.DefaultUserServer {
		return jid, nil
	}
	if lid, err := lids.GetLIDForPN(ctx, jid); err == nil && !lid.IsEmpty() {
		return jid, nil
	}
	resolved, onWhatsapp, err := utils.ResolveOnWhatsapp(ctx, lookup, jid)
	if err != nil {
		return types.EmptyJID, err
	}
	if !onWhatsapp {
		return types.EmptyJID, fmt.Errorf("%w: %s", whatsmeow.ErrRecipientNotOnWhatsApp, jid.User)
	}
	return resolved, nil
}

// Deduplicate before lookup and again after resolving different spellings to the same JID.
func (service *serviceSend) resolveMentions(ctx context.Context, text string, mentions []string, recipientJID types.JID) []string {
	input := append(utils.ContainsMention(text), mentions...)
	if len(input) == 0 {
		return nil
	}
	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return nil
	}
	// Mentions share one lookup budget, so they never use up the send deadline.
	lookupCtx, cancel := context.WithTimeout(ctx, mentionLookupBudget)
	defer cancel()
	// SendMessage reads the same cached mode next, so this normally adds no request.
	lidGroup := false
	if recipientJID.Server == types.GroupServer {
		group, err := client.DangerousInternals().GetCachedGroupData(lookupCtx, recipientJID)
		lidGroup = err == nil && group != nil && group.AddressingMode == types.AddressingModeLID
	}
	var result []string
	for _, mention := range utils.UniqueStrings(input) {
		if ctx.Err() != nil {
			break
		}
		// Handle @everyone keyword - fetch all group participants
		if mention == "@everyone" {
			if recipientJID.Server == types.GroupServer {
				groupInfo, err := client.GetGroupInfo(ctx, recipientJID)
				if err == nil && groupInfo != nil {
					for _, participant := range groupInfo.Participants {
						result = append(result, participant.JID.String())
					}
				}
			}
			continue
		}

		jid, err := service.parseRecipient(ctx, client, mention)
		if err != nil {
			continue
		}
		if registered, err := service.registerRecipient(lookupCtx, client, jid); err == nil {
			jid = registered
		} else if !keepMentionAfterLookupError(ctx, err) {
			continue
		}
		// WhatsApp tags a member only by the JID the group lists. An explicit
		// LID was turned into a phone JID above, so this also restores it.
		if lidGroup {
			if lid := utils.ResolvePhoneToLID(ctx, jid, client); !lid.IsEmpty() {
				jid = lid
			}
		}
		result = append(result, jid.String())
	}
	return utils.UniqueStrings(result)
}

const mentionLookupBudget = 10 * time.Second

// A mention only tags someone, so a failed or timed-out lookup keeps it as
// typed. A number WhatsApp reports as unregistered, or a cancelled request,
// still drops it.
func keepMentionAfterLookupError(ctx context.Context, err error) bool {
	return !errors.Is(err, whatsmeow.ErrRecipientNotOnWhatsApp) && ctx.Err() == nil
}

const animatedStickerContent = "🎨 Animated Sticker"

func (service *serviceSend) SendSticker(ctx context.Context, request domainSend.StickerRequest) (response domainSend.GenericResponse, err error) {
	// Validate request
	err = validations.ValidateSendSticker(ctx, request)
	if err != nil {
		return response, err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return response, pkgError.ErrWaCLI
	}

	dataWaRecipient, err := service.resolveRecipient(ctx, client, request.Phone)
	if err != nil {
		return response, err
	}
	if prior, err := service.completedSend(ctx, client, dataWaRecipient); err != nil {
		return response, err
	} else if prior != nil {
		action := "Sticker sent to"
		if prior.animatedSticker {
			action = "Animated sticker sent to"
		}
		return mediaReceipt(prior.resp, action, request.Phone, ""), nil
	}

	base, err := filepath.Abs(config.PathSendItems)
	if err != nil {
		return response, pkgError.InternalServerError(fmt.Sprintf("failed to resolve sticker directory: %v", err))
	}
	dir, err := os.MkdirTemp(base, "sticker_")
	if err != nil {
		return response, pkgError.InternalServerError(fmt.Sprintf("failed to create sticker directory: %v", err))
	}
	defer func() {
		if err := os.RemoveAll(dir); err != nil {
			logrus.Warnf("Failed to clean up sticker directory: %v", err)
		}
	}()
	stickerPath := filepath.Join(dir, "input")
	if err := saveStickerInput(ctx, request, stickerPath); err != nil {
		return response, err
	}

	stickerBytes, err := animatedStickerBytes(ctx, stickerPath)
	if err != nil {
		return response, err
	}
	animated := stickerBytes != nil
	size := image.Pt(stickerMaxEdge, stickerMaxEdge)
	content, label := animatedStickerContent, "Animated sticker"
	if !animated {
		stickerBytes, size, err = staticStickerBytes(ctx, stickerPath)
		if err != nil {
			return response, err
		}
		content, label = "🎨 Sticker", "Sticker"
	}

	// Upload sticker to WhatsApp servers
	stickerUploaded, err := service.uploadMedia(ctx, client, whatsmeow.MediaImage, stickerBytes, dataWaRecipient)
	if err != nil {
		return response, pkgError.WaUploadMediaError("failed to upload sticker")
	}

	// Create sticker message
	msg := &waE2E.Message{
		StickerMessage: &waE2E.StickerMessage{
			URL:           proto.String(stickerUploaded.URL),
			DirectPath:    proto.String(stickerUploaded.DirectPath),
			Mimetype:      proto.String("image/webp"),
			FileLength:    proto.Uint64(stickerUploaded.FileLength),
			FileSHA256:    stickerUploaded.FileSHA256,
			FileEncSHA256: stickerUploaded.FileEncSHA256,
			MediaKey:      stickerUploaded.MediaKey,
			Width:         proto.Uint32(uint32(size.X)),
			Height:        proto.Uint32(uint32(size.Y)),
			IsAnimated:    proto.Bool(animated),
			ContextInfo:   service.sendContext(ctx, dataWaRecipient, request.BaseRequest, request.ReplyMessageID),
		},
	}

	ts, err := service.wrapSendMessage(ctx, client, dataWaRecipient, msg, content, whatsmeow.SendRequestExtra{MediaHandle: stickerUploaded.Handle})
	if err != nil {
		return response, err
	}

	return mediaReceipt(ts, label+" sent to", request.Phone, ""), nil
}

func staticStickerBytes(ctx context.Context, stickerPath string) ([]byte, image.Point, error) {
	dir := filepath.Dir(stickerPath)
	// Convert image to WebP format for sticker (512x512 max size).
	// Header dimensions are checked before the raster is allocated.
	srcImage, err := openStickerImage(stickerPath)
	if err != nil {
		if errors.Is(err, utils.ErrImageTooLarge) {
			return nil, image.Point{}, pkgError.InternalServerError(fmt.Sprintf("sticker image exceeds pixel budget: %v", err))
		}
		// Fallback for animated WebP (the still decoder does not support it).
		logrus.Warnf("sticker decode failed for %s: %v. Trying animated WebP fallback...", stickerPath, err)

		fallbackPngPath := filepath.Join(dir, "fallback.png")

		convertCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()

		// Check if context was already cancelled before starting conversion
		if convertCtx.Err() != nil {
			return nil, image.Point{}, pkgError.InternalServerError("request cancelled during sticker processing")
		}

		conversionSuccess := false

		// Try webpmux + dwebp for animated WebP (extract first frame)
		extractedFramePath := filepath.Join(dir, "frame.webp")
		cmdWebpmux, muxErr := mediaCommand(exec.CommandContext(convertCtx, "/usr/bin/webpmux",
			"-get", "frame", "1", stickerPath, "-o", extractedFramePath), webpmuxPathEnv)
		cmdDwebp, decodeErr := mediaCommand(exec.CommandContext(convertCtx, "/usr/bin/dwebp",
			extractedFramePath, "-o", fallbackPngPath), dwebpPathEnv)
		if muxErr == nil && decodeErr == nil {
			logrus.Info("Trying webpmux to extract first frame from animated WebP...")
			var stderrWebpmux bytes.Buffer
			cmdWebpmux.Stderr = &stderrWebpmux
			if errWebpmux := cmdWebpmux.Run(); errWebpmux == nil {
				// Now decode the extracted frame with dwebp
				var stderrDwebp bytes.Buffer
				cmdDwebp.Stderr = &stderrDwebp
				if errDwebp := cmdDwebp.Run(); errDwebp == nil {
					conversionSuccess = true
					logrus.Info("webpmux + dwebp conversion successful for animated WebP")
				} else {
					logrus.Errorf("dwebp failed on extracted frame: %v, stderr: %s", errDwebp, stderrDwebp.String())
				}
			} else {
				logrus.Errorf("webpmux frame extraction failed: %v, stderr: %s", errWebpmux, stderrWebpmux.String())
			}
		}

		if !conversionSuccess {
			return nil, image.Point{}, pkgError.InternalServerError(fmt.Sprintf("failed to open image for sticker conversion: %v (animated WebP requires webpmux and dwebp tools)", err))
		}

		srcImage, err = openStickerImage(fallbackPngPath)
		if err != nil {
			return nil, image.Point{}, pkgError.InternalServerError(fmt.Sprintf("failed to open fallback PNG image: %v", err))
		}
		logrus.Info("Fallback conversion successful")
	}

	// Fit inside 512x512. Both edges are capped; a narrow source is not
	// stretched by deriving an unbounded height from a fixed width.
	srcImage = utils.FitBox(srcImage, stickerMaxEdge, stickerMaxEdge)

	// Convert to WebP using external command (ffmpeg or cwebp)
	webpPath := filepath.Join(dir, "sticker.webp")

	// First save as PNG temporarily
	pngPath := filepath.Join(dir, "temp.png")

	err = imaging.Save(srcImage, pngPath)
	if err != nil {
		return nil, image.Point{}, pkgError.InternalServerError(fmt.Sprintf("failed to save temporary PNG: %v", err))
	}

	convCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	// Some FFmpeg builds omit libwebp. Both attempts share the same deadline.
	ffmpeg, err := mediaCommand(exec.CommandContext(convCtx, "/usr/bin/ffmpeg",
		buildStickerWebPFFmpegArgs(pngPath, webpPath)...), ffmpegPathEnv)
	if err == nil {
		_, err = runExternalOutput(ffmpeg)
	}
	if err != nil && convCtx.Err() == nil {
		cwebp, lookupErr := mediaCommand(exec.CommandContext(convCtx, "/usr/bin/cwebp",
			"-q", "60", "-o", webpPath, pngPath), cwebpPathEnv)
		if lookupErr == nil {
			_, err = runExternalOutput(cwebp)
		}
	}
	if err != nil {
		if exit, ok := errors.AsType[*exec.ExitError](err); ok {
			logrus.Warnf("sticker encoder failed: %.300s", strings.TrimSpace(string(exit.Stderr)))
		}
		return nil, image.Point{}, pkgError.InternalServerError(fmt.Sprintf("failed to convert sticker to WebP: %v", err))
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, image.Point{}, pkgError.InternalServerError(fmt.Sprintf("failed to open sticker directory: %v", err))
	}
	defer root.Close()
	stickerBytes, err := root.ReadFile(filepath.Base(webpPath))
	if err != nil {
		return nil, image.Point{}, pkgError.InternalServerError(fmt.Sprintf("failed to read WebP sticker: %v", err))
	}

	return stickerBytes, srcImage.Bounds().Size(), nil
}

func saveStickerInput(ctx context.Context, request domainSend.StickerRequest, path string) error {
	if request.StickerURL != nil && *request.StickerURL != "" {
		data, _, err := utils.DownloadStickerFromURL(ctx, *request.StickerURL)
		if err != nil {
			return pkgError.InternalServerError(fmt.Sprintf("failed to download sticker from URL: %v", err))
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			return pkgError.InternalServerError(fmt.Sprintf("failed to write downloaded sticker: %v", err))
		}
	} else if err := fasthttp.SaveMultipartFile(request.Sticker, path); err != nil {
		return pkgError.InternalServerError(fmt.Sprintf("failed to save sticker upload: %v", err))
	}
	return nil
}

// whatsmeow HTTP errors can contain signed upload URLs. Keep the cause for
// errors.Is/As without exposing it to logs, clients or scheduled send history.
type mediaUploadError struct{ cause error }

func (e *mediaUploadError) Error() string { return "failed to upload media to WhatsApp" }
func (e *mediaUploadError) Unwrap() error { return e.cause }

func (service *serviceSend) uploadMedia(ctx context.Context, client *whatsmeow.Client, mediaType whatsmeow.MediaType, media []byte, recipient types.JID) (whatsmeow.UploadResponse, error) {
	upload := service.uploadMediaFn
	if upload == nil {
		upload = uploadMediaForRecipient
	}
	var last *blastUpload
	var sum [sha256.Size]byte
	if attempt, _ := ctx.Value(blastAttemptKey{}).(*blastAttempt); attempt != nil && recipient.Server != types.NewsletterServer {
		last, sum = attempt.upload, sha256.Sum256(media)
	}
	if last != nil && last.kind == mediaType && last.sum == sum {
		return last.resp, nil
	}
	uploaded, err := upload(ctx, client, mediaType, media, recipient)
	if err != nil {
		return whatsmeow.UploadResponse{}, &mediaUploadError{cause: err}
	}
	if last != nil {
		last.kind, last.sum, last.resp = mediaType, sum, uploaded
	}
	return uploaded, nil
}

// uploadMediaFile streams a private file and encrypts it in place, so the caller
// must own the file and not read it afterwards.
func (service *serviceSend) uploadMediaFile(ctx context.Context, client *whatsmeow.Client, mediaType whatsmeow.MediaType, path string, recipient types.JID) (uploaded whatsmeow.UploadResponse, err error) {
	// File errors carry private paths, so log them and return a fixed message.
	unreadable := func(err error) (whatsmeow.UploadResponse, error) {
		logrus.WithError(err).Warn("failed to open staged media")
		return whatsmeow.UploadResponse{}, pkgError.InternalServerError("failed to open staged media")
	}
	// Reopen the staged file without following a symlink outside its directory.
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return unreadable(err)
	}
	defer root.Close()
	name := filepath.Base(path)
	// A blast finds its earlier upload by content and sends one file at a time.
	if ctx.Value(blastAttemptKey{}) != nil || service.uploadMediaFn != nil {
		media, err := root.ReadFile(name)
		if err != nil {
			return unreadable(err)
		}
		return service.uploadMedia(ctx, client, mediaType, media, recipient)
	}
	file, err := root.OpenFile(name, os.O_RDWR, 0)
	if err != nil {
		return unreadable(err)
	}
	defer file.Close()
	if recipient.Server == types.NewsletterServer {
		uploaded, err = client.UploadNewsletterReader(ctx, file, mediaType)
	} else {
		uploaded, err = client.UploadReader(ctx, file, file, mediaType)
	}
	if err != nil {
		return whatsmeow.UploadResponse{}, &mediaUploadError{cause: err}
	}
	return uploaded, nil
}

func uploadMediaForRecipient(ctx context.Context, client *whatsmeow.Client, mediaType whatsmeow.MediaType, media []byte, recipient types.JID) (uploaded whatsmeow.UploadResponse, err error) {
	if recipient.Server == types.NewsletterServer {
		uploaded, err = client.UploadNewsletter(ctx, media, mediaType)
	} else {
		uploaded, err = client.Upload(ctx, media, mediaType)
	}
	return uploaded, err
}

// getWebPInfo returns whether the file is animated WebP and its dimensions.
// It validates the file exists and is a regular file before executing webpmux.
func getWebPInfo(ctx context.Context, filePath string) (isAnimated bool, width int, height int, delays []int) {
	// Validate file exists and is a regular file (prevents command injection)
	fileInfo, err := os.Stat(filePath)
	if err != nil || !fileInfo.Mode().IsRegular() {
		return false, 0, 0, nil
	}

	// Clean path to prevent path traversal
	cleanPath := filepath.Clean(filePath)

	cmd, err := mediaCommand(exec.CommandContext(ctx, "/usr/bin/webpmux", "-info", cleanPath), webpmuxPathEnv)
	if err != nil {
		return false, 0, 0, nil
	}
	output, err := cmd.Output()
	if err != nil {
		return false, 0, 0, nil
	}

	return parseWebPInfo(output)
}

func parseWebPInfo(output []byte) (isAnimated bool, width int, height int, delays []int) {
	outputStr := string(output)
	isAnimated = strings.Contains(strings.ToLower(outputStr), "animation")

	// Parse "Canvas size: 512 x 512"
	matches := webpCanvasSizeRegex.FindStringSubmatch(outputStr)
	if len(matches) == 3 {
		var errW, errH error
		width, errW = strconv.Atoi(matches[1])
		height, errH = strconv.Atoi(matches[2])
		if errW != nil || errH != nil {
			logrus.Warnf("Failed to parse WebP dimensions from '%s': width=%v, height=%v", outputStr, errW, errH)
			return isAnimated, 0, 0, nil
		}
	}

	if isAnimated {
		delays = webPFrameDelays(outputStr)
	}
	return isAnimated, width, height, delays
}

// getDefaultEphemeralExpiration returns the disappearing-message timer this
// device has stored for the chat. Another device's timer for the same chat is
// not this device's setting, so the lookup is device-scoped.
func (service *serviceSend) getDefaultEphemeralExpiration(ctx context.Context, jids ...string) (expiration uint32) {
	expiration = 0
	if service.chatStorageRepo == nil {
		return expiration
	}
	deviceID := storageDeviceID(ctx)
	if deviceID == "" {
		return expiration
	}

	if chat := storedChat(service.chatStorageRepo, deviceID, jids...); chat != nil && chat.EphemeralExpiration != 0 {
		expiration = chat.EphemeralExpiration
	}

	return expiration
}
