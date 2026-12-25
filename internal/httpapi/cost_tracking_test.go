package httpapi

import (
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"writing-workbench/internal/model"
	"writing-workbench/internal/store"
)

func TestTrackedModelUsage(t *testing.T) {
	t.Setenv("MOONSHOT_API_KEY", "test-only")
	db, err := store.OpenSQLite(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = db.EnsureAccess("user", time.Now()); err != nil {
		t.Fatal(err)
	}
	responses := []string{
		`{"choices":[{"message":{"content":"回答"}}],"usage":{"total_tokens":42}}`,
		`{"choices":[{"message":{"content":"回答"}}]}`,
	}
	client := &http.Client{Transport: membershipTransport(func(*http.Request) (*http.Response, error) {
		body := responses[0]
		responses = responses[1:]
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	for range 2 {
		m := trackedModel(model.Moonshot{}.WithHTTPClient(client), db, "user", nil, nil)
		if _, err := m.Chat("问题"); err != nil {
			t.Fatal(err)
		}
	}
	costs, err := db.AdminCosts("user", 0, 0)
	if err != nil || len(costs) != 2 {
		t.Fatalf("costs=%v err=%v", costs, err)
	}
	quantities := map[string]any{}
	for _, c := range costs {
		quantities[c["category"].(string)] = c["quantity"]
		if c["unknown"] != int64(1) {
			t.Fatalf("expected unknown monetary cost: %v", c)
		}
	}
	if quantities["model_tokens"] != int64(42) || quantities["model_tokens_unknown"] != int64(1) {
		t.Fatal(quantities)
	}
}
