package materials

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"unicode/utf8"
)

const (
	MaxFileBytes     = 20 << 20
	MaxTotalBytes    = 50 << 20
	MaxRequestBytes  = MaxTotalBytes + (1 << 20)
	MaxFiles         = 5
	MaxPages         = 100
	maxDocumentBytes = 64 << 20
)

var ErrUnsupported = errors.New("unsupported file format")
var ErrTooLarge = errors.New("file too large")

// Parse extracts readable text only; it never renders or executes document content.
func Parse(filename string, data []byte) (string, error) {
	if len(data) > MaxFileBytes {
		return "", fmt.Errorf("%w: 单文件最多20 MiB", ErrTooLarge)
	}
	var text string
	switch strings.ToLower(path.Ext(filename)) {
	case ".txt", ".md":
		data = bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
		if !utf8.Valid(data) || bytes.ContainsRune(data, 0) {
			return "", errors.New("TXT编码无法读取，请保存为UTF-8编码后重新上传")
		}
		text = string(data)
	case ".docx":
		var err error
		text, err = parseDOCX(data)
		if err != nil {
			return "", err
		}
	default:
		return "", fmt.Errorf("%w: 此格式需要通过附件处理服务读取", ErrUnsupported)
	}
	if strings.TrimSpace(text) == "" {
		return "", errors.New("文件没有可提取的正文文字，请检查文件内容")
	}
	return text, nil
}

func readEntry(file *zip.File, limit int64) ([]byte, error) {
	if file.UncompressedSize64 > uint64(limit) {
		return nil, fmt.Errorf("%w: DOCX解压后的正文或结构信息过大", ErrTooLarge)
	}
	reader, err := file.Open()
	if err != nil {
		return nil, errors.New("DOCX无法打开，请确认文件未加密且未损坏")
	}
	defer reader.Close()
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, errors.New("DOCX内容读取失败，文件可能损坏")
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%w: DOCX解压后的内容过大", ErrTooLarge)
	}
	return data, nil
}

func parseDOCX(data []byte) (string, error) {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", errors.New("不是有效的DOCX文档；请勿直接改后缀，并确认文件未加密或损坏")
	}
	if len(reader.File) > 1024 {
		return "", fmt.Errorf("%w: DOCX包含过多内部文件", ErrTooLarge)
	}
	files := map[string]*zip.File{}
	for _, file := range reader.File {
		if _, exists := files[file.Name]; exists {
			return "", errors.New("DOCX包含重复的内部文件")
		}
		files[file.Name] = file
	}
	if files["[Content_Types].xml"] == nil || files["_rels/.rels"] == nil {
		return "", errors.New("DOCX缺少必要的文档结构")
	}
	relations, err := readEntry(files["_rels/.rels"], 128<<10)
	if err != nil {
		return "", err
	}
	var relationships struct {
		Items []struct {
			Type   string `xml:"Type,attr"`
			Target string `xml:"Target,attr"`
			Mode   string `xml:"TargetMode,attr"`
		} `xml:"Relationship"`
	}
	if err := xml.Unmarshal(relations, &relationships); err != nil {
		return "", errors.New("DOCX文档关系信息损坏")
	}
	mainPart := ""
	for _, item := range relationships.Items {
		if item.Type != "http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" && item.Type != "http://purl.oclc.org/ooxml/officeDocument/relationships/officeDocument" {
			continue
		}
		if mainPart != "" || item.Mode == "External" {
			return "", errors.New("DOCX主文档关系无效")
		}
		mainPart = path.Clean(strings.TrimPrefix(item.Target, "/"))
		if mainPart == ".." || strings.HasPrefix(mainPart, "../") || strings.Contains(mainPart, "\\") {
			return "", errors.New("DOCX主文档路径无效")
		}
	}
	if mainPart == "" || files[mainPart] == nil {
		return "", errors.New("DOCX缺少正文文档")
	}
	content, err := readEntry(files[mainPart], maxDocumentBytes)
	if err != nil {
		return "", err
	}
	return extractBody(content)
}

func isWord(name xml.Name) bool {
	return name.Space == "http://schemas.openxmlformats.org/wordprocessingml/2006/main" || name.Space == "http://purl.oclc.org/ooxml/wordprocessingml/main"
}

func extractBody(content []byte) (string, error) {
	decoder := xml.NewDecoder(bytes.NewReader(content))
	var blocks, rows, cells, cellParagraphs []string
	var paragraph strings.Builder
	inBody, inParagraph, inCell, inText := false, false, false, false
	seenBody := false
	tableDepth, skipDepth := 0, 0
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", errors.New("DOCX正文XML损坏，无法读取")
		}
		if skipDepth > 0 {
			switch token.(type) {
			case xml.StartElement:
				skipDepth++
			case xml.EndElement:
				skipDepth--
			}
			continue
		}
		switch value := token.(type) {
		case xml.StartElement:
			if !isWord(value.Name) {
				continue
			}
			if value.Name.Local == "body" {
				inBody = true
				seenBody = true
				continue
			}
			if !inBody {
				continue
			}
			switch value.Name.Local {
			case "drawing", "pict", "object", "del", "moveFrom":
				skipDepth = 1
			case "altChunk":
				return "", errors.New("DOCX含外部嵌入内容，请先在Word中另存为普通DOCX")
			case "tbl":
				tableDepth++
				if tableDepth > 1 {
					return "", errors.New("暂不支持嵌套表格，请简化表格或粘贴文字")
				}
				rows = nil
			case "tr":
				cells = nil
			case "tc":
				inCell = true
				cellParagraphs = nil
			case "p":
				inParagraph = true
				paragraph.Reset()
			case "t":
				inText = inParagraph
			case "tab":
				if inParagraph {
					paragraph.WriteByte('\t')
				}
			case "br", "cr":
				if inParagraph {
					paragraph.WriteByte('\n')
				}
			}
		case xml.CharData:
			if inBody && inParagraph && inText {
				paragraph.Write([]byte(value))
			}
		case xml.EndElement:
			if !isWord(value.Name) {
				continue
			}
			if !inBody {
				continue
			}
			switch value.Name.Local {
			case "t":
				inText = false
			case "p":
				text := strings.TrimSpace(paragraph.String())
				if text != "" {
					if inCell {
						cellParagraphs = append(cellParagraphs, text)
					} else {
						blocks = append(blocks, text)
					}
				}
				inParagraph = false
			case "tc":
				cells = append(cells, strings.Join(cellParagraphs, "\n"))
				inCell = false
			case "tr":
				row := strings.Join(cells, "\t")
				if strings.TrimSpace(row) != "" {
					rows = append(rows, row)
				}
			case "tbl":
				if tableDepth > 0 {
					tableDepth--
					if len(rows) > 0 {
						blocks = append(blocks, strings.Join(rows, "\n"))
					}
				}
			case "body":
				inBody = false
			}
		}
	}
	if !seenBody {
		return "", errors.New("DOCX没有有效的正文结构")
	}
	return strings.Join(blocks, "\n\n"), nil
}
