package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

var moonshotClient = &http.Client{Timeout: 60 * time.Second}

func moonshotAPIKey() (string, error) {
	if key := strings.TrimSpace(os.Getenv("MOONSHOT_API_KEY")); key != "" {
		return key, nil
	}
	data, err := os.ReadFile(".env")
	if err != nil {
		return "", fmt.Errorf("读取 .env: %w", err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		name, value, found := strings.Cut(strings.TrimSpace(line), "=")
		if found && strings.TrimSpace(name) == "MOONSHOT_API_KEY" {
			if key := strings.Trim(strings.TrimSpace(value), `"'`); key != "" {
				return key, nil
			}
		}
	}
	return "", errors.New("未配置 MOONSHOT_API_KEY")
}

func callMoonshot(systemPrompt, userMessage string) (string, error) {
	payload, err := json.Marshal(map[string]any{
		"model": "kimi-k3.1-pro",
		"messages": []map[string]string{
			{"role": "system", "content": systemPrompt},
			{"role": "user", "content": userMessage},
		},
	})
	if err != nil {
		return "", err
	}

	key, err := moonshotAPIKey()
	if err != nil {
		return "", err
	}

	req, err := http.NewRequest(
		http.MethodPost,
		"https://api.moonshot.cn/v1/chat/completions",
		bytes.NewReader(payload),
	)
	if err != nil {
		return "", err
	}

	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")

	res, err := moonshotClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("请求 Moonshot: %w", err)
	}
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("Moonshot 返回 HTTP %d", res.StatusCode)
	}

	var reply struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(res.Body).Decode(&reply); err != nil {
		return "", fmt.Errorf("解析 Moonshot 响应: %w", err)
	}
	if len(reply.Choices) == 0 {
		return "", errors.New("Moonshot 未返回改写结果")
	}
	result := strings.TrimSpace(reply.Choices[0].Message.Content)
	if result == "" {
		return "", errors.New("Moonshot 返回了空稿件")
	}
	return result, nil

}

func rewriteWithMoonshot(topic, source string) (string, error) {
	message := fmt.Sprintf("改写要求：%s\n\n原文：\n%s", topic, source)
	return callMoonshot("按要求改写原文，保留原意，只输出改写后的文字。", message)
}

func classifyWithMoonshot(input string) (string, error) {
	prompt := "判断用户的写作意图。新写返回 create，改写返回 rewrite，" +
		"综合多份资料返回 synthesize，无法判断返回 unclear。" +
		"只输出其中一个标签，不加解释。"

	result, err := callMoonshot(prompt, input)
	if err != nil {
		return "", err
	}

	intent := strings.ToLower(strings.TrimSpace(result))
	switch intent {
	case "create", "rewrite", "synthesize", "unclear":
		return intent, nil
	default:
		return "", fmt.Errorf("Moonshot 返回了无效的意图标签")
	}
}
func synthesizeWithMoonshot(topic, numberedMaterials string) (string, error) {
    prompt := "只依据提供的材料写综合稿。" +
        "材料结论有分歧时，分别报告，不擅自合并成一个数字。" +
        "每个来自材料的数字后都加上来源编号，例如 [1] 或 [2]。"
    message := fmt.Sprintf("写作要求：%s\n\n参考材料：\n%s", topic, numberedMaterials)
    return callMoonshot(prompt, message)
}
