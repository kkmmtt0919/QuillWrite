package ocr

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRecognizeProtocolAndFailures(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     int
		body, want string
		ok         bool
	}{
		{"ordered", 200, "\n\n" + `{"page_count":2,"pages":[{"index":1,"text":"末页 <angle>","finish_reason":"stop"},{"index":0,"text":"<｜ref｜>标题<｜/ref｜><｜box｜>[[1,2,3,4]]<｜/box｜>","finish_reason":"stop"}]}`, "第 2 页\n末页 <angle>", true},
		{"blank page", 200, `{"page_count":2,"pages":[{"index":0,"text":"","finish_reason":"stop"},{"index":1,"text":"正文","finish_reason":"stop"}]}`, "第 1 页\n\n\n第 2 页", true},
		{"no text", 200, `{"page_count":1,"pages":[{"index":0,"text":"","finish_reason":"stop"}]}`, "未识别到文字", false},
		{"error in 200", 200, `{"error":{"message":"file could not be parsed"}}`, "无法识别", false},
		{"timeout in 200", 200, `{"error":{"message":"OCR did not finish in time"}}`, "超时", false},
		{"busy in 200", 200, `{"error":{"message":"The OCR service is temporarily unavailable"}}`, "繁忙", false},
		{"invalid key", 401, `{}`, "暂不可用", false},
		{"length", 200, `{"page_count":1,"pages":[{"index":0,"text":"部分","finish_reason":"length"}]}`, "不完整", false},
		{"missing", 200, `{"page_count":2,"pages":[{"index":0,"text":"第一页","finish_reason":"stop"}]}`, "缺少页面", false},
		{"duplicate", 200, `{"page_count":2,"pages":[{"index":0,"text":"一","finish_reason":"stop"},{"index":0,"text":"二","finish_reason":"stop"}]}`, "页序", false},
		{"pages", 200, `{"page_count":101,"pages":[]}`, "100 页", false},
		{"password", 400, `{"error":{"message":"password-protected"}}`, "密码", false},
		{"balance", 402, `{}`, "暂不可用", false},
		{"rate", 429, `{}`, "繁忙", false},
		{"busy", 503, `{}`, "繁忙", false},
		{"timeout", 504, `{}`, "超时", false},
		{"bad json", 200, "not json", "无法识别", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			c := New("test-key")
			c.HTTP = &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
				calls.Add(1)
				if r.URL.String() != endpoint || r.Header.Get("Authorization") != "Bearer test-key" {
					t.Error("invalid endpoint or authorization")
				}
				if e := r.ParseMultipartForm(1024); e != nil {
					t.Fatal(e)
				}
				if len(r.MultipartForm.Value) != 1 || r.FormValue("purpose") != "text_recognition" || len(r.MultipartForm.File) != 1 || len(r.MultipartForm.File["file"]) != 1 {
					t.Fatal("unexpected multipart fields")
				}
				file := r.MultipartForm.File["file"][0]
				f, e := file.Open()
				if e != nil {
					t.Fatal(e)
				}
				defer f.Close()
				b, _ := io.ReadAll(f)
				if file.Filename != "test.png" || string(b) != "image" {
					t.Fatal("file changed")
				}
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body)), Header: make(http.Header)}, nil
			})}
			text, _, err := c.Recognize(context.Background(), "test.png", []byte("image"))
			if tc.ok {
				if err != nil || !strings.Contains(text, tc.want) || strings.Contains(text, "<｜") {
					t.Fatalf("text=%q err=%v", text, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err=%v", err)
			}
			if calls.Load() != 1 {
				t.Fatal("unexpected retry")
			}
		})
	}
}

func TestPageBoundary(t *testing.T) {
	for _, n := range []int{100, 101} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			pages := make([]Page, n)
			for i := range pages {
				pages[i] = Page{Index: i, Text: "正文", FinishReason: "stop"}
			}
			b, _ := json.Marshal(Result{PageCount: n, Pages: pages})
			c := New("test")
			c.HTTP = &http.Client{Transport: transport(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(b))), Header: make(http.Header)}, nil
			})}
			_, _, e := c.Recognize(context.Background(), "test.pdf", []byte("test"))
			if (e == nil) != (n == 100) {
				t.Fatalf("pages=%d error=%v", n, e)
			}
		})
	}
}

func TestCancellationAndMissingKey(t *testing.T) {
	if _, _, e := New("").Recognize(context.Background(), "x", nil); e == nil {
		t.Fatal("missing key accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c := New("test")
	c.HTTP = &http.Client{Transport: transport(func(*http.Request) (*http.Response, error) { return nil, fmt.Errorf("unexpected request") })}
	// A canceled request must not succeed even if a slot is available.
	if _, _, e := c.Recognize(ctx, "x", nil); e == nil {
		t.Fatal("canceled request succeeded")
	}
}
