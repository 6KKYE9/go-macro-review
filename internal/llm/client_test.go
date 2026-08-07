package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func okBody(content string) string {
	b, _ := json.Marshal(map[string]any{
		"choices": []map[string]any{
			{"message": map[string]string{"role": "assistant", "content": content}},
		},
		"usage": map[string]int{
			"prompt_tokens": 100, "completion_tokens": 50, "total_tokens": 150,
		},
	})
	return string(b)
}

func TestChatSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-test" {
			t.Errorf("鉴权头不对: %q", r.Header.Get("Authorization"))
		}
		if r.URL.Path != "/chat/completions" {
			t.Errorf("请求路径不对: %q", r.URL.Path)
		}
		fmt.Fprint(w, okBody("分析结果"))
	}))
	defer srv.Close()

	c := New(Options{BaseURL: srv.URL, APIKey: "sk-test", Model: "m", Timeout: 5 * time.Second})
	r, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "问题"}})
	if err != nil {
		t.Fatal(err)
	}
	if r.Content != "分析结果" {
		t.Errorf("内容 = %q", r.Content)
	}
	if r.Usage.TotalTokens != 150 {
		t.Errorf("token 统计没解析出来: %+v", r.Usage)
	}
}

func TestRetryOn500ThenSucceed(t *testing.T) {
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&n, 1) < 3 {
			w.WriteHeader(500)
			fmt.Fprint(w, `{"error":{"message":"服务端炸了"}}`)
			return
		}
		fmt.Fprint(w, okBody("终于成功"))
	}))
	defer srv.Close()

	c := New(Options{BaseURL: srv.URL, APIKey: "k", Timeout: 30 * time.Second, Retry: 3})
	start := time.Now()
	r, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "x"}})
	if err != nil {
		t.Fatalf("重试后应该成功: %v", err)
	}
	if r.Content != "终于成功" {
		t.Errorf("内容 = %q", r.Content)
	}
	if r.Attempts != 3 {
		t.Errorf("应尝试 3 次，实际 %d", r.Attempts)
	}
	// 退避是有的，不该瞬间返回
	if time.Since(start) < time.Second {
		t.Error("重试之间没有退避等待")
	}
}

func TestNoRetryOn400(t *testing.T) {
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&n, 1)
		w.WriteHeader(400)
		fmt.Fprint(w, `{"error":{"message":"参数错误"}}`)
	}))
	defer srv.Close()

	c := New(Options{BaseURL: srv.URL, APIKey: "k", Timeout: 5 * time.Second, Retry: 3})
	if _, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "x"}}); err == nil {
		t.Fatal("400 应该报错")
	}
	// 参数错了重试多少次都是错的，纯浪费钱和时间
	if got := atomic.LoadInt32(&n); got != 1 {
		t.Errorf("400 不该重试，实际请求了 %d 次", got)
	}
}

func TestContextOverflowGivesActionableError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		fmt.Fprint(w, `{"error":{"message":"This model's maximum context length is 128000 tokens"}}`)
	}))
	defer srv.Close()

	c := New(Options{BaseURL: srv.URL, APIKey: "k", Timeout: 5 * time.Second, Retry: 2})
	_, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "x"}})
	if err == nil {
		t.Fatal("应该报错")
	}
	// 报错要告诉用户怎么办，不能只甩一串英文
	if !strings.Contains(err.Error(), "max_tokens") {
		t.Errorf("错误提示应指出该调哪个配置，实际: %v", err)
	}
}

func TestRetryExhausted(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(503)
	}))
	defer srv.Close()

	c := New(Options{BaseURL: srv.URL, APIKey: "k", Timeout: 5 * time.Second, Retry: 1})
	if _, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "x"}}); err == nil {
		t.Error("重试用尽后应该报错")
	}
}

