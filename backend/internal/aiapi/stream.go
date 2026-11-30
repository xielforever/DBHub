package aiapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// StreamHandler 接收流式增量。返回错误即中止读取并取消上游请求。
type StreamHandler func(delta string) error

// Stream 以 SSE 方式调用供应方；不支持流式的上游会退化为一次性返回。
//
// 返回值中的 Content 是完整拼接文本，调用方负责按结构化输出解析与校验。
func (h *Handler) Stream(ctx context.Context, providerID, systemPrompt, userMessage string, onDelta StreamHandler) (Completion, error) {
	p, ok := h.byID[providerID]
	if !ok {
		return Completion{}, fmt.Errorf("%w: 未知供应方", ErrUpstream)
	}
	body, err := json.Marshal(chatRequest{
		Model:          p.Model,
		Messages:       []chatMessage{{Role: "system", Content: systemPrompt}, {Role: "user", Content: userMessage}},
		MaxTokens:      maxTokens,
		Stream:         true,
		ResponseFormat: map[string]string{"type": "json_object"},
	})
	if err != nil {
		return Completion{}, fmt.Errorf("%w: 请求构造失败", ErrOutput)
	}
	endpoint := strings.TrimRight(p.BaseURL, "/") + "/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return Completion{}, fmt.Errorf("%w: 请求构造失败", ErrOutput)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Authorization", "Bearer "+p.APIKey)

	res, err := h.client.Do(req)
	if err != nil {
		return Completion{}, fmt.Errorf("%w: %s", ErrUpstream, upstreamReason(err))
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		return Completion{}, fmt.Errorf("%w: 上游返回 HTTP %d", ErrUpstream, res.StatusCode)
	}

	// 部分兼容服务忽略 stream=true 直接返回 JSON，按一次性响应处理。
	if strings.Contains(res.Header.Get("Content-Type"), "application/json") {
		return h.readWhole(res.Body)
	}

	var builder strings.Builder
	usage := &Usage{}
	scanner := bufio.NewScanner(res.Body)
	scanner.Buffer(make([]byte, 0, 64<<10), 1<<20)
	done := false
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "[DONE]" {
			done = true
			break
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
			Usage *struct {
				PromptTokens     int `json:"prompt_tokens"`
				CompletionTokens int `json:"completion_tokens"`
			} `json:"usage"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			return Completion{}, fmt.Errorf("%w: 流式分块无法解析", ErrOutput)
		}
		if chunk.Error != nil && strings.TrimSpace(chunk.Error.Message) != "" {
			return Completion{}, fmt.Errorf("%w: 上游返回错误", ErrUpstream)
		}
		if chunk.Usage != nil {
			usage.PromptTokens = chunk.Usage.PromptTokens
			usage.OutputTokens = chunk.Usage.CompletionTokens
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		delta := chunk.Choices[0].Delta.Content
		if delta == "" {
			continue
		}
		if builder.Len()+len(delta) > MaxResponseBytes {
			return Completion{}, fmt.Errorf("%w: 流式响应超出上限", ErrOutput)
		}
		builder.WriteString(delta)
		if onDelta != nil {
			if err := onDelta(delta); err != nil {
				return Completion{}, err
			}
		}
	}
	if err := scanner.Err(); err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			return Completion{}, fmt.Errorf("%w: 模型请求已取消", ErrUpstream)
		}
		return Completion{}, fmt.Errorf("%w: 流式读取中断", ErrUpstream)
	}
	if !done && builder.Len() == 0 {
		return Completion{}, fmt.Errorf("%w: 返回内容为空", ErrOutput)
	}
	return Completion{Content: builder.String(), PromptTokens: usage.PromptTokens, OutputTokens: usage.OutputTokens}, nil
}

// readWhole 处理忽略流式参数、直接返回 JSON 的兼容上游。
func (h *Handler) readWhole(body io.Reader) (Completion, error) {
	var out chatResponse
	if err := json.NewDecoder(io.LimitReader(body, MaxResponseBytes)).Decode(&out); err != nil {
		return Completion{}, fmt.Errorf("%w: 无法解析响应", ErrOutput)
	}
	if len(out.Choices) == 0 || strings.TrimSpace(out.Choices[0].Message.Content) == "" {
		return Completion{}, fmt.Errorf("%w: 返回内容为空", ErrOutput)
	}
	completion := Completion{Content: out.Choices[0].Message.Content}
	if out.Usage != nil {
		completion.PromptTokens = out.Usage.PromptTokens
		completion.OutputTokens = out.Usage.CompletionTokens
	}
	return completion, nil
}
