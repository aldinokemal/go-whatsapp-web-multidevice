package usecase

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"time"

	db "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/socket"
)

// Start runs once during startup, before the HTTP server accepts new uploads.
// A send interrupted after claim is never silently replayed.
func (s *BlastService) Start(ctx context.Context) (<-chan struct{}, error) {
	if err := s.repo.RecoverBlasts(s.now()); err != nil {
		return nil, err
	}
	garbageCollectSendAssets(s.root, s.repo.LiveBlastIDs, removeOrphanBlastAssets)
	s.wake = make(chan struct{}, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer s.uploads.Clear()
		defer s.writes.Wait()
		// Backstop for scheduled starts, restarts and reconnects.
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for ctx.Err() == nil {
			s.runDue(ctx)
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			case <-s.wake:
			}
		}
	}()
	return done, nil
}

// Coalesce simultaneous wakeups. SQLite always rechecks the account deadline.
func (s *BlastService) notify() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *BlastService) runDue(ctx context.Context) {
	// A paused blast may never be claimed again. Discard its keys on expiry,
	// purge or re-pairing, even if the due scan has no work for that slot.
	now := s.now()
	s.uploads.Range(func(key, value any) bool {
		slot, upload := key.(*whatsapp.DeviceInstance), value.(*blastUpload)
		current, _ := s.manager.GetDevice(slot.ID())
		account, _, _ := slot.Identity() // JID alone may be an unpaired registry hint.
		if current != slot || account != upload.account || slot.ADJID() != upload.pairing || !now.Before(upload.expires) {
			s.uploads.CompareAndDelete(slot, upload)
		}
		return true
	})
	jobs, err := s.repo.DueBlasts(now)
	if err != nil {
		logrus.WithError(err).Error("failed to check due blasts")
		return
	}
	for _, b := range jobs {
		if ctx.Err() != nil {
			return
		}
		slot, ok := s.manager.GetDevice(b.DeviceID)
		if !ok || slot == nil {
			continue
		}
		if _, busy := s.active.LoadOrStore(slot, struct{}{}); busy {
			continue
		}
		s.writes.Go(func() {
			defer s.active.Delete(slot)
			sender := slot.PairedSender()
			// Check before locking. A dial can stall even an IsConnected call.
			if sender == nil || !s.online(sender.GetClient()) {
				return
			}
			unlock, ok := slot.TryLockLogin()
			if !ok {
				return
			}
			release, admitted := sender.BeginSend()
			if !admitted {
				unlock()
				return
			}
			defer release()
			job, row := s.claim(ctx, slot, sender, b.ID)
			// Purge and logout drain admitted sends. Enqueue must not wait
			// for the network or for retries of an outcome write.
			unlock()
			if row != nil {
				s.deliverBlast(ctx, slot, sender, *job, *row)
			}
		})
	}
}

func (s *BlastService) claim(ctx context.Context, slot, sender *whatsapp.DeviceInstance, id string) (*db.Blast, *db.BlastRecipient) {
	if current, _ := s.manager.GetDevice(slot.ID()); current != slot || ctx.Err() != nil {
		return nil, nil
	}
	// An alias and idempotency key can be reused after purge. Read the
	// attachment and account under the slot gate, never from the due scan.
	b, err := s.repo.GetBlast(slot.ID(), id)
	if err != nil {
		logrus.WithError(err).Warn("failed to read blast before claim")
		return nil, nil
	}
	if b == nil || ctx.Err() != nil {
		return nil, nil
	}
	if sender.JID() != b.Account {
		if _, err := s.repo.ChangeBlastStatus(b.DeviceID, b.ID, "pause"); err != nil {
			logrus.WithError(err).Warn("failed to pause blast after account change")
		}
		return nil, nil
	}
	row, err := s.repo.ClaimBlastRecipient(b.DeviceID, b.ID, sender.GenerateMessageID(), s.now())
	if err != nil {
		logrus.WithError(err).Warn("failed to claim blast recipient")
		return nil, nil
	}
	return b, row
}

const blastReachoutReason = "WhatsApp restricted this account (463). Check the account before resuming."

var (
	errBlastAttachment  = errors.New("Blast attachment is missing or unreadable.")
	errBlastDuplicate   = errors.New("Skipped duplicate WhatsApp recipient.")
	errBlastReservation = errors.New("could not reserve the blast recipient")
)

