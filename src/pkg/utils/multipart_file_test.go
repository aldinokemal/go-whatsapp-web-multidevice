package utils_test

import (
	"io"
	"strings"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/stretchr/testify/require"
)

func TestReadMultipartFile(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content string
		size    int64
		wantErr error
	}{
		{"complete", "fixture", 7, nil},
		{"empty", "", 0, nil},
		{"truncated", "fixture", 8, io.ErrUnexpectedEOF},
		{"missing contents", "", 1, io.ErrUnexpectedEOF},
		{"negative size", "fixture", -1, io.ErrUnexpectedEOF},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file, cleanup, err := utils.NewMultipartFile("file", "note.txt", "text/plain", strings.NewReader(tc.content))
			require.NoError(t, err)
			t.Cleanup(cleanup)
			file.Size = tc.size
			data, err := utils.ReadMultipartFile(file)
			require.ErrorIs(t, err, tc.wantErr)
			if tc.wantErr != nil {
				require.Nil(t, data)
				return
			}
			require.Equal(t, tc.content, string(data))
		})
	}
}
