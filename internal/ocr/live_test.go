package ocr

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Opt-in only. These synthetic fixtures are sent to DeepSeek and may incur
// page charges. No existing user documents are read.
func TestLiveSyntheticOCR(t *testing.T) {
	if os.Getenv("QUILLWRITE_LIVE_TEST") != "1" {
		t.Skip("live OCR requires explicit opt-in")
	}
	key := os.Getenv("DEEPSEEK_API_KEY")
	if key == "" {
		env, e := os.ReadFile("../../.env")
		if e != nil {
			t.Fatal("missing OCR configuration")
		}
		for _, line := range strings.Split(string(env), "\n") {
			k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
			if ok && k == "DEEPSEEK_API_KEY" {
				key = strings.Trim(strings.TrimSpace(v), "\"'")
			}
		}
	}
	if key == "" {
		t.Fatal("missing OCR key")
	}
	client := New(key)
	for _, tc := range []struct {
		name    string
		markers []string
		noText  bool
	}{
		{"report.doc", []string{"DOC-FIRST", "DOC-LAST"}, false},
		{"plan.ppt", []string{"PPT-FIRST", "PPT-LAST"}, false},
		{"plan.pptx", []string{"PPT-FIRST", "PPT-LAST"}, false},
		{"text.pdf", []string{"PDF-FIRST", "PDF-LAST"}, false},
		{"scan.pdf", []string{"SCAN-FIRST", "SCAN-LAST"}, false},
		{"notes.png", []string{"先试点再推广"}, false},
		{"notes.jpg", []string{"先试点再推广"}, false},
		{"notes.webp", []string{"先试点再推广"}, false},
		{"no-text.png", nil, true},
		{"mixed.docx", []string{"WORD-FIRST", "WORD-LAST", "先试点再推广"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, e := os.ReadFile(filepath.Join("../../tests/fixtures/attachments", tc.name))
			if e != nil {
				t.Fatal(e)
			}
			start := time.Now()
			text, pages, e := client.Recognize(context.Background(), tc.name, data)
			t.Logf("pages=%d elapsed_ms=%d", pages, time.Since(start).Milliseconds())
			if tc.noText {
				if e == nil || (!strings.Contains(e.Error(), "未识别到文字") && !strings.Contains(e.Error(), "不完整")) {
					t.Fatalf("expected no usable text, err=%v", e)
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			if tc.name == "plan.ppt" || tc.name == "plan.pptx" || tc.name == "text.pdf" || tc.name == "scan.pdf" {
				if pages != 2 {
					t.Fatalf("expected two pages, got %d", pages)
				}
				last := strings.Index(text, fmt.Sprintf("第 %d 页\n", pages))
				if last < 0 || !strings.Contains(text[:last], tc.markers[0]) || !strings.Contains(text[last:], tc.markers[1]) {
					t.Fatalf("page markers do not match original pages: %s", text)
				}
			}
			for _, marker := range tc.markers {
				if !strings.Contains(text, marker) {
					t.Errorf("missing %q in synthetic OCR output: %s", marker, text)
				}
			}
		})
	}
}
