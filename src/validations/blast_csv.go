package validations

import (
	"bufio"
	"encoding/csv"
	"fmt"
	"io"
	"mime/multipart"
	"strings"
	"unicode/utf8"

	domainSend "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
)

const (
	maxBlastCSVBytes       = 10 << 20
	maxBlastCSVColumns     = 256
	maxBlastCSVRecordBytes = 256 << 10
	maxBlastCSVRecords     = 100_000
	maxBlastMessageBytes   = 64 << 10
	maxBlastSnapshotBytes  = 32 << 20
	maxBlastPreviewSamples = 3
	maxBlastPreviewErrors  = 20
)

// ParseBlastCSV validates recipient records and renders previews in CSV order.
// Only creation requests need to keep the full snapshot in memory.
func ParseBlastCSV(file *multipart.FileHeader, template string, interval int, headersOnly bool, collect bool) (domainSend.BlastPreview, []domainSend.BlastSample, error) {
	if file == nil {
		return domainSend.BlastPreview{}, nil, pkgError.ValidationError("recipients_csv is required")
	}
	if file.Size > maxBlastCSVBytes {
		return domainSend.BlastPreview{}, nil, pkgError.ValidationError("recipients_csv exceeds 10 MiB")
	}
	upload, err := file.Open()
	if err != nil {
		return domainSend.BlastPreview{}, nil, pkgError.ValidationError("could not read recipients_csv")
	}
	defer upload.Close()

	fileLimit := &io.LimitedReader{R: upload, N: maxBlastCSVBytes + 1}
	recordLimit := &io.LimitedReader{R: fileLimit, N: maxBlastCSVRecordBytes + 1}
	input := bufio.NewReader(recordLimit)
	const bom = "\xef\xbb\xbf"
	if prefix, _ := input.Peek(len(bom)); string(prefix) == bom {
		_, _ = input.Discard(len(bom))
	}
	reader := csv.NewReader(input)
	reader.ReuseRecord = true
	skippedLines := 0
	readRecord := func() ([]string, error) {
		// csv.Reader skips blank lines inside Read. Consume them from the shared
		// buffer first so only the next record uses its budget, including quoted newlines.
		recordLimit.N = fileLimit.N
		for {
			prefix, err := input.Peek(2)
			if err != nil && err != io.EOF {
				return nil, pkgError.ValidationError("could not read recipients_csv")
			}
			if len(prefix) > 0 && prefix[0] == '\n' {
				_, _ = input.Discard(1)
			} else if string(prefix) == "\r\n" {
				_, _ = input.Discard(2)
			} else {
				break
			}
			skippedLines++
		}
		start := reader.InputOffset()
		// Permit one extra byte to distinguish a record at the limit from a longer one.
		recordLimit.N = maxBlastCSVRecordBytes + 1 - int64(input.Buffered())
		record, err := reader.Read()
		if fileLimit.N == 0 {
			return nil, pkgError.ValidationError("recipients_csv exceeds 10 MiB")
		}
		if reader.InputOffset()-start > maxBlastCSVRecordBytes {
			return nil, pkgError.ValidationError("recipients_csv record exceeds 256 KiB")
		}
		if parseErr, ok := err.(*csv.ParseError); ok {
			return nil, pkgError.ValidationError(fmt.Sprintf("invalid CSV structure at row %d", parseErr.StartLine+skippedLines))
		}
		if err != nil && err != io.EOF {
			return nil, pkgError.ValidationError("could not read recipients_csv")
		}
		return record, err
	}
	headers, err := readRecord()
	if err == io.EOF {
		return domainSend.BlastPreview{}, nil, pkgError.ValidationError("recipients_csv must start with a valid CSV header")
	}
	if err != nil {
		return domainSend.BlastPreview{}, nil, err
	}
	variables, columns, err := blastCSVColumns(headers)
	if err != nil {
		return domainSend.BlastPreview{}, nil, err
	}

	var compiled blastTemplate
	if !headersOnly {
		compiled, err = compileBlastTemplate(template, columns)
		if err != nil {
			return domainSend.BlastPreview{}, nil, err
		}
	}

	preview := domainSend.BlastPreview{
		Variables: variables,
		Previews:  make([]domainSend.BlastSample, 0, maxBlastPreviewSamples),
		Errors:    make([]domainSend.BlastRowError, 0, maxBlastPreviewErrors),
	}
	var snapshot []domainSend.BlastSample
	seen := make(map[string]struct{})
	phoneColumn := columns["phone"]
	var snapshotSize int
	for {
		record, readErr := readRecord()
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return domainSend.BlastPreview{}, nil, readErr
		}
		if preview.Total == maxBlastCSVRecords {
			return domainSend.BlastPreview{}, nil, pkgError.ValidationError("recipients_csv may contain at most 100,000 recipient rows")
		}
		row, _ := reader.FieldPos(0)
		row += skippedLines
		for _, value := range record {
			if !validBlastText(value) {
				return domainSend.BlastPreview{}, nil, pkgError.ValidationError(fmt.Sprintf("recipients_csv must be UTF-8 without NUL bytes (row %d)", row))
			}
		}

		preview.Total++
		phone, rowError := blastCSVPhone(record[phoneColumn], seen)
		var size int
		if rowError == "" && !headersOnly {
			record[phoneColumn] = phone
			size, rowError = compiled.renderedSize(record)
		}
		if rowError != "" {
			preview.Invalid++
			if len(preview.Errors) < maxBlastPreviewErrors {
				preview.Errors = append(preview.Errors, domainSend.BlastRowError{Row: row, Message: rowError})
			}
			continue
		}
		preview.Valid++
		if headersOnly {
			continue
		}

		snapshotSize += size
		if snapshotSize > maxBlastSnapshotBytes {
			return domainSend.BlastPreview{}, nil, pkgError.ValidationError("rendered blast messages exceed 32 MiB in total")
		}
		includePreview := len(preview.Previews) < maxBlastPreviewSamples
		if !includePreview && !collect {
			continue
		}
		sample := domainSend.BlastSample{Row: row, Phone: phone, Message: compiled.render(record, size)}
		if includePreview {
			preview.Previews = append(preview.Previews, sample)
		}
		if collect {
			snapshot = append(snapshot, sample)
		}
	}
	preview.EstimatedDurationSeconds = max(0, preview.Valid-1) * interval
	return preview, snapshot, nil
}

