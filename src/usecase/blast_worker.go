package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	db "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow"
)

// Start runs once during startup, before the HTTP server accepts new uploads.
// A send interrupted after claim is never silently replayed.
func (s *BlastService) Start(ctx context.Context) (<-chan struct{}, error) {
	if err := s.repo.RecoverBlasts(s.now()); err != nil {
		return nil, err
	}
	garbageCollectSendAssets(s.root, s.repo.LiveBlastIDs)
	s.wake = make(chan struct{}, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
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
	jobs, err := s.repo.DueBlasts(s.now())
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
		if client := slot.GetClient(); client == nil || !s.online(client) {
			continue
		}
		unlock, ok := slot.TryLockLogin()
		if !ok {
			continue
		}
		// PurgeDevice shares this lock. Keep it until the outcome and account
		// cooldown are durable, even when cancellation arrives during dispatch.
		s.writes.Go(func() {
			defer unlock()
			s.claimAndDeliver(ctx, slot, b)
		})
	}
}

func (s *BlastService) claimAndDeliver(ctx context.Context, slot *whatsapp.DeviceInstance, b db.Blast) {
	if current, _ := s.manager.GetDevice(b.DeviceID); current != slot || ctx.Err() != nil {
		return
	}
	client := slot.GetClient()
	if client == nil || !s.online(client) {
		return
	}
	if whatsapp.OwnSenderJID(client) != b.Account {
		if _, err := s.repo.ChangeBlastStatus(b.DeviceID, b.ID, "pause"); err != nil {
			logrus.WithError(err).Warn("failed to pause blast after account change")
		}
		return
	}
	sender := whatsapp.NewDeviceInstance(b.DeviceID, client, slot.GetChatStorage())
	row, err := s.repo.ClaimBlastRecipient(b.DeviceID, b.ID, client.GenerateMessageID(), s.now())
	if err != nil {
		logrus.WithError(err).Warn("failed to claim blast recipient")
		return
	}
	if row != nil {
		s.deliverBlast(ctx, sender, b, *row)
	}
}

const blastReachoutReason = "WhatsApp restricted this account (463). Check the account before resuming."

var errBlastAttachment = errors.New("Blast attachment is missing or unreadable.")

func (s *BlastService) deliverBlast(parent context.Context, sender *whatsapp.DeviceInstance, b db.Blast, row db.BlastRecipient) {
	ctx, cancel := context.WithTimeout(whatsapp.ContextWithDevice(context.WithoutCancel(parent), sender), 2*time.Minute)
	defer cancel()
	err := s.dispatchBlast(whatsapp.ContextWithSendMessageID(ctx, row.MessageID), b, row)
	// Both the blast and recipient expose this reason. Upstream errors can
	// include local paths, signed upload URLs and media tool output.
	status, reason := "sent", ""
	var disconnected *whatsmeow.DisconnectedError
	var invalidJID pkgError.InvalidJID
	switch {
	case err == nil:
	case errors.Is(err, whatsmeow.ErrMessageTimedOut), errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled), errors.As(err, &disconnected), errors.Is(err, whatsmeow.ErrNotConnected):
		status, reason = "unknown", "WhatsApp acknowledgment uncertain. Not retried."
	case errors.Is(err, pkgError.ErrWaReachoutTimelock):
		status, reason = "failed", blastReachoutReason
	case errors.Is(err, whatsmeow.ErrRecipientNotOnWhatsApp), errors.As(err, &invalidJID):
		status, reason = "failed", "Recipient number is invalid or not registered on WhatsApp."
	case errors.Is(err, whatsmeow.ErrServerReturnedError):
		status, reason = "failed", "WhatsApp rejected the message."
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
	for {
		var writeErr error
		if errors.Is(err, pkgError.ErrWaReachoutTimelock) {
			writeErr = s.repo.PauseBlastsByAccount(b.Account, reason)
		}
		if writeErr == nil {
			writeErr = s.repo.FinishBlastRecipient(b.DeviceID, b.ID, row.MessageID, status, reason, finished)
		}
		if writeErr == nil {
			break
		}
		logrus.WithError(writeErr).WithField("blast_id", b.ID).Warn("failed to persist blast outcome")
		if job, lookupErr := s.repo.GetBlast(b.DeviceID, b.ID); lookupErr == nil && (job == nil || job.Sending == 0) {
			return
		}
		select {
		case <-parent.Done():
			return
		case <-time.After(time.Second):
		}
	}
	// Wake at the actual deadline, so the polling period is not added to
	// every interval. No sleeping goroutine or open transaction holds the slot.
	if s.wake != nil && parent.Err() == nil {
		deadline := finished.Add(time.Duration(b.IntervalSeconds) * time.Second)
		time.AfterFunc(deadline.Sub(s.now()), s.notify)
	}
	if b.AssetJSON != "" {
		job, err := s.repo.GetBlast(b.DeviceID, b.ID)
		if err == nil && (job == nil || job.Status == "completed" || job.Status == "cancelled") {
			s.removeAssets(b.ID)
		}
	}
}

func (s *BlastService) removeAssets(id string) {
	if err := os.RemoveAll(filepath.Join(s.root, id)); err != nil {
		logrus.WithError(err).Warn("blast media cleanup failed")
	}
}

func (s *BlastService) dispatchBlast(ctx context.Context, b db.Blast, row db.BlastRecipient) (err error) {
	// MustLogin can panic when the connection drops mid-send.
	defer func() {
		if recover() != nil {
			err = whatsmeow.ErrNotConnected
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
