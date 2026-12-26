package usecase

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	db "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/validations"
	fiberUtils "github.com/gofiber/utils/v2"
	"go.mau.fi/whatsmeow"
)

type BlastService struct {
	repo    db.BlastRepository
	base    send.ISendUsecase
	manager *whatsapp.DeviceManager
	root    string
	now     func() time.Time
	online  func(*whatsmeow.Client) bool
	writes  sync.WaitGroup
	active  sync.Map // one readiness check or delivery per slot, even during a stalled reconnect
	uploads sync.Map // slot to *blastUpload
	wake    chan struct{}
}

func NewBlastService(repo db.BlastRepository, base send.ISendUsecase, manager *whatsapp.DeviceManager, mediaRoot string) *BlastService {
	return &BlastService{
		repo: repo, base: base, manager: manager, root: filepath.Join(mediaRoot, "blasts"),
		now:    func() time.Time { return time.Now().UTC() },
		online: func(c *whatsmeow.Client) bool { return c.IsLoggedIn() && c.IsConnected() },
	}
}

func blastView(b *db.Blast) send.Blast {
	return send.Blast{
		ID: b.ID, Name: b.Name, MessageType: b.MessageType, Status: b.Status,
		IntervalSeconds: b.IntervalSeconds, ScheduledAt: b.ScheduledAt,
		CreatedAt: b.CreatedAt, UpdatedAt: b.UpdatedAt, LastError: b.LastError,
		Total: b.Total, Pending: b.Pending, Sending: b.Sending, Sent: b.Sent,
		Failed: b.Failed, Unknown: b.Unknown, Cancelled: b.Cancelled,
	}
}

func (s *BlastService) Preview(ctx context.Context, r send.BlastRequest) (send.BlastPreview, error) {
	slot, _ := whatsapp.DeviceFromContext(ctx)
	sender := slot.PairedSender()
	p, _, _, err := s.prepare(ctx, r, false)
	if err == nil && r.MessageType != "" && sender != nil {
		p.SenderRef = blastSenderRef(slot, sender.JID())
	}
	return p, err
}

