package validations

import (
	"bytes"
	"fmt"
	"mime/multipart"
	"strings"
	"testing"
	"time"

	domainSend "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func blastCSVUpload(t *testing.T, payload string) *multipart.FileHeader {
	t.Helper()
	var request bytes.Buffer
	writer := multipart.NewWriter(&request)
	part, err := writer.CreateFormFile("recipients_csv", "recipients.csv")
	require.NoError(t, err)
	_, err = part.Write([]byte(payload))
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	form, err := multipart.NewReader(&request, writer.Boundary()).ReadForm(1 << 20)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, form.RemoveAll()) })
	return form.File["recipients_csv"][0]
}

func TestParseBlastCSVPreviewAndSnapshotParity(t *testing.T) {
	for _, recipients := range []int{1, 2, 3, 1000, 10000} {
		t.Run(fmt.Sprint(recipients), func(t *testing.T) {
			var csv strings.Builder
			csv.WriteString("phone,name\n")
			for i := 0; i < recipients; i++ {
				fmt.Fprintf(&csv, "155501%05d,Recipient %d\n", i, i)
			}
			file := blastCSVUpload(t, csv.String())
			preview, collected, err := ParseBlastCSV(file, "Hello {{name}}, {{phone}}", 2, false, false)
			require.NoError(t, err)
			assert.Empty(t, collected)
			assert.Equal(t, recipients, preview.Total)
			assert.Equal(t, recipients, preview.Valid)
			assert.Zero(t, preview.Invalid)
			assert.Equal(t, (recipients-1)*2, preview.EstimatedDurationSeconds)
			assert.Equal(t, []string{"phone", "name"}, preview.Variables)
			assert.Equal(t, []domainSend.BlastRowError{}, preview.Errors)
			assert.Len(t, preview.Previews, min(recipients, 3))
			assert.Equal(t, domainSend.BlastSample{
				Row: 2, Phone: "15550100000", Message: "Hello Recipient 0, 15550100000",
			}, preview.Previews[0])

			creation, snapshot, err := ParseBlastCSV(file, "Hello {{name}}, {{phone}}", 2, false, true)
			require.NoError(t, err)
			require.Len(t, snapshot, recipients)
			assert.Equal(t, preview, creation)
			assert.Equal(t, preview.Previews, snapshot[:len(preview.Previews)])
			assert.Equal(t, recipients+1, snapshot[recipients-1].Row)
		})
	}
}

func TestParseBlastCSVQuotedBOMAndSinglePass(t *testing.T) {
	file := blastCSVUpload(t, "\xef\xbb\xbf\" name \",\" phone \",city\r\n\"José, 🎉\r\n{{phone}}\",+15550100000,Yogyakarta\r\n1555,+15550100001,\r\n")
	preview, samples, err := ParseBlastCSV(file, "{{ name }} / {{city}} / {{phone}}", 9, false, true)
	require.NoError(t, err)
	assert.Equal(t, []string{"name", "phone", "city"}, preview.Variables)
	assert.Equal(t, 2, preview.Total)
	assert.Equal(t, 1, preview.Invalid)
	assert.Equal(t, []domainSend.BlastSample{
		{Row: 2, Phone: "15550100000", Message: "José, 🎉\n{{phone}} / Yogyakarta / 15550100000"},
	}, samples)
	require.Len(t, preview.Errors, 1)
	assert.Equal(t, 4, preview.Errors[0].Row)
	assert.Contains(t, preview.Errors[0].Message, "column 3")
}

func TestParseBlastCSVMultilineHeaderFromBrowser(t *testing.T) {
	file := blastCSVUpload(t, "phone,\"First\r\nName\"\r\n15550100000,Alex\r\n")
	headers, _, err := ParseBlastCSV(file, "", 2, true, false)
	require.NoError(t, err)
	require.Equal(t, []string{"phone", "First\nName"}, headers.Variables)
	// Browser FormData converts LF to CRLF, even inside an inserted tag.
	preview, rows, err := ParseBlastCSV(file, "Hi\r\n{{First\r\nName}}!", 2, false, true)
	require.NoError(t, err)
	require.Equal(t, []domainSend.BlastSample{{Row: 3, Phone: "15550100000", Message: "Hi\r\nAlex!"}}, rows)
	require.Equal(t, rows, preview.Previews)
}

