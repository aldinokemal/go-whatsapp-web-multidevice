package mcp

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/jpeg"
	"image/png"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestInlineImageFilename(t *testing.T) {
	fixture := image.NewRGBA(image.Rect(0, 0, 180, 90))
	var pngFile, jpegFile bytes.Buffer
	require.NoError(t, png.Encode(&pngFile, fixture))
	require.NoError(t, jpeg.Encode(&jpegFile, fixture, nil))

	for _, tc := range []struct {
		filename, wantName string
		data               []byte
	}{
		{"", "image.png", pngFile.Bytes()},
		{"portrait", "portrait.jpg", jpegFile.Bytes()},
		{"photo.PNG", "photo.PNG", pngFile.Bytes()},
	} {
		t.Run(tc.wantName, func(t *testing.T) {
			_, upload, cleanup, err := mediaSource(callReq(map[string]any{
				"filename":       tc.filename,
				"content_base64": base64.StdEncoding.EncodeToString(tc.data),
			}), "image")
			require.NoError(t, err)
			t.Cleanup(cleanup)
			require.Equal(t, tc.wantName, upload.Filename)
		})
	}
}
