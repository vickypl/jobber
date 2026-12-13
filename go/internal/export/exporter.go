package export

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"encoding/xml"
	"fmt"
	"strconv"
	"strings"
	"time"

	"jobber/internal/store"
)

// SanitizeCell escapes leading spreadsheet formula characters (=, +, -, @, \t, \r)
// as mandated by Section 12 ("Escape spreadsheet formula characters in exports").
func SanitizeCell(val string) string {
	if val == "" {
		return ""
	}
	switch val[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + val
	default:
		return val
	}
}

var exportHeaders = []string{
	"Application ID", "Status", "Company", "Job Title", "Location",
	"Match Score", "ATS Type", "Posting URL", "Apply URL",
	"Created At (UTC)", "Applied At (UTC)",
}

func toRows(apps []store.Application) [][]string {
	rows := make([][]string, 0, len(apps)+1)
	rows = append(rows, exportHeaders)
	for _, a := range apps {
		appliedStr := ""
		if a.AppliedAt != nil {
			appliedStr = a.AppliedAt.UTC().Format(time.RFC3339)
		}
		rows = append(rows, []string{
			strconv.FormatInt(a.ID, 10),
			SanitizeCell(a.Status),
			SanitizeCell(a.CompanyName),
			SanitizeCell(a.JobTitle),
			SanitizeCell(a.Location),
			strconv.Itoa(a.MatchScore),
			SanitizeCell(a.ATSType),
			SanitizeCell(a.PostingURL),
			SanitizeCell(a.ApplyURL),
			a.CreatedAt.UTC().Format(time.RFC3339),
			appliedStr,
		})
	}
	return rows
}

// ToCSV exports applications as a UTF-8 CSV byte slice with formula-injection protection.
func ToCSV(apps []store.Application) ([]byte, error) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	if err := w.WriteAll(toRows(apps)); err != nil {
		return nil, err
	}
	w.Flush()
	return buf.Bytes(), w.Error()
}

// ToXLSX builds a valid OpenXML SpreadsheetML (.xlsx) ZIP archive natively in Go stdlib
// with formula-injection protection on every string cell.
func ToXLSX(apps []store.Application) ([]byte, error) {
	rows := toRows(apps)
	var sheetBuf bytes.Buffer
	sheetBuf.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	sheetBuf.WriteString(`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>`)
	for rIdx, row := range rows {
		sheetBuf.WriteString(fmt.Sprintf(`<row r="%d">`, rIdx+1))
		for cIdx, cell := range row {
			colRef := columnName(cIdx) + strconv.Itoa(rIdx+1)
			var esc bytes.Buffer
			_ = xml.EscapeText(&esc, []byte(cell))
			sheetBuf.WriteString(fmt.Sprintf(`<c r="%s" t="inlineStr"><is><t xml:space="preserve">%s</t></is></c>`, colRef, esc.String()))
		}
		sheetBuf.WriteString(`</row>`)
	}
	sheetBuf.WriteString(`</sheetData></worksheet>`)

	files := map[string]string{
		"[Content_Types].xml": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
  <Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>
  <Default Extension="xml" ContentType="application/xml"/>
  <Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>
  <Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>
</Types>`,
		"_rels/.rels": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>
</Relationships>`,
		"xl/workbook.xml": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
  <sheets><sheet name="Applications" sheetId="1" r:id="rId1"/></sheets>
</workbook>`,
		"xl/_rels/workbook.xml.rels": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/>
</Relationships>`,
		"xl/worksheets/sheet1.xml": sheetBuf.String(),
	}

	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	for name, content := range files {
		f, err := zw.Create(name)
		if err != nil {
			return nil, err
		}
		if _, err := ioCopyString(f, strings.TrimSpace(content)); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func ioCopyString(w interface{ Write([]byte) (int, error) }, s string) (int, error) {
	return w.Write([]byte(s))
}

func columnName(idx int) string {
	name := ""
	for idx >= 0 {
		name = string(rune('A'+(idx%26))) + name
		idx = idx/26 - 1
	}
	return name
}
