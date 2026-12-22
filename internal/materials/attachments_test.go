package materials

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRejectUnsafeContainers(t *testing.T) {
	var archive bytes.Buffer
	zw := zip.NewWriter(&archive)
	part, err := zw.CreateRaw(&zip.FileHeader{Name: "word/document.xml", Method: zip.Store, CompressedSize64: 1, UncompressedSize64: 129 << 20})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write([]byte("x"))
	if err = zw.Close(); err != nil {
		t.Fatal(err)
	}
	largeImage := append([]byte(nil), fixture(t, "notes.png")...)
	binary.BigEndian.PutUint32(largeImage[16:20], 10000)
	binary.BigEndian.PutUint32(largeImage[20:24], 10000)
	binary.BigEndian.PutUint32(largeImage[29:33], crc32.ChecksumIEEE(largeImage[12:29]))
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"bad.docx", archive.Bytes()}, {"large.png", largeImage}, {"broken.png", fixture(t, "notes.png")[:40]},
		{"fake.pdf", []byte("not a PDF")}, {"fake.xls", []byte("not an OLE file")}, {"bad.txt", []byte{0xff, 0xfe, 0x00}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, e := Route(tc.name, tc.data); e == nil {
				t.Fatal("unsafe input accepted")
			}
		})
	}
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, e := os.ReadFile(filepath.Join("..", "..", "tests", "fixtures", "attachments", name))
	if e != nil {
		t.Fatal(e)
	}
	return b
}

func TestRealAttachmentRoutes(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cloud bool
	}{
		{"notes.txt", false}, {"notes.md", false}, {"report.docx", false}, {"mixed.docx", true},
		{"report.doc", true}, {"plan.ppt", true}, {"plan.pptx", true}, {"text.pdf", true}, {"scan.pdf", true},
		{"notes.png", true}, {"notes.jpg", true}, {"notes.webp", true}, {"no-text.png", true},
		{"sales.xls", false}, {"sales.xlsx", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, cloud, e := Route(tc.name, fixture(t, tc.name))
			if e != nil || cloud != tc.cloud {
				t.Fatalf("cloud=%v err=%v", cloud, e)
			}
		})
	}
	for _, name := range []string{"report.doc", "plan.pptx", "sales.xls", "notes.png", "text.pdf"} {
		if _, _, e := Route(name, []byte("fake")); e == nil {
			t.Fatalf("accepted fake %s", name)
		}
	}
}

func TestEncryptedOfficeFiles(t *testing.T) {
	for _, name := range []string{"encrypted.docx", "encrypted.xlsx"} {
		t.Run(name, func(t *testing.T) {
			_, cloud, err := Route(name, fixture(t, name))
			if err == nil || cloud || !strings.Contains(err.Error(), "解除密码") {
				t.Fatalf("cloud=%v err=%v", cloud, err)
			}
		})
	}
}

func TestRealSpreadsheets(t *testing.T) {
	for _, name := range []string{"sales.xls", "sales.xlsx"} {
		t.Run(name, func(t *testing.T) {
			text, e := ParseSpreadsheet(name, fixture(t, name))
			if e != nil {
				t.Fatal(e)
			}
			for _, want := range []string{"工作表：华东", "工作表：华西", "12.5", "18.8", "00123", "25%", "2026-12-18", "-3", "结果不可用", "已跳过隐藏工作表：隐藏", "（空）", "K(单位（万元）)=2"} {
				if !strings.Contains(text, want) {
					t.Errorf("missing %q in %s", want, text)
				}
			}
			if strings.Contains(text, "99999") || strings.Contains(text, "秘密") {
				t.Errorf("hidden sheet leaked: %s", text)
			}
			east, west, ok := strings.Cut(text, "工作表：华西")
			if !ok || !strings.Contains(east, "12.5") || strings.Contains(east, "18.8") || !strings.Contains(west, "18.8") {
				t.Errorf("prices assigned to wrong sheets: %s", text)
			}
			if !strings.Contains(east, "=0") {
				t.Errorf("zero lost: %s", east)
			}
		})
	}
}

func TestRealLocalDocuments(t *testing.T) {
	for _, name := range []string{"notes.txt", "notes.md", "report.docx"} {
		text, err := Parse(name, fixture(t, name))
		if err != nil || strings.TrimSpace(text) == "" {
			t.Fatalf("%s: %v", name, err)
		}
		if name == "report.docx" {
			first, table, last := strings.Index(text, "WORD-FIRST"), strings.Index(text, "12.5"), strings.Index(text, "WORD-LAST")
			if first < 0 || table <= first || last <= table {
				t.Fatalf("paragraph/table order lost: %s", text)
			}
		}
	}
}
