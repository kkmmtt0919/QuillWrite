package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"

	"writing-workbench/internal/materials"
	"writing-workbench/internal/writing"
)

func parseMaterialUpload(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, materials.MaxRequestBytes)
	reader, err := r.MultipartReader()
	if err != nil {
		http.Error(w, "请使用文件上传方式提交TXT或DOCX。", 400)
		return
	}
	parsed := []writing.Material{}
	textBytes := 0
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				http.Error(w, "本次上传超过8 MiB，请减少文件。", 413)
			} else {
				http.Error(w, "文件上传数据不完整，请重试。", 400)
			}
			return
		}
		if part.FormName() != "files" || part.FileName() == "" {
			part.Close()
			http.Error(w, "请在files字段提交TXT或DOCX文件。", 400)
			return
		}
		name := part.FileName()
		data, err := io.ReadAll(io.LimitReader(part, materials.MaxFileBytes+1))
		part.Close()
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				http.Error(w, "本次上传超过8 MiB，请减少文件。", 413)
			} else {
				http.Error(w, "文件读取失败，请重新上传。", 400)
			}
			return
		}
		text, err := materials.Parse(name, data)
		if err != nil {
			status := 422
			if errors.Is(err, materials.ErrUnsupported) {
				status = 415
			}
			if errors.Is(err, materials.ErrTooLarge) {
				status = 413
			}
			http.Error(w, fmt.Sprintf("文件%q：%v", name, err), status)
			return
		}
		parsed = append(parsed, writing.Material{Name: name, Text: text})
		textBytes += len(text)
		if textBytes > materials.MaxRequestBytes {
			http.Error(w, "本次提取的文字体积超过8 MiB，请减少材料。", http.StatusRequestEntityTooLarge)
			return
		}
	}
	if len(parsed) == 0 {
		http.Error(w, "请选择TXT或DOCX文件。", 422)
		return
	}
	count := 0
	for _, material := range parsed {
		count += writing.MaterialCharacters(material.Text)
	}
	w.Header().Set("X-Material-Characters", strconv.Itoa(count))
	if err := writing.ValidateMaterialSize("", parsed); err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"materials": parsed})
}
