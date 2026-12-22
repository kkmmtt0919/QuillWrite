package httpapi

import (
	"crypto/rand"
	"encoding/hex"
	"log"
	"strings"
	"sync"
	"time"
	"unicode"

	"net/http"
	"writing-workbench/internal/auth"
	"writing-workbench/internal/store"
	"writing-workbench/internal/writing"
)

const outputReservation = 12000

type legacyMeterKey struct{}

type outputMeter struct {
	mu          sync.Mutex
	db          *store.SQLite
	reservation store.Reservation
	count       int
	truncated   bool
	failure     error
	cancel      func()
}

func operationID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}
func newOutputMeter(db *store.SQLite, u auth.User) (*outputMeter, error) {
	if db == nil {
		return nil, nil
	}
	r, err := db.Reserve(u.ID, u.Role == "guest", operationID(), store.WritingQuota, outputReservation, true, time.Now())
	if err != nil {
		return nil, err
	}
	return &outputMeter{db: db, reservation: r}, nil
}

// Count Unicode code points other than whitespace, including visible Markdown syntax.
// Persist each published fragment before it is exposed to the client.
func (m *outputMeter) consume(text string) string {
	if m == nil {
		return text
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failure != nil || m.truncated {
		return ""
	}
	n := 0
	end := len(text)
	for i, r := range text {
		if unicode.IsSpace(r) {
			continue
		}
		if m.count+n >= m.reservation.Amount {
			end = i
			m.truncated = true
			break
		}
		n++
	}
	if n > 0 {
		if err := m.db.Deliver(m.reservation, n); err != nil {
			m.failure = err
			if m.cancel != nil {
				m.cancel()
			}
			return ""
		}
		m.count += n
	}
	if m.truncated && m.cancel != nil {
		m.cancel()
	}
	return text[:end]
}
func (m *outputMeter) settle() {
	if m != nil {
		if err := m.db.Settle(m.reservation); err != nil {
			log.Print("写作额度结算失败，将在服务重启时对账")
		}
	}
}
func (m *outputMeter) finish(run *writing.Run, stream *messageStream) {
	if m == nil || run == nil {
		return
	}
	var published string
	if stream != nil {
		stream.mu.Lock()
		published = stream.text.String()
		stream.mu.Unlock()
	}
	m.mu.Lock()
	count, cut, failed := m.count, m.truncated, m.failure
	m.mu.Unlock()
	if failed != nil {
		run.Status = "failed"
		run.Result = "额度结算失败，请稍后重试。"
		return
	}
	if cut && published != "" {
		run.QuotaTruncated = true
		if run.Intent == "create" && run.WritingMode != "direct" && run.Outline == "" && run.Action != "revise_draft" && run.Status != "completed" {
			run.Outline = published
			run.OutlineVersion = max(1, run.OutlineVersion)
			run.Status = "awaiting_outline_approval"
			run.Result = ""
		} else {
			run.Result = published
			run.Status = "completed"
		}
		return
	}
	if run.Status != "completed" && run.Status != "awaiting_outline_approval" {
		return
	}
	if count == 0 {
		if run.Status == "awaiting_outline_approval" {
			run.Outline = m.consume(run.Outline)
		} else {
			run.Result = m.consume(run.Result)
		}
		m.mu.Lock()
		run.QuotaTruncated = m.truncated
		failed = m.failure
		m.mu.Unlock()
		if failed != nil {
			run.Status = "failed"
			run.Result = "额度结算失败，请稍后重试。"
			run.Outline = ""
		}
	}
}
func (m *outputMeter) replacement(text string) (string, bool, error) {
	if m == nil {
		return text, false, nil
	}
	result := m.consume(text)
	m.mu.Lock()
	defer m.mu.Unlock()
	return strings.TrimSpace(result), m.truncated, m.failure
}
func reserveFixed(db *store.SQLite, u auth.User, resource string, amount int, partial bool) (store.Reservation, error) {
	return db.Reserve(u.ID, u.Role == "guest", operationID(), resource, amount, partial, time.Now())
}
func finishFixed(db *store.SQLite, r store.Reservation, n int) error {
	if n > 0 {
		if err := db.Deliver(r, n); err != nil {
			_ = db.Settle(r)
			return err
		}
	}
	return db.Settle(r)
}
func quotaHTTP(w http.ResponseWriter, err error) { membershipError(w, err) }
func checkFiles(db *store.SQLite, u auth.User, n int) error {
	if db == nil || n == 0 {
		return nil
	}
	m, err := db.Membership(u.ID, u.Role == "guest", time.Now())
	if err != nil {
		return err
	}
	if m.Frozen {
		return store.ErrAccess
	}
	for _, p := range m.Plans {
		if p.Name == m.Plan && n > p.MultiFiles {
			action := "upgrade"
			if m.Plan == "guest" {
				action = "register"
			}
			return &store.QuotaError{Resource: store.PagesQuota, Reason: "multi_files", ResetAt: m.Quotas[store.PagesQuota].ResetAt, Action: action}
		}
	}
	return nil
}
