package ocr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const endpoint = "https://api.deepseek.com/v1/tools/ocr"

type Client struct {
	Key   string
	HTTP  *http.Client
	URL   string
	slots chan struct{}
}

func New(key string) *Client {
	return &Client{Key: key, HTTP: &http.Client{Timeout: 180 * time.Second}, URL: endpoint, slots: make(chan struct{}, 2)}
}

type Page struct {
	Index        int    `json:"index"`
	Text         string `json:"text"`
	FinishReason string `json:"finish_reason"`
}
type Result struct {
	PageCount int    `json:"page_count"`
	Pages     []Page `json:"pages"`
	Error     *struct {
		Message string `json:"message"`
	} `json:"error"`
}

var boxes = regexp.MustCompile(`<｜box｜>\s*\[\[[0-9,\s.-]+\]\]\s*<｜/box｜>`)
var refs = strings.NewReplacer("<｜ref｜>", "", "<｜/ref｜>", "", "<｜/ref>", "", "<｜ref>", "", "<｜/box>", "")

// Recognize submits once. A disconnected request may still be billed by DeepSeek.
func (c *Client) Recognize(ctx context.Context, name string, data []byte) (string, int, error) {
	if err := ctx.Err(); err != nil {
		return "", 0, err
	}
	if c == nil || strings.TrimSpace(c.Key) == "" {
		return "", 0, errors.New("DeepSeek 识别服务尚未配置，本地文本和表格仍可使用")
	}
	if c.slots == nil {
		return "", 0, errors.New("识别服务尚未初始化")
	}
	queued := time.Now()
	select {
	case c.slots <- struct{}{}:
		defer func() { <-c.slots }()
	case <-ctx.Done():
		return "", 0, ctx.Err()
	}
	log.Printf("ocr_queue elapsed_ms=%d", time.Since(queued).Milliseconds())
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("file", name)
	if err != nil {
		return "", 0, err
	}
	if _, err = part.Write(data); err != nil {
		return "", 0, err
	}
	if err = form.WriteField("purpose", "text_recognition"); err != nil {
		return "", 0, err
	}
	if err = form.Close(); err != nil {
		return "", 0, err
	}
	url := c.URL
	if url == "" {
		url = endpoint
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, &body)
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Key)
	req.Header.Set("Content-Type", form.FormDataContentType())
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 180 * time.Second}
	}
	requestStarted := time.Now()
	defer func() { log.Printf("ocr_http elapsed_ms=%d", time.Since(requestStarted).Milliseconds()) }()
	res, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", 0, ctx.Err()
		}
		return "", 0, errors.New("识别连接失败或超时，请稍后确认并重试")
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, (128<<20)+1))
	if err != nil || len(raw) > 128<<20 {
		return "", 0, errors.New("识别结果读取失败或过大")
	}
	var result Result
	decodeErr := json.Unmarshal(raw, &result)
	message := ""
	if result.Error != nil {
		message = strings.ToLower(result.Error.Message)
	}
	if strings.Contains(message, "password") || strings.Contains(message, "encrypted") {
		return "", 0, errors.New("文件有打开密码，请解除密码后上传")
	}
	if strings.Contains(message, "did not finish in time") || strings.Contains(message, "timed out") || strings.Contains(message, "within 180 seconds") {
		return "", 0, errors.New("识别超时，请尝试较小的文件")
	}
	if strings.Contains(message, "temporarily unavailable") || strings.Contains(message, "internal server error") {
		return "", 0, errors.New("识别服务繁忙，请稍后重试")
	}
	switch res.StatusCode {
	case 401, 403, 402:
		return "", 0, errors.New("识别服务暂不可用，请检查服务配置")
	case 413:
		return "", 0, errors.New("识别文件过大，请检查文件大小")
	case 429, 503:
		return "", 0, errors.New("识别服务繁忙，请稍后重试")
	case 408, 504:
		return "", 0, errors.New("识别超时，请尝试较小的文件")
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 || result.Error != nil || decodeErr != nil {
		return "", 0, errors.New("文件无法识别，请检查格式和文件完整性")
	}
	if result.PageCount > 100 {
		return "", result.PageCount, errors.New("分页文档最多 100 页")
	}
	if result.PageCount <= 0 || len(result.Pages) != result.PageCount {
		return "", 0, errors.New("识别结果缺少页面，请重试")
	}
	pages := make([]string, result.PageCount)
	seen := make([]bool, result.PageCount)
	anyText := false
	for _, p := range result.Pages {
		if p.FinishReason != "stop" {
			return "", 0, errors.New("识别文字不完整，图片可能没有清晰文字，请检查文件或拆分后重试")
		}
		if p.Index < 0 || p.Index >= result.PageCount || seen[p.Index] {
			return "", 0, errors.New("识别页序无效或页面文字不完整，请拆分文件后重试")
		}
		seen[p.Index] = true
		text := strings.TrimSpace(refs.Replace(boxes.ReplaceAllString(p.Text, "")))
		if text != "" {
			anyText = true
		}
		pages[p.Index] = fmt.Sprintf("第 %d 页\n%s", p.Index+1, text)
	}
	if !anyText {
		return "", result.PageCount, errors.New("未识别到文字，请换用清晰的文字材料")
	}
	return strings.Join(pages, "\n\n"), result.PageCount, nil
}
