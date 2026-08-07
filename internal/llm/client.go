package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

type Response struct {
	Content  string
	Usage    Usage
	Elapsed  time.Duration
	Attempts int
	Mocked   bool
	RawReq   string
	RawResp  string
}

type Client interface {
	Chat(ctx context.Context, msgs []Message) (*Response, error)
	Name() string
}

type Options struct {
	BaseURL     string
	APIKey      string
	Model       string
	Temperature float64
	MaxTokens   int
	Timeout     time.Duration
	Retry       int
	ProxyURL    string
}

// WithTemp 返回一份拷贝，只改温度，其余不变。
// 多轮迭代时逐轮降温用。
func (o Options) WithTemp(t float64) Options {
	o.Temperature = t
	return o
}

// New 有 key 走真实接口，没 key 走本地模拟，保证流程随时能跑通。
func New(o Options) Client {
	if strings.TrimSpace(o.APIKey) == "" {
		return &mockClient{model: o.Model}
	}
	tr := &http.Transport{
		MaxIdleConns:    10,
		IdleConnTimeout: 90 * time.Second,
	}
	if o.ProxyURL != "" {
		if u, err := url.Parse(o.ProxyURL); err == nil {
			tr.Proxy = http.ProxyURL(u)
		}
	}
	return &httpClient{
		opt: o,
		hc:  &http.Client{Timeout: o.Timeout, Transport: tr},
	}
}

type httpClient struct {
	opt Options
	hc  *http.Client
}

func (c *httpClient) Name() string { return c.opt.Model }

type chatReq struct {
	Model       string    `json:"model"`
	Messages    []Message `json:"messages"`
	Temperature float64   `json:"temperature"`
	MaxTokens   int       `json:"max_tokens,omitempty"`
	Stream      bool      `json:"stream"`
}

type chatResp struct {
	Choices []struct {
		Message      Message `json:"message"`
		FinishReason string  `json:"finish_reason"`
	} `json:"choices"`
	Usage Usage `json:"usage"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
		Code    any    `json:"code"`
	} `json:"error"`
}

func (c *httpClient) Chat(ctx context.Context, msgs []Message) (*Response, error) {
	body := chatReq{
		Model:       c.opt.Model,
		Messages:    msgs,
		Temperature: c.opt.Temperature,
		MaxTokens:   c.opt.MaxTokens,
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}

	start := time.Now()
	var lastErr error
	for attempt := 1; attempt <= c.opt.Retry+1; attempt++ {
		resp, err := c.once(ctx, payload)
		if err == nil {
			resp.Elapsed = time.Since(start)
			resp.Attempts = attempt
			resp.RawReq = string(payload)
			return resp, nil
		}
		lastErr = err
		if !retryable(err) || attempt > c.opt.Retry {
			break
		}
		// 退避加点抖动，避免多个 worker 同时重试再次打满
		wait := time.Duration(attempt*attempt) * 2 * time.Second
		wait += time.Duration(rand.Intn(1500)) * time.Millisecond
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(wait):
		}
	}
	return nil, fmt.Errorf("调用模型失败（已重试 %d 次）: %w", c.opt.Retry, lastErr)
}

func (c *httpClient) once(ctx context.Context, payload []byte) (*Response, error) {
	endpoint := c.opt.BaseURL + "/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.opt.APIKey)

	res, err := c.hc.Do(req)
	if err != nil {
		return nil, &netErr{err}
	}
	defer res.Body.Close()

	raw, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, &netErr{err}
	}

	if res.StatusCode != http.StatusOK {
		e := &apiErr{status: res.StatusCode, body: string(raw)}
		// 上下文超限是配置问题，重试多少次都没用，直接抛
		if res.StatusCode == 400 && strings.Contains(strings.ToLower(string(raw)), "context") {
			return nil, fmt.Errorf("上下文超出模型窗口，请调小 context.max_tokens 或减少素材: %s", truncate(string(raw), 500))
		}
		return nil, e
	}

	var parsed chatResp
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("解析响应失败: %w，原始内容: %s", err, truncate(string(raw), 500))
	}
	if parsed.Error != nil {
		return nil, fmt.Errorf("接口返回错误: %s", parsed.Error.Message)
	}
	if len(parsed.Choices) == 0 {
		return nil, fmt.Errorf("接口没返回任何内容")
	}

	return &Response{
		Content: parsed.Choices[0].Message.Content,
		Usage:   parsed.Usage,
		RawResp: string(raw),
	}, nil
}

type netErr struct{ err error }

func (e *netErr) Error() string { return "网络错误: " + e.err.Error() }
func (e *netErr) Unwrap() error { return e.err }

type apiErr struct {
	status int
	body   string
}

func (e *apiErr) Error() string {
	return fmt.Sprintf("接口返回 HTTP %d: %s", e.status, truncate(e.body, 500))
}

func retryable(err error) bool {
	var ne *netErr
	if errors.As(err, &ne) {
		return true
	}
	var ae *apiErr
	if errors.As(err, &ae) {
		// 429 限流、5xx 服务端问题值得重试；4xx 其余是自己请求有毛病
		return ae.status == 429 || ae.status >= 500
	}
	return false
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "..."
}
