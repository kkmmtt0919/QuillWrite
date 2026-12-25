package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

type AdminChange struct {
	Guest      bool   `json:"-"`
	Action     string `json:"action"`
	Target     string `json:"target"`
	Months     int    `json:"months"`
	Resource   string `json:"resource"`
	Amount     int    `json:"amount"`
	Frozen     bool   `json:"frozen"`
	TestPlan   string `json:"test_plan"`
	TestExempt bool   `json:"test_exempt"`
	Plan       *Plan  `json:"plan"`
}

func jsonString(v any) string { b, _ := json.Marshal(v); return string(b) }
func auditTx(tx *sql.Tx, actor, target, action string, before, after any, now int64) error {
	_, err := tx.Exec("INSERT INTO membership_audit VALUES(?,?,?,?,?,?,?)", quotaID(), actor, target, action, now, jsonString(before), jsonString(after))
	return err
}

// GrantAdmin is an explicit local operator action. It never infers authority from a username.
func (s *SQLite) GrantAdmin(owner string, now time.Time) error {
	if owner == "" {
		return ErrAccess
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	a, err := accessTx(tx, owner, now.Unix())
	if err != nil {
		return err
	}
	if a.Role == "admin" {
		return nil
	}
	if _, err = tx.Exec("UPDATE user_access SET role='admin' WHERE owner=?", owner); err != nil {
		return err
	}
	after := a
	after.Role = "admin"
	if err = auditTx(tx, "local-operator", owner, "grant_admin", a, after, now.Unix()); err != nil {
		return err
	}
	return tx.Commit()
}
func (s *SQLite) AdminChange(actor string, c AdminChange, now time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	admin, err := accessTx(tx, actor, now.Unix())
	if err != nil || admin.Role != "admin" || admin.Frozen {
		return ErrAccess
	}
	if c.Target == "" && c.Action != "plan" {
		return ErrAccess
	}
	var before, after any
	switch c.Action {
	case "plan":
		if c.Plan == nil {
			return ErrAccess
		}
		p := *c.Plan
		if p.Name != "guest" && p.Name != "free" && p.Name != "pro" && p.Name != "admin" {
			return ErrAccess
		}
		if p.Writing < 1 || p.Writing > 100000000 || p.Research < 0 || p.Research > 1000000 || p.Pages < 0 || p.Pages > 10000000 || p.MultiFiles < 0 || p.MultiFiles > 5 || p.CharsPerPage < 1 || p.CharsPerPage > 1000000 || p.MonthlyPrice < 0 || p.YearPrice < 0 || p.EarlyPrice < 0 {
			return ErrAccess
		}
		before, err = planTx(tx, p.Name)
		if err != nil {
			return err
		}
		after = p
		_, err = tx.Exec("UPDATE plans SET payload=? WHERE name=?", jsonString(p), p.Name)
		c.Target = p.Name
	case "grant", "revoke", "freeze", "test":
		if c.Action == "grant" && c.Guest {
			return ErrAccess
		}
		a, e := accessTx(tx, c.Target, now.Unix())
		if e != nil {
			return e
		}
		before = a
		if c.Action == "freeze" {
			if c.Target == actor && c.Frozen {
				return ErrAccess
			}
			_, err = tx.Exec("UPDATE user_access SET frozen=? WHERE owner=?", c.Frozen, c.Target)
			a.Frozen = c.Frozen
			after = a
		} else if c.Action == "test" {
			if c.TestPlan != "" && c.TestPlan != "guest" && c.TestPlan != "free" && c.TestPlan != "pro" {
				return ErrAccess
			}
			if c.TestExempt && c.TestPlan == "" {
				return ErrAccess
			}
			_, err = tx.Exec("UPDATE user_access SET test_plan=?,test_exempt=? WHERE owner=?", c.TestPlan, c.TestExempt, c.Target)
			a.TestPlan, a.TestExempt = c.TestPlan, c.TestExempt
			after = a
		} else {
			var start, expiry int64
			e = tx.QueryRow("SELECT starts,expires FROM subscriptions WHERE owner=? AND revoked=0 AND starts<=? AND expires>? ORDER BY expires DESC LIMIT 1", c.Target, now.Unix(), now.Unix()).Scan(&start, &expiry)
			if e != nil && !errors.Is(e, sql.ErrNoRows) {
				return e
			}
			before = map[string]int64{"starts": start, "expires": expiry}
			if c.Action == "revoke" {
				_, err = tx.Exec("UPDATE subscriptions SET revoked=1 WHERE owner=? AND revoked=0", c.Target)
				after = map[string]int64{"starts": 0, "expires": 0}
			} else {
				if c.Months < 1 || c.Months > 120 {
					return ErrAccess
				}
				if start == 0 {
					start = now.Unix()
					expiry = monthBoundary(now, c.Months).Unix()
				} else {
					anchor := time.Unix(start, 0).In(beijing)
					exp := time.Unix(expiry, 0).In(beijing)
					months := (exp.Year()-anchor.Year())*12 + int(exp.Month()-anchor.Month())
					expiry = monthBoundary(anchor, months+c.Months).Unix()
				}
				_, err = tx.Exec("INSERT INTO subscriptions(id,owner,source,starts,expires) VALUES(?,?,'manual',?,?)", quotaID(), c.Target, start, expiry)
				after = map[string]int64{"starts": start, "expires": expiry}
			}
		}
	case "adjust":
		if c.Amount <= 0 || c.Amount > 100000000 || (c.Resource != WritingQuota && c.Resource != ResearchQuota && c.Resource != PagesQuota) {
			return ErrAccess
		}
		var id string
		var plan string
		var start, end int64
		// Initialize the current cycle using the account's real role and subscription.
		a, e := accessTx(tx, c.Target, now.Unix())
		if e != nil {
			return e
		}
		plan, anchor, _, e := effectiveTx(tx, a, c.Guest, now.Unix())
		if e != nil {
			return e
		}
		if a.TestPlan == "pro" {
			anchor = a.FirstSeen
		}
		start, end = period(now, plan, anchor)
		var used, held, adj int
		id, used, held, adj, e = counterTx(tx, c.Target, c.Resource, plan, accessScope(a), start, end, now.Unix())
		if e != nil {
			return e
		}
		before = map[string]int{"adjustment": adj, "used": used, "reserved": held}
		_, err = tx.Exec("UPDATE usage_counters SET adjustment=adjustment+? WHERE id=?", c.Amount, id)
		after = map[string]int{"adjustment": adj + c.Amount, "used": used, "reserved": held}
	default:
		return ErrAccess
	}
	if err != nil {
		return err
	}
	if err = auditTx(tx, actor, c.Target, c.Action, before, after, now.Unix()); err != nil {
		return err
	}
	return tx.Commit()
}
