package usecase

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
)

// Verify the shared media once per preview or create. A valid Content-Type
// does not guarantee that the sender can decode the image or extract a frame.
func validateBlastAttachment(ctx context.Context, r send.BlastRequest) error {
	switch r.MessageType {
	case "image":
		f, err := r.Media.Open()
		if err != nil {
			return pkgError.InternalServerError("could not read the attachment")
		}
		defer f.Close()
		_, format, err := utils.DecodeImageWithinBudget(f)
		if err != nil || (format != "jpeg" && format != "png") {
			return pkgError.ValidationError("image must be a decodable JPEG or PNG within the image size limits")
		}
	case "video":
		dir, err := os.MkdirTemp("", "gowa-blast-video-*")
		if err != nil {
			return pkgError.InternalServerError("could not stage the video")
		}
		defer os.RemoveAll(dir)
		// SaveMultipartFile may move a disk-backed upload. Copy it instead
		// so a successful preflight leaves the request available to enqueue.
		assets, err := persistAsset(dir, "video", r.Media)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		if _, err = extractVideoThumbnail(ctx, assets["video"].Path); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(err, exec.ErrNotFound) {
				return pkgError.InternalServerError("ffmpeg not installed")
			}
			return pkgError.ValidationError("video must contain a decodable frame")
		}
	}
	return nil
}