func TestEmptyChoicesRejected(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"choices":[],"usage":{}}`)
	}))
	defer srv.Close()

	c := New(Options{BaseURL: srv.URL, APIKey: "k", Timeout: 5 * time.Second})
	if _, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "x"}}); err == nil {
		t.Error("空 choices 应该当成错误，不然上层会拿到空字符串还以为成功了")
	}
}

func TestMalformedJSONRejected(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `这不是 JSON`)
	}))
	defer srv.Close()

	c := New(Options{BaseURL: srv.URL, APIKey: "k", Timeout: 5 * time.Second})
	_, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "x"}})
	if err == nil {
		t.Fatal("应该报错")
	}
	// 错误里要带上原始响应，不然没法排查
	if !strings.Contains(err.Error(), "这不是 JSON") {
		t.Errorf("错误信息里应包含原始响应: %v", err)
	}
}

func TestCancellationStopsRetry(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	c := New(Options{BaseURL: srv.URL, APIKey: "k", Timeout: 5 * time.Second, Retry: 5})
	start := time.Now()
	if _, err := c.Chat(ctx, []Message{{Role: "user", Content: "x"}}); err == nil {
		t.Fatal("应该报错")
	}
	// 取消后要立刻停，不能把 5 次退避全等完
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Errorf("取消后等了 %s 才返回，退避循环没检查 ctx", elapsed)
	}
}

func TestRequestBodyShape(t *testing.T) {
	var got chatReq
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&got)
		fmt.Fprint(w, okBody("ok"))
	}))
	defer srv.Close()

	c := New(Options{
		BaseURL: srv.URL, APIKey: "k", Model: "my-model",
		Temperature: 0.42, MaxTokens: 4096, Timeout: 5 * time.Second,
	})
	msgs := []Message{
		{Role: "system", Content: "系统"},
		{Role: "user", Content: "用户"},
	}
	if _, err := c.Chat(context.Background(), msgs); err != nil {
		t.Fatal(err)
	}
	if got.Model != "my-model" {
		t.Errorf("model = %q", got.Model)
	}
	if got.Temperature != 0.42 {
		t.Errorf("temperature = %v", got.Temperature)
	}
	if got.MaxTokens != 4096 {
		t.Errorf("max_tokens = %d", got.MaxTokens)
	}
	if len(got.Messages) != 2 || got.Messages[0].Role != "system" {
		t.Errorf("消息没原样传过去: %+v", got.Messages)
	}
	if got.Stream {
		t.Error("不该开流式")
	}
}

func TestMockClientWhenNoKey(t *testing.T) {
	c := New(Options{BaseURL: "https://不会被访问", APIKey: ""})
	r, err := c.Chat(context.Background(), []Message{
		{Role: "user", Content: "美联储 2023 年加息 RSI MACD 数据"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !r.Mocked {
		t.Error("没 key 时应标记为模拟")
	}
	// 模拟引擎要做真实统计，不能返回空壳
	if !strings.Contains(r.Content, "RSI") {
		t.Errorf("模拟引擎没统计到输入里的指标:\n%s", r.Content)
	}
	if r.Usage.TotalTokens == 0 {
		t.Error("模拟引擎也该给出 token 估算")
	}
}

func TestMockClientDoesNotFabricate(t *testing.T) {
	c := New(Options{APIKey: ""})
	r, _ := c.Chat(context.Background(), []Message{{Role: "user", Content: "随便一段文字"}})
	// 关键：模拟引擎绝不能编造行情结论，否则用户会当真
	if !strings.Contains(r.Content, "未配置") {
		t.Error("模拟输出必须声明自己是模拟的")
	}
}

func TestMaskingNotNeededInClient(t *testing.T) {
	// key 不该出现在返回的报文记录里
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, okBody("ok"))
	}))
	defer srv.Close()

	c := New(Options{BaseURL: srv.URL, APIKey: "sk-secret-12345", Timeout: 5 * time.Second})
	r, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "x"}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(r.RawReq, "sk-secret-12345") {
		t.Error("API key 泄漏到了请求记录里，这些记录会被写进日志文件")
	}
}