// PostgreSQL text cannot represent NUL. Reject it before a successful
// preview can produce a campaign that fails halfway through COPY.
func validBlastText(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

func blastCSVColumns(headers []string) ([]string, map[string]int, error) {
	if len(headers) > maxBlastCSVColumns {
		return nil, nil, pkgError.ValidationError("recipients_csv may contain at most 256 columns")
	}
	variables := make([]string, len(headers))
	columns := make(map[string]int, len(headers))
	for i, header := range headers {
		key := strings.TrimSpace(header)
		if key == "" || !validBlastText(key) || strings.ContainsAny(key, "{}") {
			return nil, nil, pkgError.ValidationError(fmt.Sprintf("invalid CSV header at column %d", i+1))
		}
		if _, exists := columns[key]; exists {
			return nil, nil, pkgError.ValidationError(fmt.Sprintf("duplicate CSV header at column %d", i+1))
		}
		variables[i] = key
		columns[key] = i
	}
	if _, exists := columns["phone"]; !exists {
		return nil, nil, pkgError.ValidationError("recipients_csv requires a phone column")
	}
	return variables, columns, nil
}

func blastCSVPhone(value string, seen map[string]struct{}) (string, string) {
	digits := strings.TrimPrefix(strings.TrimSpace(value), "+")
	// A country calling code alone can take up to three digits.
	if len(digits) < 4 || len(digits) > 15 || digits[0] == '0' || strings.Trim(digits, "0123456789") != "" {
		return "", "phone must be an international number with 4 to 15 digits and an optional leading +"
	}
	if _, exists := seen[digits]; exists {
		return "", "duplicate phone number"
	}
	// CSV fields share their record's backing string. Keep just the phone.
	digits = strings.Clone(digits)
	seen[digits] = struct{}{}
	return digits, ""
}

type blastTemplatePart struct {
	text   string
	column int // -1 for literal text.
}

type blastTemplate struct {
	parts       []blastTemplatePart
	occurrences []int
	literalSize int
}

func compileBlastTemplate(template string, columns map[string]int) (blastTemplate, error) {
	if len(template) > maxBlastMessageBytes {
		return blastTemplate{}, pkgError.ValidationError("blast template exceeds 64 KiB")
	}
	if !validBlastText(template) {
		return blastTemplate{}, pkgError.ValidationError("blast template must be UTF-8 without NUL bytes")
	}
	result := blastTemplate{occurrences: make([]int, len(columns))}
	malformed := pkgError.ValidationError("malformed blast template tag; use {{column_name}}")
	for template != "" {
		start, end := strings.Index(template, "{{"), strings.Index(template, "}}")
		if end >= 0 && (start < 0 || end < start) {
			return blastTemplate{}, malformed
		}
		if start < 0 {
			result.addLiteral(template)
			break
		}
		if end < 0 {
			return blastTemplate{}, malformed
		}
		result.addLiteral(template[:start])
		key := strings.TrimSpace(template[start+2 : end])
		if key == "" || strings.ContainsAny(key, "{}") {
			return blastTemplate{}, malformed
		}
		// FormData sends CRLF, while encoding/csv normalizes quoted newlines to LF.
		column, exists := columns[strings.ReplaceAll(key, "\r\n", "\n")]
		if !exists {
			return blastTemplate{}, pkgError.ValidationError("blast template references a column absent from the CSV header")
		}
		result.parts = append(result.parts, blastTemplatePart{column: column})
		result.occurrences[column]++
		template = template[end+2:]
	}
	return result, nil
}

func (t *blastTemplate) addLiteral(text string) {
	if text != "" {
		t.parts = append(t.parts, blastTemplatePart{text: text, column: -1})
		t.literalSize += len(text)
	}
}

func (t blastTemplate) renderedSize(record []string) (int, string) {
	size := t.literalSize
	for column, count := range t.occurrences {
		if count == 0 {
			continue
		}
		value := record[column]
		if strings.TrimSpace(value) == "" {
			return 0, fmt.Sprintf("template value is empty in CSV column %d", column+1)
		}
		if len(value) > (maxBlastMessageBytes-size)/count {
			return 0, "rendered message exceeds 64 KiB"
		}
		size += len(value) * count
	}
	return size, ""
}

func (t blastTemplate) render(record []string, size int) string {
	if len(t.parts) == 1 && t.parts[0].column == -1 {
		return t.parts[0].text
	}
	var message strings.Builder
	message.Grow(size)
	for _, part := range t.parts {
		if part.column == -1 {
			message.WriteString(part.text)
		} else {
			message.WriteString(record[part.column])
		}
	}
	return message.String()
}