func TestParseBlastCSVAllRowErrorsCount(t *testing.T) {
	var csv strings.Builder
	csv.WriteString("phone,name\n0812345678,Invalid at the beginning\n")
	for i := 0; i < 10000; i++ {
		fmt.Fprintf(&csv, "155501%05d,Recipient\n", i)
	}
	for range 20 {
		csv.WriteString("+15550100000,Duplicate\n")
	}
	csv.WriteString("15550100000@g.us,Invalid at the end\n")
	file := blastCSVUpload(t, csv.String())
	preview, snapshot, err := ParseBlastCSV(file, "Hello {{name}}", 3, false, true)
	require.NoError(t, err)
	assert.Equal(t, 10022, preview.Total)
	assert.Equal(t, 10000, preview.Valid)
	assert.Equal(t, 22, preview.Invalid)
	assert.Equal(t, 9999*3, preview.EstimatedDurationSeconds)
	assert.Len(t, snapshot, 10000)
	require.Len(t, preview.Previews, 3)
	assert.Equal(t, 3, preview.Previews[0].Row)
	require.Len(t, preview.Errors, 20)
	assert.Equal(t, 2, preview.Errors[0].Row)
	assert.Equal(t, 10003, preview.Errors[1].Row)
}

func TestParseBlastCSVFileOnly(t *testing.T) {
	file := blastCSVUpload(t, "phone,name\n15550100000,\n+15550100000,Duplicate\n15550100001,Second recipient\n")
	preview, snapshot, err := ParseBlastCSV(file, "{{unterminated", 2, true, false)
	require.NoError(t, err)
	assert.Empty(t, snapshot)
	assert.Equal(t, []domainSend.BlastSample{}, preview.Previews)
	assert.Equal(t, []string{"phone", "name"}, preview.Variables)
	assert.Equal(t, 3, preview.Total)
	assert.Equal(t, 2, preview.Valid)
	assert.Equal(t, 1, preview.Invalid)
	assert.Equal(t, 2, preview.EstimatedDurationSeconds)
	require.Len(t, preview.Errors, 1)
	assert.Equal(t, 3, preview.Errors[0].Row)

	full, snapshot, err := ParseBlastCSV(file, "", 2, false, true)
	require.NoError(t, err)
	require.Len(t, full.Previews, 2)
	require.Len(t, snapshot, 2)
	assert.Empty(t, snapshot[0].Message)
}

func TestParseBlastCSVHeaderOnlyHasZeroDuration(t *testing.T) {
	file := blastCSVUpload(t, "phone,住所\n")
	preview, snapshot, err := ParseBlastCSV(file, "", 2, true, false)
	require.NoError(t, err)
	assert.Equal(t, []string{"phone", "住所"}, preview.Variables)
	assert.Zero(t, preview.Total)
	assert.Zero(t, preview.EstimatedDurationSeconds)
	assert.Empty(t, snapshot)
}

func TestParseBlastCSVRejectsHeaderStructureAndTemplateErrors(t *testing.T) {
	for _, test := range []struct {
		name string
		csv  string
		msg  string
	}{
		{name: "empty"},
		{name: "missing phone", csv: "name\nJane\n"},
		{name: "wrong delimiter", csv: "phone;name\n15550100000;Jane\n"},
		{name: "duplicate header", csv: "phone,name, name \n15550100000,Jane,Doe\n"},
		{name: "empty header", csv: "phone, \n15550100000,Jane\n"},
		{name: "malformed quote", csv: "phone,name\n15550100000,\"Jane\n"},
		{name: "short row", csv: "phone,name\n15550100000\n"},
		{name: "long row", csv: "phone,name\n15550100000,Jane,Doe\n"},
		{name: "invalid UTF8 in header", csv: "phone,\xff\n15550100000,Jane\n"},
		{name: "invalid UTF8 in row", csv: "phone,name\n15550100000,\xff\n"},
		{name: "invalid UTF8 in template", csv: "phone\n15550100000\n", msg: "\xff"},
		{name: "unused column", csv: "phone\n15550100000\n", msg: "{{name}}"},
		{name: "unclosed tag", csv: "phone\n15550100000\n", msg: "{{phone"},
		{name: "unopened tag", csv: "phone\n15550100000\n", msg: "phone}}"},
		{name: "empty tag", csv: "phone\n15550100000\n", msg: "{{ }}"},
		{name: "nested tag", csv: "phone\n15550100000\n", msg: "{{{phone}}}"},
	} {
		t.Run(test.name, func(t *testing.T) {
			file := blastCSVUpload(t, test.csv)
			_, _, err := ParseBlastCSV(file, test.msg, 2, false, false)
			require.ErrorAs(t, err, new(pkgError.ValidationError))
		})
	}
	_, _, err := ParseBlastCSV(nil, "", 2, true, false)
	require.ErrorAs(t, err, new(pkgError.ValidationError))
}

