package httpapi

import (
	"fmt"
	"io"
	"mime/multipart"
	"net/http/httptest"
	"strings"
	"testing"

	"writing-workbench/internal/auth"
	"writing-workbench/internal/model"
	"writing-workbench/internal/writing"
)

func TestAttachmentByteAndCountBoundaries(t *testing.T) {
	const mib = 1 << 20
	cases := []struct {
		name   string
		sizes  []int
		status int
	}{
		{"single exact", []int{20 * mib}, 200},
		{"single plus one", []int{20*mib + 1}, 413},
		{"total exact", []int{20 * mib, 20 * mib, 10 * mib}, 200},
		{"total plus one", []int{20 * mib, 20 * mib, 10*mib + 1}, 413},
		{"five files", []int{1, 1, 1, 1, 1}, 200},
		{"six files", []int{1, 1, 1, 1, 1, 1}, 413},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := map[string]writing.Conversation{"c1": {ID: "c1", OwnerID: "alice"}}
			h := NewConversationHandler(map[string]writing.Run{}, 1, c, 2, model.Moonshot{}, func(map[string]writing.Run, int, map[string]writing.Conversation, int) error { return nil })
			pr, pw := io.Pipe()
			form := multipart.NewWriter(pw)
			done := make(chan struct{})
			go func() {
				defer close(done)
				defer pw.Close()
				block := strings.Repeat("a", mib)
				for i, size := range tc.sizes {
					part, e := form.CreateFormFile("files", fmt.Sprintf("%d.txt", i))
					if e != nil {
						return
					}
					for size > 0 {
						n := min(size, len(block))
						if _, e = io.WriteString(part, block[:n]); e != nil {
							return
						}
						size -= n
					}
				}
				_ = form.Close()
			}()
			r := httptest.NewRequest("POST", "/api/materials/parse?references=1&conversation_id=c1", pr)
			r.Header.Set("Content-Type", form.FormDataContentType())
			r = r.WithContext(auth.WithUser(r.Context(), auth.User{ID: "alice"}))
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			pr.Close()
			<-done
			if w.Code != tc.status {
				t.Fatalf("status=%d want=%d: %s", w.Code, tc.status, w.Body)
			}
		})
	}
}