func blastHash(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

// Creation time survives restarts and changes on purge, even for the same alias.
func blastSlotRef(slot *whatsapp.DeviceInstance, purpose, value string) string {
	created := slot.CreatedAt().UTC().Format(time.RFC3339Nano)
	return blastHash("gowa-blast-v2", purpose, created, slot.ID(), value)
}

// The registry and full preview must describe the same confirmed identity.
func blastSenderRef(slot *whatsapp.DeviceInstance, account string) string {
	if account == "" {
		return ""
	}
	return blastSlotRef(slot, "sender", account)
}

// A request may still hold the old instance after a device alias was reused.
func (s *BlastService) currentSlot(ctx context.Context) bool {
	slot, _ := whatsapp.DeviceFromContext(ctx)
	if slot == nil {
		return false
	}
	current, _ := s.manager.GetDevice(slot.ID())
	return current == slot
}

func blastInterval(r send.BlastRequest) int {
	if r.IntervalSeconds == nil {
		return 2
	}
	return *r.IntervalSeconds
}

// Both preview and enqueue validate the entire file. Only enqueue retains
// rendered rows, so the preview response never grows with the recipient count.
func (s *BlastService) prepare(ctx context.Context, r send.BlastRequest, create bool) (send.BlastPreview, []send.BlastSample, time.Time, error) {
	headersOnly := !create && r.MessageType == "" && r.Name == "" && r.Template == "" && r.IntervalSeconds == nil && r.ScheduledAt == "" && r.Timezone == "" && r.Media == nil
	at, err := validations.ValidateBlast(ctx, r, s.now(), headersOnly)
	if err != nil {
		return send.BlastPreview{}, nil, at, err
	}
	if err := validateBlastAttachment(ctx, r); err != nil {
		return send.BlastPreview{}, nil, at, err
	}
	p, samples, err := validations.ParseBlastCSV(r.CSV, r.Template, blastInterval(r), headersOnly, create)
	if err != nil {
		return p, nil, at, err
	}
	if create && (p.Invalid > 0 || p.Valid == 0) {
		return p, nil, at, pkgError.ValidationError(fmt.Sprintf("cannot start blast: %d valid, %d invalid recipients. Check the CSV preview", p.Valid, p.Invalid))
	}
	return p, samples, at, nil
}

// Hash semantic multipart fields, not the browser's random multipart boundary.
// A retry is checked before the future-date rule, even after its scheduled time.
func blastFingerprint(r send.BlastRequest) (string, error) {
	h := sha256.New()
	enc := json.NewEncoder(h)
	if err := enc.Encode([]any{r.Name, r.MessageType, r.Template, r.IntervalSeconds, r.ScheduledAt, r.Timezone}); err != nil {
		return "", err
	}
	for _, f := range []*multipart.FileHeader{r.CSV, r.Media} {
		if f == nil {
			continue
		}
		if err := enc.Encode([]any{f.Filename, f.Header.Get("Content-Type"), f.Size}); err != nil {
			return "", err
		}
		file, err := f.Open()
		if err != nil {
			return "", err
		}
		_, err = io.Copy(h, file)
		file.Close()
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (s *BlastService) Create(ctx context.Context, r send.BlastRequest) (send.Blast, error) {
	var zero send.Blast
	slot := scheduleDeviceID(ctx)
	if slot == "" {
		return zero, pkgError.ErrDeviceNotFound
	}
	instance, _ := whatsapp.DeviceFromContext(ctx)
	sender := instance.PairedSender()
	if sender == nil {
		return zero, pkgError.ErrNotLoggedIn
	}
	account := sender.JID()
	changed := pkgError.DeviceStateError("the sending account changed. Preview the blast again")
	wrongSender := r.SenderRef != "" && r.SenderRef != blastSenderRef(instance, account)
	id := fiberUtils.UUIDv4()
	hash := ""
	if key := whatsapp.IdempotencyKeyFromContext(ctx); key != "" {
		id = blastSlotRef(instance, "job", key)
		release, err := sendIdempotency.acquire(ctx, id)
		if err != nil {
			return zero, err
		}
		defer release()
		hash, err = blastFingerprint(r)
		if err != nil {
			return zero, pkgError.InternalServerError("could not read the blast upload")
		}
		prior, err := s.repo.GetBlast(slot, id)
		if err == nil && prior == nil {
			// Legacy IDs and references can replay a stored receipt only.
			prior, err = s.repo.GetBlast(slot, blastHash("gowa-blast", slot, key))
			if prior != nil && wrongSender {
				wrongSender = r.SenderRef != blastHash("gowa-blast-sender", slot, account)
			}
		}
		if err != nil {
			return zero, err
		}
		if prior != nil {
			if !s.currentSlot(ctx) {
				return zero, pkgError.ErrDeviceNotFound
			}
			if prior.Account != account || prior.RequestHash != hash {
				return zero, pkgError.IdempotencyKeyReusedError("Idempotency-Key was already used for another blast")
			}
			if wrongSender {
				return zero, changed
			}
			return blastView(prior), nil
		}
	}
	if wrongSender {
		return zero, changed
	}
	_, samples, at, err := s.prepare(ctx, r, true)
	if err != nil {
		return zero, err
	}
	b := db.Blast{
		ID: id, DeviceID: slot, Account: account, RequestHash: hash,
		Name: strings.TrimSpace(r.Name), MessageType: r.MessageType, IntervalSeconds: blastInterval(r),
		ScheduledAt: at, CreatedAt: s.now(),
	}
	rows := make([]db.BlastRecipient, len(samples))
	for i, row := range samples {
		rows[i] = db.BlastRecipient{Row: row.Row, Phone: row.Phone, Message: row.Message}
	}
	cleanupOnError := true
	if r.Media != nil {
		// A losing insert must never remove the winning request's upload.
		dir := filepath.Join(s.root, id, fiberUtils.UUIDv4())
		defer func() {
			if cleanupOnError {
				_ = os.RemoveAll(dir)
			}
		}()
		var assets map[string]scheduledAsset
		assets, err = persistAsset(dir, r.MessageType, r.Media)
		if err != nil {
			return zero, err
		}
		var data []byte
		data, err = json.Marshal(assets[r.MessageType])
		if err != nil {
			return zero, err
		}
		b.AssetJSON = string(data)
	}
	// Parsing and copying uploads can outlive a purge. Check the original
	// slot under the same lock as PurgeDevice before committing the queue.
	unlock, err := instance.LockLogin(ctx)
	if err != nil {
		return zero, err
	}
	defer func() {
		unlock()
		if err == nil {
			s.notify()
		}
	}()
	paired := instance.PairedSender()
	if !s.currentSlot(ctx) || paired == nil || paired.JID() != account {
		err = pkgError.ErrDeviceNotFound
		if r.SenderRef != "" {
			err = changed
		}
		return zero, err
	}
	err = s.repo.CreateBlast(&b, rows)
	if err != nil && r.Media != nil {
		// A lost COMMIT response can leave a live job. The persisted path
		// includes this upload's UUID. On a read failure, defer cleanup to startup.
		stored, readErr := s.repo.GetBlast(slot, id)
		if readErr != nil {
			cleanupOnError = false
		} else if stored != nil && stored.AssetJSON == b.AssetJSON {
			b, err = *stored, nil
		}
	}
	if err != nil {
		return zero, err
	}
	cleanupOnError = false
	return blastView(&b), nil
}

func (s *BlastService) List(ctx context.Context, f send.BlastFilter) (pagination.Page[send.Blast], error) {
	var page pagination.Page[send.Blast]
	if err := validations.ValidateBlastFilter(ctx, &f, false); err != nil {
		return page, err
	}
	jobs, total, err := s.repo.ListBlasts(scheduleDeviceID(ctx), f.Status, f.Limit, f.Offset)
	if err != nil {
		return page, err
	}
	if !s.currentSlot(ctx) {
		return page, pkgError.ErrDeviceNotFound
	}
	page.Data = make([]send.Blast, len(jobs))
	for i := range jobs {
		page.Data[i] = blastView(&jobs[i])
	}
	page.Pagination = pagination.Metadata{Total: total, Limit: f.Limit, Offset: f.Offset}
	return page, nil
}

func (s *BlastService) lookup(ctx context.Context, id string) (*db.Blast, error) {
	b, err := s.repo.GetBlast(scheduleDeviceID(ctx), id)
	if err == nil && (b == nil || !s.currentSlot(ctx)) {
		return nil, pkgError.ErrBlastNotFound
	}
	return b, err
}

func (s *BlastService) Get(ctx context.Context, id string) (send.Blast, error) {
	b, err := s.lookup(ctx, id)
	if err != nil {
		return send.Blast{}, err
	}
	return blastView(b), nil
}

func (s *BlastService) Recipients(ctx context.Context, id string, f send.BlastFilter) (pagination.Page[send.BlastRecipient], error) {
	var page pagination.Page[send.BlastRecipient]
	if err := validations.ValidateBlastFilter(ctx, &f, true); err != nil {
		return page, err
	}
	if _, err := s.lookup(ctx, id); err != nil {
		return page, err
	}
	rows, total, err := s.repo.ListBlastRecipients(scheduleDeviceID(ctx), id, f.Status, f.Limit, f.Offset)
	if err != nil {
		return page, err
	}
	if !s.currentSlot(ctx) {
		return page, pkgError.ErrDeviceNotFound
	}
	page.Data = make([]send.BlastRecipient, len(rows))
	for i, row := range rows {
		page.Data[i] = send.BlastRecipient{Row: row.Row, Phone: row.Phone, Message: row.Message, Status: row.Status, SentAt: row.SentAt, MessageID: row.MessageID, LastError: row.LastError}
	}
	page.Pagination = pagination.Metadata{Total: total, Limit: f.Limit, Offset: f.Offset}
	return page, nil
}

func (s *BlastService) Action(ctx context.Context, id, action string) (send.Blast, error) {
	// A pending request must not act on a replacement slot reusing the same
	// alias and idempotency key. Serialize the control with purge, not sends.
	slot, _ := whatsapp.DeviceFromContext(ctx)
	if slot == nil {
		return send.Blast{}, pkgError.ErrDeviceNotFound
	}
	unlock, err := slot.LockLogin(ctx)
	if err != nil {
		return send.Blast{}, err
	}
	var changed bool
	defer func() {
		unlock()
		if changed {
			s.notify()
		}
	}()
	b, err := s.lookup(ctx, id)
	if err != nil {
		return send.Blast{}, err
	}
	if action == "resume" {
		if sender := slot.PairedSender(); sender == nil || sender.JID() != b.Account {
			return send.Blast{}, pkgError.DeviceStateError("reconnect the original WhatsApp account before resuming")
		}
	}
	changed, err = s.repo.ChangeBlastStatus(b.DeviceID, id, action)
	if err != nil {
		return send.Blast{}, err
	}
	if !changed {
		return send.Blast{}, pkgError.ValidationError("cannot " + action + " this blast in its current state")
	}
	if action == "cancel" {
		// Do not depend on the read below. A repeated cancel is rejected.
		s.releaseUpload(slot, b.AssetJSON)
	}
	result, err := s.Get(ctx, id)
	if err == nil && action == "cancel" && result.Sending == 0 && b.AssetJSON != "" {
		s.removeAsset(slot, b.ID, b.AssetJSON)
	}
	return result, err
}
