package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func membershipDB(t *testing.T) *SQLite {
	t.Helper()
	s, err := OpenSQLite(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}
func testMoment(day int) time.Time { return time.Date(2028, time.January, day, 10, 30, 0, 0, beijing) }
func mustMembership(t *testing.T, s *SQLite, id string, guest bool, now time.Time) Membership {
	t.Helper()
	m, e := s.Membership(id, guest, now)
	if e != nil {
		t.Fatal(e)
	}
	return m
}
func mustChange(t *testing.T, s *SQLite, c AdminChange, now time.Time) {
	t.Helper()
	if e := s.AdminChange("operator", c, now); e != nil {
		t.Fatal(e)
	}
}
func TestMembershipMigrationAndPeriods(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	// Create a pre-membership database without invoking the current migrations.
	legacy, e := sql.Open("sqlite", path)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = legacy.Exec(`CREATE TABLE app_state (id INTEGER PRIMARY KEY, next_run_id INTEGER NOT NULL, next_conversation_id INTEGER NOT NULL);
CREATE TABLE user_memories (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, kind TEXT NOT NULL, scope TEXT NOT NULL, name TEXT NOT NULL, value TEXT NOT NULL, source_conversation_id TEXT NOT NULL DEFAULT '', source_message_id TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, updated_at TEXT NOT NULL, UNIQUE(owner_id,kind,scope,name));
CREATE TABLE material_refs (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, conversation_id TEXT NOT NULL, content_hash TEXT NOT NULL, name TEXT NOT NULL, format TEXT NOT NULL, pages INTEGER NOT NULL, characters INTEGER NOT NULL, body TEXT NOT NULL, expires INTEGER NOT NULL);
INSERT INTO app_state VALUES(1,9,4);
INSERT INTO user_memories VALUES('m','u','preference','global','name','value','','','a','a');
PRAGMA user_version=5;`); e != nil {
		t.Fatal(e)
	}
	legacy.Close()
	var s *SQLite
	for i := 0; i < 2; i++ {
		s, e = OpenSQLite(path)
		if e != nil {
			t.Fatal(e)
		}
		var n int
		if e = s.db.QueryRow("SELECT COUNT(*) FROM user_memories WHERE owner_id='u'").Scan(&n); e != nil || n != 1 {
			t.Fatalf("legacy rows %d %v", n, e)
		}
		if e = s.db.QueryRow("SELECT COUNT(size_bytes) FROM material_refs").Scan(&n); e != nil {
			t.Fatal(e)
		}
		if e = s.db.QueryRow("PRAGMA user_version").Scan(&n); e != nil || n != 6 {
			t.Fatalf("schema version %d %v", n, e)
		}
		if e = s.RecoverMembership(); e != nil {
			t.Fatal(e)
		}
		s.Close()
	}
	anchor := time.Date(2028, time.January, 31, 10, 30, 0, 0, beijing)
	start, end := period(time.Date(2028, time.February, 29, 11, 0, 0, 0, beijing), "pro", anchor.Unix())
	if time.Unix(start, 0).In(beijing).Day() != 29 || time.Unix(end, 0).In(beijing).Day() != 31 {
		t.Fatalf("short month %v %v", time.Unix(start, 0), time.Unix(end, 0))
	}
	start, end = period(time.Date(2028, time.March, 1, 0, 0, 0, 0, beijing), "free", 0)
	if time.Unix(start, 0).In(beijing).Day() != 1 || time.Unix(end, 0).In(beijing).Month() != time.April {
		t.Fatal("free calendar")
	}
}
func TestMembershipAtomicReservationAndRecovery(t *testing.T) {
	s := membershipDB(t)
	now := testMoment(2)
	if e := s.GrantAdmin("operator", now); e != nil {
		t.Fatal(e)
	}
	m := mustMembership(t, s, "u", false, now)
	p := m.Plans[1]
	p.Writing = 1
	mustChange(t, s, AdminChange{Action: "plan", Plan: &p}, now)
	var wg sync.WaitGroup
	results := make(chan Reservation, 2)
	errs := make(chan error, 2)
	for _, op := range []string{"a", "b"} {
		wg.Add(1)
		go func(op string) {
			defer wg.Done()
			r, e := s.Reserve("u", false, op, WritingQuota, 1, false, now)
			if e != nil {
				errs <- e
			} else {
				results <- r
			}
		}(op)
	}
	wg.Wait()
	close(results)
	close(errs)
	if len(results) != 1 || len(errs) != 1 {
		t.Fatalf("success=%d errors=%d", len(results), len(errs))
	}
	var q *QuotaError
	if !errors.As(<-errs, &q) || q.Resource != WritingQuota {
		t.Fatal("expected quota error")
	}
	r := <-results
	if _, e := s.Reserve("u", false, r.Operation, WritingQuota, 1, false, now); e == nil {
		t.Fatal("duplicate accepted")
	}
	if e := s.Deliver(r, 1); e != nil {
		t.Fatal(e)
	}
	m = mustMembership(t, s, "u", false, now)
	if m.Quotas[WritingQuota].Used != 1 || m.Quotas[WritingQuota].Remaining != 0 {
		t.Fatal(m.Quotas)
	}
	if e := s.RecoverMembership(); e != nil {
		t.Fatal(e)
	}
	if e := s.Settle(r); e != nil {
		t.Fatal(e)
	}
	m = mustMembership(t, s, "u", false, now)
	if m.Quotas[WritingQuota].Used != 1 || m.Quotas[WritingQuota].Reserved != 0 {
		t.Fatal(m.Quotas)
	}
}
func TestMembershipIdentityTransitionsAndAdmin(t *testing.T) {
	s := membershipDB(t)
	now := testMoment(5)
	if e := s.GrantAdmin("operator", now); e != nil {
		t.Fatal(e)
	}
	if e := s.AdminChange("operator", AdminChange{Action: "grant", Target: "guest", Guest: true, Months: 1}, now); !errors.Is(e, ErrAccess) {
		t.Fatal("guest should not receive a subscription", e)
	}
	r, e := s.Reserve("u", true, "guest", WritingQuota, 100, false, now)
	if e != nil {
		t.Fatal(e)
	}
	if e = s.Deliver(r, 100); e != nil {
		t.Fatal(e)
	}
	if e = s.Settle(r); e != nil {
		t.Fatal(e)
	}
	m := mustMembership(t, s, "u", false, now)
	if m.Plan != "free" || m.Quotas[WritingQuota].Used != 100 {
		t.Fatal(m)
	}
	mustChange(t, s, AdminChange{Action: "grant", Target: "u", Months: 12}, now)
	m = mustMembership(t, s, "u", false, now)
	if m.Plan != "pro" || m.Quotas[WritingQuota].Used != 100 || m.Expires == 0 {
		t.Fatal(m)
	}
	if e := s.AdminChange("u", AdminChange{Action: "freeze", Target: "operator", Frozen: true}, now); !errors.Is(e, ErrAccess) {
		t.Fatal(e)
	}
	mustChange(t, s, AdminChange{Action: "test", Target: "u", TestPlan: "pro", TestExempt: true}, now)
	r, e = s.Reserve("u", false, "test", WritingQuota, 20000, false, now)
	if e != nil {
		t.Fatal(e)
	}
	if e = s.Deliver(r, 20000); e != nil {
		t.Fatal(e)
	}
	if e = s.Settle(r); e != nil {
		t.Fatal(e)
	}
	mustChange(t, s, AdminChange{Action: "test", Target: "u"}, now)
	m = mustMembership(t, s, "u", false, now)
	if m.Role != "user" || m.Quotas[WritingQuota].Used != 100 {
		t.Fatal(m)
	}
	mustChange(t, s, AdminChange{Action: "revoke", Target: "u"}, now)
	m = mustMembership(t, s, "u", false, now)
	if m.Plan != "free" || m.Quotas[WritingQuota].Used != 100 {
		t.Fatal(m)
	}
	mustChange(t, s, AdminChange{Action: "adjust", Target: "u", Resource: WritingQuota, Amount: 20}, now)
	m = mustMembership(t, s, "u", false, now)
	if m.Quotas[WritingQuota].Limit != 10020 {
		t.Fatal(m)
	}
	mustChange(t, s, AdminChange{Action: "freeze", Target: "u", Frozen: true}, now)
	if _, e = s.Reserve("u", false, "frozen", WritingQuota, 1, false, now); !errors.Is(e, ErrAccess) {
		t.Fatal(e)
	}
	mustChange(t, s, AdminChange{Action: "freeze", Target: "u", Frozen: false}, now)
	mustChange(t, s, AdminChange{Action: "grant", Target: "u", Months: 1}, now)
	m = mustMembership(t, s, "u", false, now.AddDate(0, 1, 1))
	if m.Plan != "free" {
		t.Fatal(m)
	}
	if e := s.RecordCost("u", "op", "model_tokens", 42, nil); e != nil {
		t.Fatal(e)
	}
	stats, e := s.AdminStats(now)
	if e != nil || stats["manual_pro"] != 1 {
		t.Fatal(stats, e)
	}
	lists, e := s.AdminLists()
	if e != nil || len(lists["audit"].([]map[string]any)) < 5 {
		t.Fatal(lists, e)
	}
}
func TestMembershipPendingAcrossUpgrade(t *testing.T) {
	s := membershipDB(t)
	now := testMoment(8)
	if e := s.GrantAdmin("operator", now); e != nil {
		t.Fatal(e)
	}
	r, e := s.Reserve("u", false, "pending", WritingQuota, 500, false, now)
	if e != nil {
		t.Fatal(e)
	}
	mustChange(t, s, AdminChange{Action: "grant", Target: "u", Months: 1}, now)
	m := mustMembership(t, s, "u", false, now)
	if m.Quotas[WritingQuota].Reserved != 500 || m.Quotas[WritingQuota].Remaining != 300000 {
		t.Fatal(m.Quotas)
	}
	if e = s.Deliver(r, 250); e != nil {
		t.Fatal(e)
	}
	if e = s.Settle(r); e != nil {
		t.Fatal(e)
	}
	m = mustMembership(t, s, "u", false, now)
	if m.Quotas[WritingQuota].Used != 250 || m.Quotas[WritingQuota].Reserved != 0 {
		t.Fatal(m.Quotas)
	}
}
