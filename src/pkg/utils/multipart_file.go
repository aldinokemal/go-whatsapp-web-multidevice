package utils

import (
	"fmt"
	"io"
	"mime/multipart"
	"net/textproto"
)

// NewMultipartFile turns src into the *multipart.FileHeader that send requests
// take for an uploaded file, as if it came from a form field named field. The
// part streams through a pipe into ReadForm, whose small memory limit spills it
// to a temporary file, so large media is not held in memory. Call cleanup once
// the header is no longer needed to remove that file.
func NewMultipartFile(field, filename, contentType string, src io.Reader) (header *multipart.FileHeader, cleanup func(), err error) {
	partHeader := make(textproto.MIMEHeader)
	partHeader.Set("Content-Disposition", multipart.FileContentDisposition(field, filename))
	partHeader.Set("Content-Type", contentType)

	pr, pw := io.Pipe()
	defer pr.Close()
	writer := multipart.NewWriter(pw)
	boundary := writer.Boundary()
	go func() {
		part, err := writer.CreatePart(partHeader)
		if err == nil {
			_, err = io.Copy(part, src)
		}
		if err == nil {
			err = writer.Close()
		}
		pw.CloseWithError(err)
	}()
	form, err := multipart.NewReader(pr, boundary).ReadForm(1 << 20)
	if err != nil {
		return nil, nil, err
	}
	files := form.File[field]
	if len(files) == 0 {
		_ = form.RemoveAll()
		return nil, nil, fmt.Errorf("multipart field %s missing", field)
	}
	return files[0], func() { _ = form.RemoveAll() }, nil
}

// ReadMultipartFile copies the complete part while its owning request is active.
func ReadMultipartFile(header *multipart.FileHeader) ([]byte, error) {
	file, err := header.Open()
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, header.Size))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != header.Size {
		return nil, io.ErrUnexpectedEOF
	}
	return data, nil
}