func TestParseBlastCSVBoundsUploadAndHeader(t *testing.T) {
	var headers strings.Builder
	headers.WriteString("phone")
	for i := range 256 {
		fmt.Fprintf(&headers, ",column_%d", i)
	}
	_, _, err := ParseBlastCSV(blastCSVUpload(t, headers.String()), "", 2, true, false)
	require.ErrorContains(t, err, "at most 256 columns")

	file := blastCSVUpload(t, "phone\n")
	file.Size = maxBlastCSVBytes + 1
	_, _, err = ParseBlastCSV(file, "", 2, true, false)
	require.ErrorContains(t, err, "exceeds 10 MiB")
}

func TestParseBlastCSVBoundsEncodedRecords(t *testing.T) {
	const limit = 256 << 10
	const header = "\xef\xbb\xbfphone,name\r\n"
	const prefix = "15550100000,\""
	const suffix = "\"\r\n"
	const lineBreak = "\r\n"
	firstLine := strings.Repeat("a", limit/2)
	secondLine := strings.Repeat("b", limit-len(prefix)-len(firstLine)-len(lineBreak)-len(suffix))
	exactRecord := prefix + firstLine + lineBreak + secondLine + suffix
	require.Len(t, exactRecord, limit)

	t.Run("exact multiline limit with buffered rows", func(t *testing.T) {
		file := blastCSVUpload(t, header+"15550100001,Prior\r\n"+exactRecord+"15550100002,Next\r\n")
		preview, snapshot, err := ParseBlastCSV(file, "{{phone}}", 2, false, true)
		require.NoError(t, err)
		assert.Equal(t, 3, preview.Valid)
		require.Len(t, snapshot, 3)
		assert.Equal(t, 3, snapshot[1].Row)
		assert.Equal(t, 5, snapshot[2].Row)
	})
	t.Run("blank lines outside a record do not count toward its limit", func(t *testing.T) {
		file := blastCSVUpload(t, header+"\n\r\n"+exactRecord+"\n15550100001,\"a\n\nb\"\n")
		preview, rows, err := ParseBlastCSV(file, "{{phone}}", 2, false, true)
		require.NoError(t, err)
		require.Equal(t, 2, preview.Valid)
		require.Len(t, rows, 2)
		require.Equal(t, 4, rows[0].Row)
		require.Equal(t, 7, rows[1].Row)
	})
	t.Run("preserve physical line numbers on malformed input", func(t *testing.T) {
		file := blastCSVUpload(t, header+"\n\r\n15550100000,\"unfinished\n")
		_, _, err := ParseBlastCSV(file, "", 2, true, false)
		require.ErrorContains(t, err, "invalid CSV structure at row 4")
	})
	t.Run("exact limit at EOF without newline", func(t *testing.T) {
		file := blastCSVUpload(t, header+prefix+firstLine+lineBreak+secondLine+"bb\"")
		preview, _, err := ParseBlastCSV(file, "", 2, true, false)
		require.NoError(t, err)
		assert.Equal(t, 1, preview.Valid)
	})
	t.Run("BOM excluded from exact header limit", func(t *testing.T) {
		const phoneHeader = "phone,"
		file := blastCSVUpload(t, "\xef\xbb\xbf"+phoneHeader+strings.Repeat("a", limit-len(phoneHeader)-1)+"\n15550100000,abc\n")
		preview, _, err := ParseBlastCSV(file, "", 2, true, false)
		require.NoError(t, err)
		assert.Equal(t, 1, preview.Valid)
	})

	for _, test := range []struct {
		name string
		csv  string
	}{
		{name: "over limit multiline", csv: header + prefix + firstLine + lineBreak + secondLine + "b" + suffix},
		{name: "over limit including a quoted blank line", csv: header + "\n" + prefix + firstLine + lineBreak + "\n" + secondLine + suffix},
		{name: "over limit wide row", csv: header + "15550100000" + strings.Repeat(",", limit) + "\n"},
		{name: "over limit header", csv: "phone," + strings.Repeat("a", limit) + "\n15550100000,abc\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, _, err := ParseBlastCSV(blastCSVUpload(t, test.csv), "", 2, true, false)
			require.ErrorAs(t, err, new(pkgError.ValidationError))
			require.ErrorContains(t, err, "record exceeds 256 KiB")
		})
	}
}

