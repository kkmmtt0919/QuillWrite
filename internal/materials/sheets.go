package materials

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"

	"github.com/xuri/excelize/v2"
)

type sheetCell struct {
	column int
	value  string
}
type sheetRow struct {
	number int
	cells  []sheetCell
}

// Each value carries its original column and the first nonempty row's heading.
func renderSheet(name string, rows []sheetRow, merges []string) string {
	if len(rows) == 0 {
		return ""
	}
	var out strings.Builder
	fmt.Fprintf(&out, "工作表：%s\n", name)
	for _, m := range merges {
		fmt.Fprintf(&out, "合并表头范围：%s\n", m)
	}
	headers := map[int]string{}
	for _, c := range rows[0].cells {
		if c.value != "" {
			headers[c.column] = c.value
		}
	}
	// Carry a merged heading to every column it covers.
	for _, area := range merges {
		a, z, ok := strings.Cut(area, ":")
		if !ok {
			continue
		}
		c1, r1, e1 := excelize.CellNameToCoordinates(a)
		c2, _, e2 := excelize.CellNameToCoordinates(z)
		if e1 != nil || e2 != nil || r1 != rows[0].number {
			continue
		}
		if label := headers[c1]; label != "" {
			for col := c1; col <= c2; col++ {
				headers[col] = label
			}
		}
	}
	for _, row := range rows {
		values := map[int]string{}
		for _, c := range row.cells {
			values[c.column] = c.value
		}
		columns := make([]int, 0, len(values)+len(headers))
		for col := range values {
			columns = append(columns, col)
		}
		for col := range headers {
			if _, ok := values[col]; !ok {
				columns = append(columns, col)
			}
		}
		sort.Ints(columns)
		fmt.Fprintf(&out, "%s / 第 %d 行", name, row.number)
		for _, col := range columns {
			axis, _ := excelize.ColumnNumberToName(col)
			label := headers[col]
			if label != "" && row.number != rows[0].number {
				fmt.Fprintf(&out, " / %s(%s)=%s", axis, label, displayValue(values[col]))
			} else {
				fmt.Fprintf(&out, " / %s=%s", axis, displayValue(values[col]))
			}
		}
		out.WriteByte('\n')
	}
	return strings.TrimSpace(out.String())
}
func displayValue(v string) string {
	if v == "" {
		return "（空）"
	}
	return v
}

func ParseSpreadsheet(name string, data []byte) (text string, err error) {
	defer func() {
		if recover() != nil {
			text = ""
			err = errors.New("表格结构损坏，无法读取")
		}
	}()
	if strings.EqualFold(path.Ext(name), ".xls") {
		return parseXLS(data)
	}
	return parseXLSX(data)
}

func parseXLSX(data []byte) (string, error) {
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", errors.New("XLSX 文件损坏或已加密")
	}
	parts := map[string]*zip.File{}
	for _, p := range z.File {
		parts[p.Name] = p
	}
	read := func(name string, v any) error {
		p := parts[name]
		if p == nil || p.UncompressedSize64 > 64<<20 {
			return errors.New("XLSX 结构缺失或过大")
		}
		r, e := p.Open()
		if e != nil {
			return e
		}
		defer r.Close()
		return xml.NewDecoder(io.LimitReader(r, 64<<20)).Decode(v)
	}
	var book struct {
		Sheets []struct {
			Name  string `xml:"name,attr"`
			State string `xml:"state,attr"`
			ID    string `xml:"id,attr"`
		} `xml:"sheets>sheet"`
	}
	var rels struct {
		Items []struct {
			ID     string `xml:"Id,attr"`
			Target string `xml:"Target,attr"`
		} `xml:"Relationship"`
	}
	if read("xl/workbook.xml", &book) != nil || read("xl/_rels/workbook.xml.rels", &rels) != nil {
		return "", errors.New("XLSX 工作簿结构损坏")
	}
	targets := map[string]string{}
	for _, rel := range rels.Items {
		target := path.Clean(path.Join("xl", rel.Target))
		if strings.HasPrefix(rel.Target, "/") {
			target = strings.TrimPrefix(path.Clean(rel.Target), "/")
		}
		targets[rel.ID] = target
	}
	f, err := excelize.OpenReader(bytes.NewReader(data), excelize.Options{UnzipSizeLimit: 128 << 20, UnzipXMLSizeLimit: 64 << 20})
	if err != nil {
		return "", errors.New("XLSX 文件无法读取，请检查密码和完整性")
	}
	defer f.Close()
	var sections []string
	cellCount := 0
	for _, sheet := range book.Sheets {
		if sheet.State == "hidden" || sheet.State == "veryHidden" {
			sections = append(sections, "已跳过隐藏工作表："+sheet.Name)
			continue
		}
		part := parts[targets[sheet.ID]]
		if part == nil || part.UncompressedSize64 > 64<<20 {
			return "", errors.New("工作表结构缺失或过大")
		}
		r, e := part.Open()
		if e != nil {
			return "", e
		}
		dec := xml.NewDecoder(io.LimitReader(r, 64<<20))
		rowMap := map[int][]sheetCell{}
		for {
			tok, e := dec.Token()
			if e == io.EOF {
				break
			}
			if e != nil {
				r.Close()
				return "", errors.New("工作表 XML 损坏")
			}
			start, ok := tok.(xml.StartElement)
			if !ok || start.Name.Local != "c" {
				continue
			}
			var cell struct {
				Ref     string  `xml:"r,attr"`
				Formula *string `xml:"f"`
				Value   *string `xml:"v"`
			}
			if dec.DecodeElement(&cell, &start) != nil {
				r.Close()
				return "", errors.New("单元格结构损坏")
			}
			cellCount++
			if cellCount > 2_000_000 {
				r.Close()
				return "", fmt.Errorf("%w: 表格单元格过多", ErrTooLarge)
			}
			col, row, e := excelize.CellNameToCoordinates(cell.Ref)
			if e != nil {
				r.Close()
				return "", errors.New("单元格位置无效")
			}
			value := ""
			if cell.Formula != nil && (cell.Value == nil || *cell.Value == "") {
				value = "结果不可用"
			} else {
				value, e = f.GetCellValue(sheet.Name, cell.Ref)
				if e != nil {
					r.Close()
					return "", errors.New("单元格值无法读取")
				}
			}
			if value != "" {
				rowMap[row] = append(rowMap[row], sheetCell{col, value})
			}
		}
		r.Close()
		rows := orderedRows(rowMap)
		if len(rows) == 0 {
			continue
		}
		merged, e := f.GetMergeCells(sheet.Name)
		if e != nil {
			return "", e
		}
		var ranges []string
		for _, m := range merged {
			ranges = append(ranges, m.GetStartAxis()+":"+m.GetEndAxis())
		}
		sections = append(sections, renderSheet(sheet.Name, rows, ranges))
	}
	return finishSheets(sections)
}
func orderedRows(m map[int][]sheetCell) []sheetRow {
	keys := make([]int, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	rows := make([]sheetRow, 0, len(keys))
	for _, k := range keys {
		sort.Slice(m[k], func(i, j int) bool { return m[k][i].column < m[k][j].column })
		rows = append(rows, sheetRow{k, m[k]})
	}
	return rows
}
func finishSheets(sections []string) (string, error) {
	for _, s := range sections {
		if strings.HasPrefix(s, "工作表：") {
			return strings.Join(sections, "\n\n"), nil
		}
	}
	return "", errors.New("没有可读取的可见工作表")
}
