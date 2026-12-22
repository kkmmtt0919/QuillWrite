package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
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

type AccountUsage struct {
	Access
	Logs  []map[string]any `json:"logs"`
	Costs []map[string]any `json:"costs"`
}

func (s *SQLite) AdminAccount(owner string) (AccountUsage, error) {
	a, err := s.Access(owner)
	if err != nil {
		return AccountUsage{}, err
	}
	out := AccountUsage{Access: a, Logs: []map[string]any{}, Costs: []map[string]any{}}
	rows, err := s.db.Query("SELECT operation,resource,amount,delivered,state,created FROM usage_logs WHERE owner=? ORDER BY created DESC LIMIT 100", owner)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var op, res, state string
		var amount, delivered int
		var at int64
		if err = rows.Scan(&op, &res, &amount, &delivered, &state, &at); err != nil {
			rows.Close()
			return out, err
		}
		out.Logs = append(out.Logs, map[string]any{"operation": op, "resource": res, "amount": amount, "delivered": delivered, "state": state, "at": at})
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return out, err
	}
	rows, err = s.db.Query("SELECT category,SUM(quantity),SUM(cost_microyuan),COUNT(*)-COUNT(cost_microyuan) FROM usage_costs WHERE owner=? GROUP BY category", owner)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var category string
		var quantity, unknown int
		var cost sql.NullInt64
		if err = rows.Scan(&category, &quantity, &cost, &unknown); err != nil {
			return out, err
		}
		var val any
		if cost.Valid {
			val = cost.Int64
		}
		out.Costs = append(out.Costs, map[string]any{"category": category, "quantity": quantity, "cost_microyuan": val, "unknown": unknown})
	}
	return out, rows.Err()
}
func (s *SQLite) AdminStats(now time.Time) (map[string]any, error) {
	out := map[string]any{}
	for key, query := range map[string]string{
		"registered": "SELECT COUNT(*) FROM user_access",
		"active_30d": "SELECT COUNT(*) FROM user_access WHERE last_active>?",
		"manual_pro": "SELECT COUNT(DISTINCT owner) FROM subscriptions WHERE source='manual' AND revoked=0 AND starts<=? AND expires>?",
	} {
		args := []any{}
		if key == "active_30d" {
			args = append(args, now.AddDate(0, 0, -30).Unix())
		}
		if key == "manual_pro" {
			args = append(args, now.Unix(), now.Unix())
		}
		var n int
		if err := s.db.QueryRow(query, args...).Scan(&n); err != nil {
			return nil, err
		}
		out[key] = n
	}
	rows, err := s.db.Query("SELECT category,SUM(quantity),SUM(cost_microyuan),COUNT(*)-COUNT(cost_microyuan) FROM usage_costs GROUP BY category")
	if err != nil {
		return nil, err
	}
	costs := []map[string]any{}
	for rows.Next() {
		var cat string
		var qty, unknown int
		var cost sql.NullInt64
		if err = rows.Scan(&cat, &qty, &cost, &unknown); err != nil {
			rows.Close()
			return nil, err
		}
		var val any
		if cost.Valid {
			val = cost.Int64
		}
		costs = append(costs, map[string]any{"category": cat, "quantity": qty, "cost_microyuan": val, "unknown": unknown})
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	out["costs"] = costs
	return out, nil
}
func (s *SQLite) AdminLists() (map[string]any, error) {
	out := map[string]any{}
	queries := map[string]string{
		"accounts": "SELECT owner,role,test_plan,test_exempt,frozen,first_seen,last_active FROM user_access ORDER BY last_active DESC LIMIT 1000",
		"feedback": "SELECT id,owner_id,kind,description,created_at FROM feedback ORDER BY created_at DESC LIMIT 200",
		"audit":    "SELECT actor,target,action,at,before_value,after_value FROM membership_audit ORDER BY rowid DESC LIMIT 200",
		"plans":    "SELECT name,payload FROM plans ORDER BY name",
	}
	for key, q := range queries {
		rows, err := s.db.Query(q)
		if err != nil {
			return nil, err
		}
		cols, err := rows.Columns()
		if err != nil {
			rows.Close()
			return nil, err
		}
		list := []map[string]any{}
		for rows.Next() {
			values := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range values {
				ptrs[i] = &values[i]
			}
			if err = rows.Scan(ptrs...); err != nil {
				rows.Close()
				return nil, err
			}
			item := map[string]any{}
			for i, k := range cols {
				if k == "payload" {
					var p Plan
					if e := json.Unmarshal([]byte(fmt.Sprint(values[i])), &p); e != nil {
						rows.Close()
						return nil, e
					}
					item[k] = p
				} else {
					item[k] = values[i]
				}
			}
			list = append(list, item)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
		out[key] = list
	}
	return out, nil
}