func TestParseBlastCSVBoundsRecordCount(t *testing.T) {
	var csv strings.Builder
	csv.WriteString("phone\n")
	for i := range 100_000 {
		fmt.Fprintf(&csv, "155501%05d\n", i)
	}
	file := blastCSVUpload(t, csv.String())
	preview, _, err := ParseBlastCSV(file, "", 2, true, false)
	require.NoError(t, err)
	assert.Equal(t, 100_000, preview.Total)
	assert.Equal(t, 100_000, preview.Valid)

	csv.WriteString("invalid\n")
	file = blastCSVUpload(t, csv.String())
	_, snapshot, err := ParseBlastCSV(file, "{{phone}}", 2, false, true)
	require.ErrorAs(t, err, new(pkgError.ValidationError))
	require.ErrorContains(t, err, "at most 100,000 recipient rows")
	assert.Empty(t, snapshot)
}

func TestParseBlastCSVRejectsNonPrivatePhones(t *testing.T) {
	file := blastCSVUpload(t, "phone,name\n,Empty\n+,Empty\n08123,Local\n+08123,Local\n+1555010000012345,Too long\n+1555-0100000,Hyphen\n+1555 0100000,Space\n+١٥٥٥٠١٠٠٠٠٠,Unicode digits\n15550100000@s.whatsapp.net,User JID\n1234@g.us,Group\n1234@lid,LID\n ++15550100000,Double prefix\n +155501000001234 ,Longest valid\n")
	preview, _, err := ParseBlastCSV(file, "", 2, false, false)
	require.NoError(t, err)
	assert.Equal(t, 13, preview.Total)
	assert.Equal(t, 1, preview.Valid)
	assert.Equal(t, 12, preview.Invalid)
	require.Len(t, preview.Previews, 1)
	assert.Equal(t, "155501000001234", preview.Previews[0].Phone)
}

func TestParseBlastCSVRejectsCountryCodesAlone(t *testing.T) {
	file := blastCSVUpload(t, "phone\n1\n +62 \n+852\n+6831234\n")
	for _, headersOnly := range []bool{true, false} {
		preview, rows, err := ParseBlastCSV(file, "{{phone}}", 2, headersOnly, !headersOnly)
		require.NoError(t, err)
		require.Equal(t, 3, preview.Invalid)
		require.Equal(t, 1, preview.Valid)
		if !headersOnly {
			require.Len(t, rows, 1)
			require.Equal(t, "6831234", rows[0].Phone)
		}
	}
}

func TestParseBlastCSVBoundsTemplateExpansion(t *testing.T) {
	template := strings.Repeat("{{name}}", 2000)
	file := blastCSVUpload(t, "phone,name\n15550100000,"+strings.Repeat("a", 40)+"\n15550100001,ok\n")
	preview, snapshot, err := ParseBlastCSV(file, template, 2, false, true)
	require.NoError(t, err)
	assert.Equal(t, 1, preview.Invalid)
	require.Len(t, preview.Errors, 1)
	assert.Equal(t, 2, preview.Errors[0].Row)
	require.Len(t, snapshot, 1)
	assert.Equal(t, strings.Repeat("ok", 2000), snapshot[0].Message)
}

func TestParseBlastCSVBoundsAggregateInBothModes(t *testing.T) {
	var csv strings.Builder
	csv.WriteString("phone\n")
	for i := 0; i < 10000; i++ {
		fmt.Fprintf(&csv, "155501%05d\n", i)
	}
	file := blastCSVUpload(t, csv.String())
	for _, collect := range []bool{false, true} {
		_, snapshot, err := ParseBlastCSV(file, strings.Repeat("a", 4096), 2, false, collect)
		require.ErrorAs(t, err, new(pkgError.ValidationError))
		require.ErrorContains(t, err, "exceed 32 MiB in total")
		assert.Empty(t, snapshot)
	}
}

func TestBlastRejectsInvalidDatabaseText(t *testing.T) {
	for _, bad := range []string{"\x00", "\xff"} {
		file := blastCSVUpload(t, "phone,name\n15550100000,Alex\n")
		_, err := ValidateBlast(t.Context(), domainSend.BlastRequest{Name: "test" + bad, MessageType: "text", CSV: file, Template: "hello"}, time.Now(), false)
		require.Error(t, err)
		for _, collect := range []bool{false, true} {
			_, _, err = ParseBlastCSV(file, "hello"+bad, 2, false, collect)
			require.Error(t, err)
			_, _, err = ParseBlastCSV(blastCSVUpload(t, "phone,name\n15550100000,A"+bad+"lex\n"), "{{name}}", 2, false, collect)
			require.Error(t, err)
		}
	}
}