// The base sender sees the resolved destination and the exact boundary
// between local preparation and SendMessage. Each claim owns its own attempt.
type blastAttemptKey struct{}
type blastAttempt struct {
	repo       db.BlastRepository
	id         string
	dispatched bool
	upload     *blastUpload
}

// blastUpload is the last attachment a slot uploaded. Recipients share it, as
// forwards of one message already do. Only one delivery per slot runs at a time.
type blastUpload struct {
	// These fields are immutable while the worker checks for stale entries.
	account string
	pairing string // companion JID, new for every pairing of the same number
	asset   string
	expires time.Time

	kind whatsmeow.MediaType
	sum  [sha256.Size]byte
	resp whatsmeow.UploadResponse
}

func offlineBeforeSend(err error) bool {
	var disconnected *whatsmeow.DisconnectedError
	return errors.Is(err, pkgError.ErrNotConnected) || errors.Is(err, pkgError.ErrNotLoggedIn) ||
		errors.Is(err, whatsmeow.ErrNotLoggedIn) || errors.Is(err, whatsmeow.ErrNotConnected) ||
		errors.Is(err, socket.ErrSocketClosed) || errors.As(err, &disconnected)
}

func (s *BlastService) deliverBlast(parent context.Context, slot, sender *whatsapp.DeviceInstance, b db.Blast, row db.BlastRecipient) {
	// Stop new dispatches on shutdown, but let an in-flight send receive its ACK.
	worker := whatsapp.ContextForQueuedSend(context.WithoutCancel(parent), sender)
	ctx, cancel := context.WithTimeout(worker, 2*time.Minute)
	defer cancel()
	attempt := &blastAttempt{repo: s.repo, id: b.ID}
	if b.AssetJSON != "" {
		saved, _ := s.uploads.Load(slot)
		upload, _ := saved.(*blastUpload)
		now := s.now()
		if upload == nil || upload.account != b.Account || upload.pairing != sender.ADJID() || upload.asset != b.AssetJSON || !now.Before(upload.expires) {
			upload = &blastUpload{account: b.Account, pairing: sender.ADJID(), asset: b.AssetJSON, expires: now.Add(24 * time.Hour)}
			s.uploads.Store(slot, upload)
		}
		attempt.upload = upload
	}
	ctx = context.WithValue(whatsapp.ContextWithSendMessageID(ctx, row.MessageID), blastAttemptKey{}, attempt)
	var err error
	if parent.Err() != nil || slot.GetClient() != sender.GetClient() || !s.online(sender.GetClient()) {
		err = pkgError.ErrNotConnected
	} else {
		err = s.dispatchBlast(ctx, b, row)
	}
	// Both the blast and recipient expose this reason. Upstream errors can
	// include local paths, signed upload URLs and media tool output.
	status, reason := "sent", ""
	var invalidJID pkgError.InvalidJID
	var paced pkgError.SendPacingError
	switch {
	case err == nil:
	case errors.As(err, &paced):
		// Send pacing refused the row before dispatch. Keep it and hold the
		// account until the allowance returns.
		status = "pending"
	case errors.Is(err, pkgError.ErrWaReachoutTimelock):
		status, reason = "restricted", blastReachoutReason
	case errors.Is(err, errBlastDuplicate):
		status, reason = "failed", errBlastDuplicate.Error()
	case err == whatsmeow.ErrNotLoggedIn:
		// SendMessage checks its own ID before preparing or writing a frame.
		status = "pending"
	case !attempt.dispatched && (offlineBeforeSend(err) || errors.Is(err, errBlastReservation)):
		status = "pending"
	case errors.Is(err, whatsmeow.ErrRecipientNotOnWhatsApp), errors.As(err, &invalidJID):
		status, reason = "failed", "Recipient number is invalid or not registered on WhatsApp."
	case errors.Is(err, whatsmeow.ErrServerReturnedError):
		status, reason = "failed", "WhatsApp rejected the message."
	case attempt.dispatched || errors.Is(err, whatsmeow.ErrMessageTimedOut):
		status, reason = "unknown", "WhatsApp acknowledgment uncertain. Not retried."
	case errors.Is(err, errBlastAttachment):
		status, reason = "failed", errBlastAttachment.Error()
	case b.MessageType != "text":
		status, reason = "failed", "Could not prepare, upload or send the attachment."
	default:
		status, reason = "failed", "Could not send the message."
	}
	// A temporary SQLite failure should only retry recording the outcome.
	// Keep the account occupied until its restriction and outcome are durable.
	finished := s.now()
	stop := parent.Done()
	var grace <-chan time.Time
	for delay := time.Second; ; delay = min(delay*2, 30*time.Second) {
		var writeErr error
		if status == "pending" {
			writeErr = s.repo.ReleaseBlastRecipient(b.DeviceID, b.ID, row.MessageID, finished, paced.RetryAfter)
		} else {
			writeErr = s.repo.FinishBlastRecipient(b.DeviceID, b.ID, row.MessageID, status, reason, finished)
		}
		if writeErr == nil {
			break
		}
		logrus.WithError(writeErr).WithField("blast_id", b.ID).Warn("failed to persist blast outcome")
		if job, lookupErr := s.repo.GetBlast(b.DeviceID, b.ID); lookupErr == nil && (job == nil || job.Sending == 0) {
			s.releaseUpload(slot, b.AssetJSON)
			return
		}
		select {
		case <-stop:
			// Retry the known result immediately, then briefly during shutdown.
			// Never dispatch again, even if the first write failed after an ACK.
			stop = nil
			grace = time.After(2 * time.Second)
			delay = 50 * time.Millisecond
		case <-grace:
			if status == "restricted" {
				s.repo.QueueBlastPause(b.Account, reason)
			}
			return
		case <-time.After(delay):
		}
	}
	// Wake at the actual deadline, so the polling period is not added to
	// every interval. No sleeping goroutine or open transaction holds the slot.
	if status != "pending" && s.wake != nil && parent.Err() == nil {
		deadline := finished.Add(time.Duration(b.IntervalSeconds) * time.Second)
		time.AfterFunc(deadline.Sub(s.now()), s.notify)
	}
	if b.AssetJSON != "" {
		job, err := s.repo.GetBlast(b.DeviceID, b.ID)
		if err == nil && (job == nil || job.Status == "completed" || job.Status == "cancelled") {
			s.removeAsset(slot, b.ID, b.AssetJSON)
		} else if err != nil {
			// The blast may have ended. At worst the next recipient uploads again.
			s.releaseUpload(slot, b.AssetJSON)
		}
	}
}

