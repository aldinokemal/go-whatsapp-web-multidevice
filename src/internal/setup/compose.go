package setup

import (
	"fmt"
	"regexp"
)

var releaseTag = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

func renderCompose(version string) ([]byte, error) {
	if len(version) > 128 || !releaseTag.MatchString(version) {
		return nil, ErrInput
	}
	return fmt.Appendf(nil, `services:
  gowa:
    image: ghcr.io/aldinokemal/go-whatsapp-web-multidevice:%s
    env_file: .env
    ports:
      - "127.0.0.1:3000:3000"
    volumes:
      - ./storages:/app/storages
      - ./statics:/app/statics
`, version), nil
}
