package model

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"unicode"
)

func (m Moonshot) callText(kind, system, input string) (string, error) {
	return m.callTextWithEffort(kind, system, input, "")
}

func (m Moonshot) callTextWithEffort(kind, system, input, effort string) (string, error) {
	if m.textDelta == nil || !textStreamEnabled(kind) {
		return m.callWithEffort(system, input, effort)
	}
	messages, err := m.messages(system, input)
	if err != nil {
		return "", err
	}
	body := map[string]any{"model": m.selectedModel(), "messages": messages, "stream": true, "stream_options": map[string]bool{"include_usage": true}}
	if effort != "" {
		body["reasoning_effort"] = effort
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	key, err := moonshotAPIKey()
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(m.requestContext(), http.MethodPost, "https://api.moonshot.cn/v1/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	call := m.countCall()
	m.observe("model_request", call, len(payload))
	defer m.observe("model_end", call, 0)
	res, err := m.httpClient().Do(req)
	if err != nil {
		return "", fmt.Errorf("生成请求失败: %w", err)
	}
	defer res.Body.Close()
	m.observe("model_headers", call, res.StatusCode)
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("生成返回 HTTP %d", res.StatusCode)
	}
	first := true
	return readTextStream(res.Body, func(part string) {
		if first {
			first = false
			m.observe("model_first_body", call, len(part))
		}
		m.textDelta(part)
	}, func(n int) { m.observe("model_tokens", call, n) })
}

// An optional allowlist permits a single output type to return to whole
// responses. An unset or empty value enables all text streams.
func textStreamEnabled(kind string) bool {
	config := strings.TrimSpace(os.Getenv("QUILLWRITE_TEXT_STREAMS"))
	if config == "" {
		return true
	}
	for _, item := range strings.Split(config, ",") {
		switch strings.TrimSpace(item) {
		case "all", kind:
			return true
		}
	}
	return false
}

// Only delta.content is public. Keep trailing whitespace until it is known to
// be internal, so the concatenated public text matches the final trimmed text.
func readTextStream(body io.Reader, delta func(string), usage ...func(int)) (string, error) {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 4096), 2<<20)
	var result strings.Builder
	var pending string
	done := false
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		raw := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if raw == "[DONE]" {
			done = true
			break
		}
		var chunk struct {
			Usage *struct {
				Total int `json:"total_tokens"`
			} `json:"usage"`
			Error   json.RawMessage `json:"error"`
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
				FinishReason string `json:"finish_reason"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(raw), &chunk) != nil || (len(chunk.Error) > 0 && string(chunk.Error) != "null") {
			return "", errors.New("生成流格式无效")
		}
		if chunk.Usage != nil && chunk.Usage.Total > 0 && len(usage) > 0 && usage[0] != nil {
			usage[0](chunk.Usage.Total)
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		choice := chunk.Choices[0]
		if choice.FinishReason != "" && choice.FinishReason != "stop" {
			return "", errors.New("生成未正常结束")
		}
		part := choice.Delta.Content
		if result.Len() == 0 && pending == "" {
			part = strings.TrimLeftFunc(part, unicode.IsSpace)
		}
		stable := strings.TrimRightFunc(part, unicode.IsSpace)
		if stable == "" {
			pending += part
			continue
		}
		visible := pending + stable
		pending = part[len(stable):]
		result.WriteString(visible)
		if delta != nil {
			delta(visible)
		}
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	if !done {
		return "", errors.New("生成流提前中断")
	}
	if result.Len() == 0 {
		return "", errors.New("模型返回空正文")
	}
	return result.String(), nil
}
