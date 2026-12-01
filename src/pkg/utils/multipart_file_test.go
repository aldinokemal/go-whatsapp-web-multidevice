package utils_test

import (
	"io"
	"strings"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/stretchr/testify/require"
)

func TestReadMultipartFileRejectsIncompletePart(t *testing.T) {
	file, cleanup, err := utils.NewMultipartFile("file", "note.txt", "text/plain", strings.NewReader("fixture"))
	require.NoError(t, err)
	t.Cleanup(cleanup)
	file.Size++
	data, err := utils.ReadMultipartFile(file)
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	require.Nil(t, data)
}
