package httpapi

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"writing-workbench/internal/materials"
	"writing-workbench/internal/model"
	"writing-workbench/internal/writing"
)

func uploadDOCX(t *testing.T, text string) []byte {
	t.Helper()
	var data bytes.Buffer
	writer := zip.NewWriter(&data)
	for name, content := range map[string]string{
		"[Content_Types].xml": `<Types/>`,
		"_rels/.rels":         `<Relationships><Relationship Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`,
		"word/document.xml":   `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>` + text + `</w:t></w:r></w:p></w:body></w:document>`,
	} {
		part, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		part.Write([]byte(content))
	}
	writer.Close()
	return data.Bytes()
}

func TestMaterialUpload(t *testing.T) {
	for _, tc := range []struct {
		name   string
		files  []writing.Material
		binary map[string][]byte
		status int
	}{
		{name: "mixed ordered", files: []writing.Material{{Name: "一.docx"}, {Name: "二.txt", Text: "TXT第二份。"}}, binary: map[string][]byte{"一.docx": uploadDOCX(t, "Word第一份。")}, status: 200},
		{name: "unsupported", files: []writing.Material{{Name: "a.zip", Text: "not supported"}}, status: 415},
		{name: "partial failure", files: []writing.Material{{Name: "a.txt", Text: "有效"}, {Name: "b.docx", Text: "not a ZIP"}}, status: 422},
		{name: "1199 chars", files: []writing.Material{{Name: "a.txt", Text: strings.Repeat("字", 1199)}}, status: 200},
		{name: "1200 chars", files: []writing.Material{{Name: "a.txt", Text: strings.Repeat("字", 1200)}}, status: 200},
		{name: "1201 chars", files: []writing.Material{{Name: "a.txt", Text: strings.Repeat("字", 1201)}}, status: 200},
		{name: "5000 chars", files: []writing.Material{{Name: "a.txt", Text: strings.Repeat("字", 5000)}}, status: 200},
		{name: "multiple long files", files: []writing.Material{{Name: "a.txt", Text: strings.Repeat("字", 2500)}, {Name: "b.txt", Text: strings.Repeat("文", 2500)}}, status: 200},
		{name: "file byte limit", files: []writing.Material{{Name: "a.txt", Text: strings.Repeat("a", materials.MaxFileBytes+1)}}, status: 413},
		{name: "empty request", status: 422},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			for _, file := range tc.files {
				part, err := writer.CreateFormFile("files", file.Name)
				if err != nil {
					t.Fatal(err)
				}
				data := []byte(file.Text)
				if tc.binary[file.Name] != nil {
					data = tc.binary[file.Name]
				}
				part.Write(data)
			}
			writer.Close()
			request := httptest.NewRequest("POST", "/api/materials/parse", &body)
			request.Header.Set("Content-Type", writer.FormDataContentType())
			response := httptest.NewRecorder()
			handler := NewHandler(map[string]writing.Run{}, 1, model.Moonshot{}, func(map[string]writing.Run, int) error { t.Error("parsing must not save tasks"); return nil })
			handler.ServeHTTP(response, request)
			if response.Code != tc.status {
				t.Fatalf("status=%d: %s", response.Code, response.Body)
			}
			if tc.name == "mixed ordered" {
				var parsed struct {
					Materials []writing.Material `json:"materials"`
				}
				if err := json.Unmarshal(response.Body.Bytes(), &parsed); err != nil {
					t.Fatal(err)
				}
				if len(parsed.Materials) != 2 || parsed.Materials[0].Name != "一.docx" || parsed.Materials[0].Text != "Word第一份。" || parsed.Materials[1].Text != "TXT第二份。" {
					t.Fatalf("materials=%+v", parsed.Materials)
				}
			} else if tc.status != 200 && strings.Contains(response.Body.String(), `"materials"`) {
				t.Fatal("partially parsed files were returned")
			}
		})
	}
}

func TestUploadRequestLimit(t *testing.T) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for i := 0; i < 5; i++ {
		part, err := writer.CreateFormFile("files", "a.txt")
		if err != nil {
			t.Fatal(err)
		}
		part.Write([]byte(strings.Repeat(" ", materials.MaxFileBytes-1) + "a"))
	}
	writer.Close()
	request := httptest.NewRequest("POST", "/api/materials/parse", &body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	response := httptest.NewRecorder()
	parseMaterialUpload(response, request)
	if response.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status=%d %s", response.Code, response.Body)
	}
}
