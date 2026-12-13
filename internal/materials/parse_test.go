package materials

import (
	"archive/zip"
	"bytes"
	"errors"
	"strings"
	"testing"
)

func makeDOCX(t *testing.T, body string, extras map[string]string) []byte {
	t.Helper()
	var data bytes.Buffer
	writer := zip.NewWriter(&data)
	parts := map[string]string{
		"[Content_Types].xml": `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`,
		"_rels/.rels":         `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`,
		"word/document.xml":   `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` + body + `</w:body></w:document>`,
	}
	for name, text := range extras {
		parts[name] = text
	}
	for name, text := range parts {
		part, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write([]byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func TestTXTAndDOCX(t *testing.T) {
	body := `<w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>标题</w:t></w:r></w:p><w:p><w:r><w:t>中文</w:t></w:r><w:r><w:t xml:space="preserve"> English </w:t><w:tab/><w:t>123</w:t><w:br/><w:t>换行。</w:t></w:r></w:p><w:tbl><w:tr><w:tc><w:p><w:r><w:t>项目</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>数量</w:t></w:r></w:p></w:tc></w:tr><w:tr><w:tc><w:p><w:r><w:t>反馈</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>20</w:t></w:r></w:p></w:tc></w:tr></w:tbl><w:p><w:r><w:t>结论。</w:t></w:r></w:p>`
	for _, tc := range []struct {
		name string
		data []byte
		want string
	}{
		{"a.TXT", []byte("\xef\xbb\xbf中文\r\n\r\n第二段。"), "中文\r\n\r\n第二段。"},
		{"a.DOCX", makeDOCX(t, body, nil), "标题\n\n中文 English \t123\n换行。\n\n项目\t数量\n反馈\t20\n\n结论。"},
		{"revision.docx", makeDOCX(t, `<w:p><w:del><w:r><w:delText>删除内容</w:delText></w:r></w:del><w:ins><w:r><w:t>保留内容</w:t></w:r></w:ins><w:r><w:drawing><w:p><w:r><w:t>图片内文字</w:t></w:r></w:p></w:drawing></w:r></w:p>`, nil), "保留内容"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Parse(tc.name, tc.data)
			if err != nil || got != tc.want {
				t.Fatalf("got=%q want=%q err=%v", got, tc.want, err)
			}
		})
	}
}

func TestDocumentFailures(t *testing.T) {
	for _, tc := range []struct {
		name     string
		data     []byte
		sentinel error
	}{
		{"a.doc", []byte("old Word"), ErrUnsupported},
		{"a.pdf", []byte("%PDF-1.4"), ErrUnsupported},
		{"a.docm", []byte("macro file"), ErrUnsupported},
		{"empty.txt", []byte(" \r\n"), nil},
		{"invalid.txt", []byte{0xff, 0xfe, 0, 1}, nil},
		{"fake.docx", []byte("not a docx"), nil},
		{"empty.docx", makeDOCX(t, `<w:p/>`, nil), nil},
		{"broken.docx", makeDOCX(t, `<w:p>`, nil), nil},
		{"pictures.docx", makeDOCX(t, `<w:p><w:r><w:drawing/></w:r></w:p>`, nil), nil},
		{"nested.docx", makeDOCX(t, `<w:tbl><w:tr><w:tc><w:tbl/></w:tc></w:tr></w:tbl>`, nil), nil},
		{"large.txt", bytes.Repeat([]byte{'a'}, MaxFileBytes+1), ErrTooLarge},
		{"expanded.docx", makeDOCX(t, `<w:p><w:r><w:t>`+strings.Repeat("a", maxDocumentBytes)+`</w:t></w:r></w:p>`, nil), ErrTooLarge},
		{"external.docx", makeDOCX(t, `<w:p/>`, map[string]string{"_rels/.rels": `<Relationships><Relationship Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="https://example.com/doc" TargetMode="External"/></Relationships>`}), nil},
		{"path.docx", makeDOCX(t, `<w:p/>`, map[string]string{"_rels/.rels": `<Relationships><Relationship Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="../document.xml"/></Relationships>`}), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse(tc.name, tc.data)
			if err == nil {
				t.Fatal("expected rejection")
			}
			if tc.sentinel != nil && !errors.Is(err, tc.sentinel) {
				t.Fatalf("error=%v", err)
			}
		})
	}
}

func TestStrictDOCXNamespace(t *testing.T) {
	file := makeDOCX(t, `<w:p><w:r><w:t>严格格式。</w:t></w:r></w:p>`, map[string]string{"word/document.xml": `<w:document xmlns:w="http://purl.oclc.org/ooxml/wordprocessingml/main"><w:body><w:p><w:r><w:t>严格格式。</w:t></w:r></w:p></w:body></w:document>`})
	got, err := Parse("strict.docx", file)
	if err != nil || got != "严格格式。" {
		t.Fatalf("got=%q err=%v", got, err)
	}
}
