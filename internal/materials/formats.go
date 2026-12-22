package materials

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"path"
	"strings"

	"github.com/extrame/ole2"
	_ "golang.org/x/image/webp"
)

// Route validates the container before selecting local extraction or OCR.
// A DOCX containing images is sent to OCR so its image text is not silently lost.
func Route(name string, data []byte) (format string, cloud bool, err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("文件结构损坏，无法读取")
		}
	}()
	if len(data) > MaxFileBytes {
		return "", false, fmt.Errorf("%w: 单文件最多 20 MiB", ErrTooLarge)
	}
	format = strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
	switch format {
	case "txt", "md":
		_, err = Parse(name, data)
		return format, false, err
	case "png", "jpg", "jpeg", "webp":
		cfg, actual, e := image.DecodeConfig(bytes.NewReader(data))
		if e != nil || !(actual == format || (format == "jpg" && actual == "jpeg")) {
			return format, false, errors.New("图片格式与扩展名不符或图片损坏")
		}
		if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > 25_000_000 {
			return format, false, errors.New("图片像素量过大，请缩小图片")
		}
		if _, _, e = image.Decode(bytes.NewReader(data)); e != nil {
			return format, false, errors.New("图片损坏，无法读取")
		}
		return format, true, nil
	case "docx", "pptx", "xlsx":
		z, e := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if e != nil {
			if bytes.HasPrefix(data, []byte{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1}) {
				if ole, err := ole2.Open(bytes.NewReader(data), "utf-8"); err == nil {
					if entries, err := ole.ListDir(); err == nil {
						for _, entry := range entries {
							if entry.Name() == "EncryptedPackage" || entry.Name() == "EncryptionInfo" {
								return format, false, errors.New("文件已加密，请先解除密码")
							}
						}
					}
				}
			}
			return format, false, errors.New("文件不是有效的 Office 文档，可能已加密或损坏")
		}
		if len(z.File) > 10000 {
			return format, false, fmt.Errorf("%w: 内部文件过多", ErrTooLarge)
		}
		parts := make(map[string]bool)
		var expanded uint64
		slides := 0
		for _, f := range z.File {
			if parts[f.Name] {
				return format, false, errors.New("文档含重复结构")
			}
			parts[f.Name] = true
			if f.UncompressedSize64 > 128<<20 || expanded > (128<<20)-f.UncompressedSize64 {
				return format, false, fmt.Errorf("%w: 解压后的文档过大", ErrTooLarge)
			}
			expanded += f.UncompressedSize64
			if strings.HasPrefix(f.Name, "ppt/slides/slide") && strings.HasSuffix(f.Name, ".xml") && !strings.Contains(strings.TrimPrefix(f.Name, "ppt/slides/"), "/") {
				slides++
			}
		}
		if !parts["[Content_Types].xml"] || !parts["_rels/.rels"] {
			return format, false, errors.New("Office 文档结构不完整")
		}
		switch format {
		case "docx":
			if !parts["word/document.xml"] {
				return format, false, errors.New("文件内容不是 DOCX")
			}
			for p := range parts {
				if strings.HasPrefix(p, "word/media/") {
					return format, true, nil
				}
			}
			_, e = Parse(name, data)
			if e != nil && strings.Contains(e.Error(), "没有可提取") {
				return format, true, nil
			}
			return format, false, e
		case "pptx":
			if !parts["ppt/presentation.xml"] || slides == 0 {
				return format, false, errors.New("文件内容不是有效的 PPTX")
			}
			count, e := PPTXPages(data)
			if e != nil {
				return format, false, e
			}
			if count > MaxPages {
				return format, false, errors.New("分页文档最多 100 页")
			}
			return format, true, nil
		default:
			if !parts["xl/workbook.xml"] {
				return format, false, errors.New("文件内容不是 XLSX")
			}
			return format, false, nil
		}
	case "pdf":
		if !bytes.HasPrefix(data, []byte("%PDF-")) || !bytes.Contains(data[max(0, len(data)-2048):], []byte("%%EOF")) {
			return format, false, errors.New("PDF 格式无效或文件损坏")
		}
		return format, true, nil
	case "doc", "ppt", "xls":
		if !bytes.HasPrefix(data, []byte{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1}) {
			return format, false, errors.New("文件内容与扩展名不符")
		}
		o, e := ole2.Open(bytes.NewReader(data), "utf-8")
		if e != nil {
			return format, false, errors.New("旧版 Office 文件损坏")
		}
		dirs, e := o.ListDir()
		if e != nil {
			return format, false, errors.New("旧版 Office 文件结构损坏")
		}
		wanted := map[string][]string{"doc": {"WordDocument"}, "ppt": {"PowerPoint Document"}, "xls": {"Workbook", "Book"}}
		found := false
		for _, d := range dirs {
			if d.Name() == "EncryptedPackage" || d.Name() == "EncryptionInfo" {
				return format, false, errors.New("文件已加密，请先解除密码")
			}
			for _, n := range wanted[format] {
				if d.Name() == n {
					found = true
				}
			}
		}
		if !found {
			return format, false, errors.New("文件内容与扩展名不符")
		}
		return format, format != "xls", nil
	default:
		return format, false, fmt.Errorf("%w: 支持 TXT、MD、DOC、DOCX、PDF、PPT、PPTX、XLS、XLSX、PNG、JPEG、WebP", ErrUnsupported)
	}
}

// PPTXPages counts the slides listed in the presentation's actual slide order.
func PPTXPages(data []byte) (int, error) {
	z, e := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if e != nil {
		return 0, errors.New("PPTX 结构损坏")
	}
	for _, f := range z.File {
		if f.Name != "ppt/presentation.xml" {
			continue
		}
		if f.UncompressedSize64 > 8<<20 {
			return 0, errors.New("PPTX 结构过大")
		}
		r, e := f.Open()
		if e != nil {
			return 0, e
		}
		defer r.Close()
		var p struct {
			IDs []struct{} `xml:"sldIdLst>sldId"`
		}
		if e = xml.NewDecoder(io.LimitReader(r, 8<<20)).Decode(&p); e != nil || len(p.IDs) == 0 {
			return 0, errors.New("PPTX 幻灯片目录无效")
		}
		return len(p.IDs), nil
	}
	return 0, errors.New("PPTX 缺少幻灯片目录")
}
