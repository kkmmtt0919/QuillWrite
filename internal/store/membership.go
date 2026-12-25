package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const (
	WritingQuota  = "writing"
	ResearchQuota = "research"
	PagesQuota    = "pages"
)

var ErrQuota = errors.New("额度不足")
var ErrAccess = errors.New("账号无权执行此操作")

type Plan struct {
	Name         string `json:"name"`
	Writing      int    `json:"writing"`
	Research     int    `json:"research"`
	Pages        int    `json:"pages"`
	MultiFiles   int    `json:"multi_files"`
	CharsPerPage int    `json:"chars_per_page"`
	MonthlyPrice int    `json:"monthly_price"`
	YearPrice    int    `json:"year_price"`
	EarlyPrice   int    `json:"early_price"`
	EarlyEnabled bool   `json:"early_enabled"`
}
type Access struct {
	Owner      string `json:"owner"`
	Role       string `json:"role"`
	TestPlan   string `json:"test_plan"`
	TestExempt bool   `json:"test_exempt"`
	Frozen     bool   `json:"frozen"`
	FirstSeen  int64  `json:"first_seen"`
	LastActive int64  `json:"last_active"`
}
type QuotaView struct {
	Limit     int   `json:"limit"`
	Used      int   `json:"used"`
	Reserved  int   `json:"reserved"`
	Remaining int   `json:"remaining"`
	ResetAt   int64 `json:"reset_at"`
}
type Membership struct {
	Plan    string               `json:"plan"`
	Role    string               `json:"role"`
	Exempt  bool                 `json:"exempt"`
	Frozen  bool                 `json:"frozen"`
	Expires int64                `json:"expires"`
	Quotas  map[string]QuotaView `json:"quotas"`
	Plans   []Plan               `json:"plans"`
}
type QuotaError struct {
	Resource string `json:"resource"`
	Reason   string `json:"reason"`
	ResetAt  int64  `json:"reset_at"`
	Action   string `json:"action"`
}

func (e *QuotaError) Error() string { return "当前权益额度不足，请查看订阅信息。" }
func quotaID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

