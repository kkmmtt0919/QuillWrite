package materials

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"unicode/utf16"

	"github.com/extrame/ole2"
	"github.com/xuri/excelize/v2"
)

var errXLS = errors.New("XLS 文件结构损坏或版本不受支持")

func u16(b []byte) uint16  { return binary.LittleEndian.Uint16(b) }
func u32(b []byte) uint32  { return binary.LittleEndian.Uint32(b) }
func f64(b []byte) float64 { return math.Float64frombits(binary.LittleEndian.Uint64(b)) }

type biffRecord struct {
	id   uint16
	data []byte
}

func records(data []byte, offset int) ([]biffRecord, error) {
	var result []biffRecord
	for offset+4 <= len(data) {
		id, n := u16(data[offset:]), int(u16(data[offset+2:]))
		offset += 4
		if n > len(data)-offset {
			return nil, errXLS
		}
		result = append(result, biffRecord{id, data[offset : offset+n]})
		offset += n
		if id == 0x0a {
			return result, nil
		}
	}
	return nil, errXLS
}

// BIFF8 shared strings can cross CONTINUE records, including a change of encoding.
type biffStrings struct {
	chunks    [][]byte
	part, pos int
}

func (s *biffStrings) byte() (byte, error) {
	for s.part < len(s.chunks) && s.pos == len(s.chunks[s.part]) {
		s.part++
		s.pos = 0
	}
	if s.part >= len(s.chunks) {
		return 0, io.ErrUnexpectedEOF
	}
	b := s.chunks[s.part][s.pos]
	s.pos++
	return b, nil
}
func (s *biffStrings) number(n int) (uint32, error) {
	var v uint32
	for i := 0; i < n; i++ {
		b, e := s.byte()
		if e != nil {
			return 0, e
		}
		v |= uint32(b) << (8 * i)
	}
	return v, nil
}
func (s *biffStrings) str(short bool) (string, error) {
	n := 2
	if short {
		n = 1
	}
	size, e := s.number(n)
	if e != nil {
		return "", e
	}
	flags, e := s.byte()
	if e != nil {
		return "", e
	}
	var runs, ext uint32
	if flags&8 != 0 {
		runs, e = s.number(2)
		if e != nil {
			return "", e
		}
	}
	if flags&4 != 0 {
		ext, e = s.number(4)
		if e != nil {
			return "", e
		}
	}
	if ext > 64<<20 {
		return "", errXLS
	}
	chars := make([]uint16, 0, size)
	wide := flags&1 != 0
	for i := uint32(0); i < size; i++ {
		if s.part >= len(s.chunks) {
			return "", io.ErrUnexpectedEOF
		}
		if s.pos == len(s.chunks[s.part]) {
			s.part++
			s.pos = 0
			if s.part >= len(s.chunks) || len(s.chunks[s.part]) == 0 {
				return "", io.ErrUnexpectedEOF
			}
			wide = s.chunks[s.part][0]&1 != 0
			s.pos = 1
		}
		width := 1
		if wide {
			width = 2
		}
		v, e := s.number(width)
		if e != nil {
			return "", e
		}
		chars = append(chars, uint16(v))
	}
	for i := uint32(0); i < runs*4+ext; i++ {
		if _, e = s.byte(); e != nil {
			return "", e
		}
	}
	return string(utf16.Decode(chars)), nil
}
func oneString(b []byte, short bool) (string, error) {
	s := biffStrings{chunks: [][]byte{b}}
	return s.str(short)
}
func rkValue(v uint32) float64 {
	var n float64
	if v&2 != 0 {
		n = float64(int32(v) >> 2)
	} else {
		n = math.Float64frombits(uint64(v&0xfffffffc) << 32)
	}
	if v&1 != 0 {
		n /= 100
	}
	return n
}
func parseXLS(data []byte) (string, error) {
	o, e := ole2.Open(bytes.NewReader(data), "utf-8")
	if e != nil {
		return "", errXLS
	}
	dirs, e := o.ListDir()
	if e != nil {
		return "", errXLS
	}
	var book, root *ole2.File
	for _, d := range dirs {
		switch d.Name() {
		case "Workbook", "Book":
			book = d
		case "Root Entry":
			root = d
		}
	}
	if book == nil || root == nil || book.Size > 64<<20 {
		return "", errXLS
	}
	raw, e := io.ReadAll(io.LimitReader(o.OpenFile(book, root), 64<<20+1))
	if e != nil || len(raw) > 64<<20 {
		return "", errXLS
	}
	global, e := records(raw, 0)
	if e != nil {
		return "", e
	}
	if len(global) == 0 || global[0].id != 0x809 || len(global[0].data) < 2 || u16(global[0].data) != 0x600 {
		return "", errXLS
	}
	type sheetInfo struct {
		name   string
		offset int
		hidden bool
		kind   byte
	}
	var sheets []sheetInfo
	var stringsTable []string
	var formats []uint16
	custom := map[uint16]string{}
	date1904 := false
	for i := 0; i < len(global); i++ {
		rec := global[i]
		b := rec.data
		switch rec.id {
		case 0x2f:
			return "", errors.New("XLS 已加密，请解除密码后上传")
		case 0x85:
			if len(b) < 8 {
				return "", errXLS
			}
			name, e := oneString(b[6:], true)
			if e != nil {
				return "", errXLS
			}
			sheets = append(sheets, sheetInfo{name, int(u32(b)), b[4] != 0, b[5]})
		case 0xe0:
			if len(b) < 4 {
				return "", errXLS
			}
			formats = append(formats, u16(b[2:]))
		case 0x41e:
			if len(b) < 5 {
				return "", errXLS
			}
			value, e := oneString(b[2:], false)
			if e != nil {
				return "", errXLS
			}
			custom[u16(b)] = value
		case 0x22:
			if len(b) >= 2 {
				date1904 = u16(b) != 0
			}
		case 0xfc:
			if len(b) < 8 {
				return "", errXLS
			}
			count := u32(b[4:])
			if count > 2_000_000 {
				return "", errXLS
			}
			chunks := [][]byte{b[8:]}
			for i+1 < len(global) && global[i+1].id == 0x3c {
				i++
				chunks = append(chunks, global[i].data)
			}
			s := biffStrings{chunks: chunks}
			for j := uint32(0); j < count; j++ {
				v, e := s.str(false)
				if e != nil {
					return "", errXLS
				}
				stringsTable = append(stringsTable, v)
			}
		}
	}
	formatter := excelize.NewFile()
	defer formatter.Close()
	formatter.SetWorkbookProps(&excelize.WorkbookPropsOptions{Date1904: &date1904})
	styles := map[uint16]int{}
	formatNumber := func(v float64, xf uint16) string {
		if int(xf) >= len(formats) || math.IsNaN(v) || math.IsInf(v, 0) {
			return "结果不可用"
		}
		id := formats[xf]
		style, ok := styles[id]
		if !ok {
			spec := &excelize.Style{NumFmt: int(id)}
			if code, found := custom[id]; found {
				spec.CustomNumFmt = &code
			}
			style, _ = formatter.NewStyle(spec)
			styles[id] = style
		}
		formatter.SetCellFloat("Sheet1", "A1", v, -1, 64)
		formatter.SetCellStyle("Sheet1", "A1", "A1", style)
		s, e := formatter.GetCellValue("Sheet1", "A1")
		if e != nil {
			return strconv.FormatFloat(v, 'f', -1, 64)
		}
		return s
	}
	var sections []string
	for _, sheet := range sheets {
		if sheet.hidden {
			sections = append(sections, "已跳过隐藏工作表："+sheet.name)
			continue
		}
		if sheet.kind != 0 {
			continue
		}
		recs, e := records(raw, sheet.offset)
		if e != nil {
			return "", errXLS
		}
		rows := map[int][]sheetCell{}
		var merges []string
		add := func(row, col int, v string) {
			if v != "" {
				rows[row+1] = append(rows[row+1], sheetCell{col + 1, v})
			}
		}
		for i := 0; i < len(recs); i++ {
			r := recs[i]
			b := r.data
			switch r.id {
			case 0x203, 0x27e, 0xfd, 0x204, 0x205, 0x6:
				if len(b) < 6 {
					return "", errXLS
				}
				row, col, xf := int(u16(b)), int(u16(b[2:])), u16(b[4:])
				var value string
				switch r.id {
				case 0x203:
					if len(b) < 14 {
						return "", errXLS
					}
					value = formatNumber(f64(b[6:]), xf)
				case 0x27e:
					if len(b) < 10 {
						return "", errXLS
					}
					value = formatNumber(rkValue(u32(b[6:])), xf)
				case 0xfd:
					if len(b) < 10 || int(u32(b[6:])) >= len(stringsTable) {
						return "", errXLS
					}
					value = stringsTable[u32(b[6:])]
				case 0x204:
					value, e = oneString(b[6:], false)
					if e != nil {
						return "", errXLS
					}
				case 0x205:
					if len(b) < 8 {
						return "", errXLS
					}
					if b[7] == 0 {
						value = strconv.FormatBool(b[6] != 0)
					} else {
						value = "单元格错误"
					}
				case 0x6:
					if len(b) < 14 {
						return "", errXLS
					}
					if b[12] == 0xff && b[13] == 0xff {
						switch b[6] {
						case 0:
							if i+1 < len(recs) && recs[i+1].id == 0x207 {
								i++
								value, e = oneString(recs[i].data, false)
								if e != nil {
									return "", errXLS
								}
							} else {
								value = "结果不可用"
							}
						case 1:
							value = strconv.FormatBool(b[8] != 0)
						case 2:
							value = "单元格错误"
						default:
							value = "结果不可用"
						}
					} else {
						value = formatNumber(f64(b[6:]), xf)
					}
				}
				add(row, col, value)
			case 0xbd:
				if len(b) < 12 || (len(b)-6)%6 != 0 {
					return "", errXLS
				}
				row, col := int(u16(b)), int(u16(b[2:]))
				for p := 4; p+6 <= len(b)-2; p += 6 {
					add(row, col, formatNumber(rkValue(u32(b[p+2:])), u16(b[p:])))
					col++
				}
			case 0xe5:
				if len(b) < 2 {
					return "", errXLS
				}
				for p := 2; p+8 <= len(b); p += 8 {
					a, _ := excelize.CoordinatesToCellName(int(u16(b[p+4:]))+1, int(u16(b[p:]))+1)
					z, _ := excelize.CoordinatesToCellName(int(u16(b[p+6:]))+1, int(u16(b[p+2:]))+1)
					merges = append(merges, fmt.Sprintf("%s:%s", a, z))
				}
			}
		}
		if text := renderSheet(sheet.name, orderedRows(rows), merges); text != "" {
			sections = append(sections, text)
		}
	}
	return finishSheets(sections)
}