func (s *BlastService) dispatchBlast(ctx context.Context, b db.Blast, row db.BlastRecipient) (err error) {
	// Only a known login rejection before SendMessage permits requeue.
	defer func() {
		if failure := recover(); failure != nil {
			switch failure {
			case pkgError.ErrNotConnected, pkgError.ErrNotLoggedIn, pkgError.ErrWaCLI:
				err = pkgError.ErrNotConnected
			default:
				logrus.WithField("blast_id", b.ID).Error("unexpected panic during blast dispatch")
				err = errors.New("unexpected blast dispatch failure")
			}
		}
	}()
	base := send.BaseRequest{Phone: row.Phone}
	if b.MessageType == "text" {
		_, err = s.base.SendText(ctx, send.MessageRequest{BaseRequest: base, Message: row.Message})
		return err
	}
	var asset scheduledAsset
	if json.Unmarshal([]byte(b.AssetJSON), &asset) != nil || asset.Path == "" {
		return errBlastAttachment
	}
	media, err := hydrateAsset(asset, b.MessageType)
	if err != nil {
		return errBlastAttachment
	}
	defer media.cleanup()
	switch b.MessageType {
	case "image":
		_, err = s.base.SendImage(ctx, send.ImageRequest{BaseRequest: base, Caption: row.Message, Image: media.Header, Compress: true})
	case "video":
		_, err = s.base.SendVideo(ctx, send.VideoRequest{BaseRequest: base, Caption: row.Message, Video: media.Header})
	case "file":
		_, err = s.base.SendFile(ctx, send.FileRequest{BaseRequest: base, Caption: row.Message, File: media.Header})
	default:
		return errors.New("unsupported blast message type")
	}
	return err
}