func (s *SQLite) initMembership() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS user_access(owner TEXT PRIMARY KEY, role TEXT NOT NULL DEFAULT 'user', test_plan TEXT NOT NULL DEFAULT '', test_exempt INTEGER NOT NULL DEFAULT 0, frozen INTEGER NOT NULL DEFAULT 0, first_seen INTEGER NOT NULL, last_active INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS plans(name TEXT PRIMARY KEY, payload TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS subscriptions(id TEXT PRIMARY KEY, owner TEXT NOT NULL, source TEXT NOT NULL, starts INTEGER NOT NULL, expires INTEGER NOT NULL, revoked INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS subscriptions_owner ON subscriptions(owner,expires);
CREATE TABLE IF NOT EXISTS usage_counters(id TEXT PRIMARY KEY, owner TEXT NOT NULL, resource TEXT NOT NULL, plan TEXT NOT NULL, starts INTEGER NOT NULL, ends INTEGER NOT NULL, used INTEGER NOT NULL DEFAULT 0, reserved INTEGER NOT NULL DEFAULT 0, adjustment INTEGER NOT NULL DEFAULT 0, scope TEXT NOT NULL DEFAULT 'live');
CREATE INDEX IF NOT EXISTS usage_counters_owner ON usage_counters(owner,resource,starts);
CREATE TABLE IF NOT EXISTS usage_logs(operation TEXT NOT NULL, resource TEXT NOT NULL, owner TEXT NOT NULL, counter_id TEXT NOT NULL, amount INTEGER NOT NULL, delivered INTEGER NOT NULL DEFAULT 0, state TEXT NOT NULL, created INTEGER NOT NULL, updated INTEGER NOT NULL, PRIMARY KEY(operation,resource));
CREATE INDEX IF NOT EXISTS usage_logs_owner ON usage_logs(owner,created);
CREATE TABLE IF NOT EXISTS membership_audit(id TEXT PRIMARY KEY, actor TEXT NOT NULL, target TEXT NOT NULL, action TEXT NOT NULL, at INTEGER NOT NULL, before_value TEXT NOT NULL, after_value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS usage_costs(operation TEXT NOT NULL, category TEXT NOT NULL, owner TEXT NOT NULL, quantity INTEGER NOT NULL, cost_microyuan INTEGER, at INTEGER NOT NULL, PRIMARY KEY(operation,category));
CREATE TABLE IF NOT EXISTS admin_directory(owner TEXT PRIMARY KEY, username TEXT NOT NULL, nickname TEXT NOT NULL, auth_role TEXT NOT NULL, registered_at INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS admin_directory_registered ON admin_directory(registered_at,auth_role);
CREATE TABLE IF NOT EXISTS admin_activity(owner TEXT NOT NULL, day INTEGER NOT NULL, PRIMARY KEY(owner,day));
CREATE INDEX IF NOT EXISTS admin_activity_day ON admin_activity(day,owner);
CREATE TABLE IF NOT EXISTS admin_metadata(key TEXT PRIMARY KEY, value INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS feedback_resolution(id TEXT PRIMARY KEY REFERENCES feedback(id), status TEXT NOT NULL, actor TEXT NOT NULL, updated_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS feedback_created_julian ON feedback(julianday(created_at));
CREATE INDEX IF NOT EXISTS usage_logs_created ON usage_logs(created,owner);
CREATE INDEX IF NOT EXISTS usage_costs_at ON usage_costs(at,owner);
CREATE INDEX IF NOT EXISTS membership_audit_at ON membership_audit(at);
`)
	if err != nil {
		return err
	}
	if _, err = s.db.Exec("INSERT OR IGNORE INTO admin_metadata(key,value) VALUES('activity_start',?)", time.Now().Unix()); err != nil {
		return err
	}
	rows, err := s.db.Query("SELECT scope FROM usage_counters LIMIT 0")
	if err != nil {
		if _, err = s.db.Exec("ALTER TABLE usage_counters ADD COLUMN scope TEXT NOT NULL DEFAULT 'live'"); err != nil {
			return err
		}
	} else {
		rows.Close()
	}
	defaults := []Plan{
		{Name: "guest", Writing: 2000, Research: 1, Pages: 0, MultiFiles: 0, CharsPerPage: 1000},
		{Name: "free", Writing: 10000, Research: 5, Pages: 10, MultiFiles: 2, CharsPerPage: 1000},
		{Name: "pro", Writing: 300000, Research: 100, Pages: 300, MultiFiles: 5, CharsPerPage: 1000, MonthlyPrice: 29, YearPrice: 238, EarlyPrice: 168},
		{Name: "admin", Writing: 300000, Research: 100, Pages: 300, MultiFiles: 5, CharsPerPage: 1000},
	}
	for _, p := range defaults {
		b, _ := json.Marshal(p)
		if _, err = s.db.Exec("INSERT OR IGNORE INTO plans(name,payload) VALUES(?,?)", p.Name, string(b)); err != nil {
			return err
		}
	}
	return nil
}
func (s *SQLite) RecoverMembership() error {
	// A previous process cannot continue its work. Charge only text already published.
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.Query("SELECT operation,resource,counter_id,amount,delivered FROM usage_logs WHERE state='reserved'")
	if err != nil {
		return err
	}
	type pending struct {
		op, res, cid      string
		amount, delivered int
	}
	var all []pending
	for rows.Next() {
		var p pending
		if err = rows.Scan(&p.op, &p.res, &p.cid, &p.amount, &p.delivered); err != nil {
			rows.Close()
			return err
		}
		all = append(all, p)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, p := range all {
		if _, err = tx.Exec("UPDATE usage_counters SET reserved=reserved-?,used=used+? WHERE id=?", p.amount, p.delivered, p.cid); err != nil {
			return err
		}
		if _, err = tx.Exec("UPDATE usage_logs SET state='recovered',updated=? WHERE operation=? AND resource=?", time.Now().Unix(), p.op, p.res); err != nil {
			return err
		}
	}
	return tx.Commit()
}
func (s *SQLite) TouchAccess(owner string, now time.Time) error {
	if owner == "" {
		return ErrAccess
	}
	_, err := s.db.Exec(`INSERT INTO user_access(owner,first_seen,last_active) VALUES(?,?,?) ON CONFLICT(owner) DO UPDATE SET last_active=excluded.last_active WHERE last_active<excluded.last_active-60`, owner, now.Unix(), now.Unix())
	if err != nil {
		return err
	}
	n := now.In(beijing)
	day := time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, beijing).Unix()
	_, err = s.db.Exec("INSERT OR IGNORE INTO admin_activity(owner,day) VALUES(?,?)", owner, day)
	return err
}
func (s *SQLite) EnsureAccess(owner string, now time.Time) error {
	_, err := s.db.Exec("INSERT OR IGNORE INTO user_access(owner,first_seen,last_active) VALUES(?,?,0)", owner, now.Unix())
	return err
}
func scanAccess(row *sql.Row, owner string) (Access, error) {
	a := Access{Owner: owner}
	err := row.Scan(&a.Role, &a.TestPlan, &a.TestExempt, &a.Frozen, &a.FirstSeen, &a.LastActive)
	return a, err
}
func accessTx(tx *sql.Tx, owner string, now int64) (Access, error) {
	if owner == "" {
		return Access{}, ErrAccess
	}
	if _, err := tx.Exec("INSERT OR IGNORE INTO user_access(owner,first_seen,last_active) VALUES(?,?,?)", owner, now, now); err != nil {
		return Access{}, err
	}
	return scanAccess(tx.QueryRow("SELECT role,test_plan,test_exempt,frozen,first_seen,last_active FROM user_access WHERE owner=?", owner), owner)
}
func (s *SQLite) Access(owner string) (Access, error) {
	return scanAccess(s.db.QueryRow("SELECT role,test_plan,test_exempt,frozen,first_seen,last_active FROM user_access WHERE owner=?", owner), owner)
}
func planTx(tx *sql.Tx, name string) (Plan, error) {
	var p Plan
	var raw string
	err := tx.QueryRow("SELECT payload FROM plans WHERE name=?", name).Scan(&raw)
	if err == nil {
		err = json.Unmarshal([]byte(raw), &p)
	}
	return p, err
}

var beijing = time.FixedZone("CST", 8*3600)

func monthBoundary(anchor time.Time, months int) time.Time {
	a := anchor.In(beijing)
	first := time.Date(a.Year(), a.Month()+time.Month(months), 1, a.Hour(), a.Minute(), a.Second(), 0, beijing)
	last := time.Date(first.Year(), first.Month()+1, 0, 0, 0, 0, 0, beijing).Day()
	return time.Date(first.Year(), first.Month(), min(a.Day(), last), a.Hour(), a.Minute(), a.Second(), 0, beijing)
}
func period(now time.Time, plan string, anchor int64) (int64, int64) {
	n := now.In(beijing)
	if plan == "guest" {
		return 0, 0
	}
	if plan != "pro" || anchor <= 0 {
		start := time.Date(n.Year(), n.Month(), 1, 0, 0, 0, 0, beijing)
		return start.Unix(), start.AddDate(0, 1, 0).Unix()
	}
	a := time.Unix(anchor, 0).In(beijing)
	months := (n.Year()-a.Year())*12 + int(n.Month()-a.Month())
	if months < 0 {
		months = 0
	}
	for months > 0 && monthBoundary(a, months).After(n) {
		months--
	}
	for !monthBoundary(a, months+1).After(n) {
		months++
	}
	return monthBoundary(a, months).Unix(), monthBoundary(a, months+1).Unix()
}
func effectiveTx(tx *sql.Tx, a Access, guest bool, now int64) (string, int64, int64, error) {
	if a.TestPlan != "" {
		if a.TestPlan == "pro" {
			return "pro", now - now%86400, 0, nil
		}
		return a.TestPlan, 0, 0, nil
	}
	if guest {
		return "guest", 0, 0, nil
	}
	var start, expires int64
	err := tx.QueryRow("SELECT starts,expires FROM subscriptions WHERE owner=? AND revoked=0 AND starts<=? AND expires>? ORDER BY expires DESC LIMIT 1", a.Owner, now, now).Scan(&start, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return "free", 0, 0, nil
	}
	return "pro", start, expires, err
}

// A change of plan carries consumption forward while the previous period overlaps.
// This also prevents repeated manual grants or revocations from refilling the same month.
func counterTx(tx *sql.Tx, owner, resource, plan, scope string, start, end, now int64) (string, int, int, int, error) {
	var id, oldPlan string
	var oldStart, oldEnd int64
	var used, reserved, adjust int
	err := tx.QueryRow("SELECT id,plan,starts,ends,used,reserved,adjustment FROM usage_counters WHERE owner=? AND resource=? AND scope=? ORDER BY rowid DESC LIMIT 1", owner, resource, scope).Scan(&id, &oldPlan, &oldStart, &oldEnd, &used, &reserved, &adjust)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", 0, 0, 0, err
	}
	if err == nil && oldPlan == plan && oldStart == start && oldEnd == end {
		return id, used, reserved, adjust, nil
	}
	carry, held, adj := 0, 0, 0
	if err == nil && (oldEnd == 0 || oldEnd > now || (oldPlan != plan && (end == 0 || (oldEnd > start && oldStart < end)))) {
		carry, held, adj = used, reserved, adjust
	}
	// Move outstanding reservations to the new counter when periods overlap.
	oldID := id
	id = quotaID()
	_, err = tx.Exec("INSERT INTO usage_counters(id,owner,resource,plan,starts,ends,used,reserved,adjustment,scope) VALUES(?,?,?,?,?,?,?,?,?,?)", id, owner, resource, plan, start, end, carry, held, adj, scope)
	if err != nil {
		return "", 0, 0, 0, err
	}
	if held > 0 {
		if _, err = tx.Exec("UPDATE usage_logs SET counter_id=? WHERE counter_id=? AND state='reserved'", id, oldID); err != nil {
			return "", 0, 0, 0, err
		}
		if _, err = tx.Exec("UPDATE usage_counters SET reserved=0 WHERE id=?", oldID); err != nil {
			return "", 0, 0, 0, err
		}
	}
	return id, carry, held, adj, err
}
func limitFor(p Plan, resource string) int {
	switch resource {
	case WritingQuota:
		return p.Writing
	case ResearchQuota:
		return p.Research
	case PagesQuota:
		return p.Pages
	}
	return 0
}
func accessScope(a Access) string {
	if a.TestPlan != "" {
		return "test"
	}
	return "live"
}
func (s *SQLite) Membership(owner string, guest bool, now time.Time) (Membership, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return Membership{}, err
	}
	defer tx.Rollback()
	a, err := accessTx(tx, owner, now.Unix())
	if err != nil {
		return Membership{}, err
	}
	plan, anchor, expires, err := effectiveTx(tx, a, guest, now.Unix())
	if err != nil {
		return Membership{}, err
	}
	// Test Pro has a stable monthly anchor, established when access is first seen.
	if a.TestPlan == "pro" {
		anchor = a.FirstSeen
	}
	p, err := planTx(tx, plan)
	if err != nil {
		return Membership{}, err
	}
	if a.Role == "admin" && a.TestPlan == "" {
		ap, e := planTx(tx, "admin")
		if e != nil {
			return Membership{}, e
		}
		p.Writing = ap.Writing
	}
	start, end := period(now, plan, anchor)
	m := Membership{Plan: plan, Role: a.Role, Exempt: a.TestExempt, Frozen: a.Frozen, Expires: expires, Quotas: map[string]QuotaView{}}
	for _, resource := range []string{WritingQuota, ResearchQuota, PagesQuota} {
		cid, u, r, adj, e := counterTx(tx, owner, resource, plan, accessScope(a), start, end, now.Unix())
		if e != nil {
			return Membership{}, e
		}
		var delivered int
		if e = tx.QueryRow("SELECT COALESCE(SUM(delivered),0) FROM usage_logs WHERE counter_id=? AND state='reserved'", cid).Scan(&delivered); e != nil {
			return Membership{}, e
		}
		limit := limitFor(p, resource) + adj
		remaining := max(0, limit-u-delivered)
		if a.TestExempt && limitFor(p, resource) > 0 {
			remaining = max(0, limit)
		}
		m.Quotas[resource] = QuotaView{limit, u + delivered, r - delivered, remaining, end}
	}
	for _, name := range []string{"guest", "free", "pro"} {
		p, e := planTx(tx, name)
		if e != nil {
			return Membership{}, e
		}
		m.Plans = append(m.Plans, p)
	}
	return m, tx.Commit()
}

type Reservation struct {
	Operation, Resource, Owner string
	Amount                     int
}

func (s *SQLite) Reserve(owner string, guest bool, op, resource string, amount int, partial bool, now time.Time) (Reservation, error) {
	if amount <= 0 || op == "" || (resource != WritingQuota && resource != ResearchQuota && resource != PagesQuota) {
		return Reservation{}, ErrAccess
	}
	tx, err := s.db.Begin()
	if err != nil {
		return Reservation{}, err
	}
	defer tx.Rollback()
	var existing Reservation
	var state string
	err = tx.QueryRow("SELECT owner,amount,state FROM usage_logs WHERE operation=? AND resource=?", op, resource).Scan(&existing.Owner, &existing.Amount, &state)
	if err == nil {
		if existing.Owner != owner {
			return Reservation{}, ErrAccess
		}
		existing.Operation, existing.Resource = op, resource
		return Reservation{}, fmt.Errorf("操作已处理：%s", state)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Reservation{}, err
	}
	a, err := accessTx(tx, owner, now.Unix())
	if err != nil {
		return Reservation{}, err
	}
	if a.Frozen {
		return Reservation{}, ErrAccess
	}
	plan, anchor, _, err := effectiveTx(tx, a, guest, now.Unix())
	if err != nil {
		return Reservation{}, err
	}
	if a.TestPlan == "pro" {
		anchor = a.FirstSeen
	}
	p, err := planTx(tx, plan)
	if err != nil {
		return Reservation{}, err
	}
	if a.Role == "admin" && a.TestPlan == "" {
		ap, e := planTx(tx, "admin")
		if e != nil {
			return Reservation{}, e
		}
		p.Writing = ap.Writing
	}
	start, end := period(now, plan, anchor)
	cid, u, r, adj, err := counterTx(tx, owner, resource, plan, accessScope(a), start, end, now.Unix())
	if err != nil {
		return Reservation{}, err
	}
	limit := limitFor(p, resource) + adj
	left := max(0, limit-u-r)
	if a.TestExempt && limitFor(p, resource) > 0 {
		left = amount
	}
	if left < amount {
		if partial && left > 0 {
			amount = left
		} else {
			action := "wait"
			if plan == "guest" {
				action = "register"
			} else if plan == "free" {
				action = "upgrade"
			}
			return Reservation{}, &QuotaError{resource, "exhausted", end, action}
		}
	}
	if _, err = tx.Exec("UPDATE usage_counters SET reserved=reserved+? WHERE id=?", amount, cid); err != nil {
		return Reservation{}, err
	}
	if _, err = tx.Exec("INSERT INTO usage_logs(operation,resource,owner,counter_id,amount,state,created,updated) VALUES(?,?,?,?,?,'reserved',?,?)", op, resource, owner, cid, amount, now.Unix(), now.Unix()); err != nil {
		return Reservation{}, err
	}
	if err = tx.Commit(); err != nil {
		return Reservation{}, err
	}
	return Reservation{op, resource, owner, amount}, nil
}

// Deliver persists progress before exposing it to the client.
func (s *SQLite) Deliver(r Reservation, n int) error {
	if n < 0 {
		return ErrAccess
	}
	res, err := s.db.Exec("UPDATE usage_logs SET delivered=delivered+?,updated=? WHERE operation=? AND resource=? AND owner=? AND state='reserved' AND delivered+?<=amount", n, time.Now().Unix(), r.Operation, r.Resource, r.Owner, n)
	if err != nil {
		return err
	}
	count, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return ErrAccess
	}
	return nil
}
func (s *SQLite) Settle(r Reservation) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var cid, state string
	var amount, delivered int
	err = tx.QueryRow("SELECT counter_id,amount,delivered,state FROM usage_logs WHERE operation=? AND resource=? AND owner=?", r.Operation, r.Resource, r.Owner).Scan(&cid, &amount, &delivered, &state)
	if err != nil {
		return err
	}
	if state != "reserved" {
		return nil
	}
	if _, err = tx.Exec("UPDATE usage_counters SET reserved=reserved-?,used=used+? WHERE id=?", amount, delivered, cid); err != nil {
		return err
	}
	if _, err = tx.Exec("UPDATE usage_logs SET state=?,updated=? WHERE operation=? AND resource=?", map[bool]string{true: "released", false: "settled"}[delivered == 0], time.Now().Unix(), r.Operation, r.Resource); err != nil {
		return err
	}
	return tx.Commit()
}
func (s *SQLite) RecordCost(owner, operation, category string, quantity int, cost *int64) error {
	_, err := s.db.Exec("INSERT INTO usage_costs(operation,category,owner,quantity,cost_microyuan,at) VALUES(?,?,?,?,?,?) ON CONFLICT(operation,category) DO UPDATE SET quantity=excluded.quantity,cost_microyuan=excluded.cost_microyuan", operation, category, owner, quantity, cost, time.Now().Unix())
	return err
}
