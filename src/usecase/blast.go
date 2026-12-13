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
	wake    chan struct{}
}

func NewBlastService(repo db.BlastRepository, base send.ISendUsecase, manager *whatsapp.DeviceManager, mediaRoot string) *BlastService {
	return &BlastService{
		repo: repo, base: base, manager: manager, root: filepath.Join(mediaRoot, "blasts"),
		now:    func() time.Time { return time.Now().UTC() },
		online: func(c *whatsmeow.Client) bool { return c.IsConnected() && c.IsLoggedIn() },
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
	p, _, _, err := s.prepare(ctx, r, false)
	return p, err
}

// Both preview and enqueue validate the entire file. Only enqueue retains
// rendered rows, so the preview response never grows with the recipient count.
func (s *BlastService) prepare(ctx context.Context, r send.BlastRequest, create bool) (send.BlastPreview, []send.BlastSample, time.Time, error) {
	headersOnly := !create && r.MessageType == "" && r.Name == "" && r.Template == "" && r.IntervalSeconds == nil && r.ScheduledAt == "" && r.Timezone == "" && r.Media == nil
	at, err := validations.ValidateBlast(ctx, r, s.now(), headersOnly)
	if err != nil {
		return send.BlastPreview{}, nil, at, err
	}
	interval := 2
	if r.IntervalSeconds != nil {
		interval = *r.IntervalSeconds
	}
	p, samples, err := validations.ParseBlastCSV(r.CSV, r.Template, interval, headersOnly, create)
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
	account := whatsapp.OwnSenderJID(whatsapp.ClientFromContext(ctx))
	if account == "" {
		return zero, pkgError.ErrNotLoggedIn
	}
	id := fiberUtils.UUIDv4()
	hash := ""
	if key := whatsapp.IdempotencyKeyFromContext(ctx); key != "" {
		id = fmt.Sprintf("%x", sha256.Sum256([]byte("gowa-blast\x00"+slot+"\x00"+key)))
		release, err := sendIdempotency.acquire(ctx, id)
		if err != nil {
			return zero, err
		}
		defer release()
		hash, err = blastFingerprint(r)
		if err != nil {
			return zero, err
		}
		prior, err := s.repo.GetBlast(slot, id)
		if err != nil {
			return zero, err
		}
		if prior != nil {
			if prior.Account != account || prior.RequestHash != hash {
				return zero, pkgError.IdempotencyKeyReusedError("Idempotency-Key was already used for another blast")
			}
			return blastView(prior), nil
		}
	}
	_, samples, at, err := s.prepare(ctx, r, true)
	if err != nil {
		return zero, err
	}
	b := db.Blast{
		ID: id, DeviceID: slot, Account: account, RequestHash: hash,
		Name: strings.TrimSpace(r.Name), MessageType: r.MessageType, IntervalSeconds: 2,
		ScheduledAt: at, CreatedAt: s.now(),
	}
	if r.IntervalSeconds != nil {
		b.IntervalSeconds = *r.IntervalSeconds
	}
	rows := make([]db.BlastRecipient, len(samples))
	for i, row := range samples {
		rows[i] = db.BlastRecipient{Row: row.Row, Phone: row.Phone, Message: row.Message}
	}
	if r.Media != nil {
		// A losing insert must never remove the winning request's upload.
		dir := filepath.Join(s.root, id, fiberUtils.UUIDv4())
		defer func() {
			if err != nil {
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
	instance, _ := whatsapp.DeviceFromContext(ctx)
	unlock, err := instance.LockLogin(ctx)
	if err != nil {
		return zero, err
	}
	defer unlock()
	if current, _ := s.manager.GetDevice(slot); current != instance || whatsapp.OwnSenderJID(instance.GetClient()) != account {
		err = pkgError.ErrDeviceNotFound
		return zero, err
	}
	err = s.repo.CreateBlast(&b, rows)
	if err != nil {
		return zero, err
	}
	s.notify()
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
	page.Data = make([]send.Blast, len(jobs))
	for i := range jobs {
		page.Data[i] = blastView(&jobs[i])
	}
	page.Pagination = pagination.Metadata{Total: total, Limit: f.Limit, Offset: f.Offset}
	return page, nil
}

func (s *BlastService) lookup(ctx context.Context, id string) (*db.Blast, error) {
	b, err := s.repo.GetBlast(scheduleDeviceID(ctx), id)
	if err == nil && b == nil {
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
	page.Data = make([]send.BlastRecipient, len(rows))
	for i, row := range rows {
		page.Data[i] = send.BlastRecipient{Row: row.Row, Phone: row.Phone, Message: row.Message, Status: row.Status, SentAt: row.SentAt, MessageID: row.MessageID, LastError: row.LastError}
	}
	page.Pagination = pagination.Metadata{Total: total, Limit: f.Limit, Offset: f.Offset}
	return page, nil
}

func (s *BlastService) Action(ctx context.Context, id, action string) (send.Blast, error) {
	b, err := s.lookup(ctx, id)
	if err != nil {
		return send.Blast{}, err
	}
	if action == "resume" && b.Account != whatsapp.OwnSenderJID(whatsapp.ClientFromContext(ctx)) {
		return send.Blast{}, pkgError.DeviceStateError("reconnect the original WhatsApp account before resuming")
	}
	ok, err := s.repo.ChangeBlastStatus(b.DeviceID, id, action)
	if err != nil {
		return send.Blast{}, err
	}
	if !ok {
		return send.Blast{}, pkgError.ValidationError("cannot " + action + " this blast in its current state")
	}
	s.notify()
	result, err := s.Get(ctx, id)
	if err == nil && action == "cancel" && result.Sending == 0 && b.AssetJSON != "" {
		s.removeAssets(b.ID)
	}
	return result, err
}
