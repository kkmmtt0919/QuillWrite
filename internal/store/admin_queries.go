package store

import (
	"database/sql"
	"encoding/json"
	"strings"
	"time"
)

type DirectoryEntry struct {
	ID, Username, Nickname, Role string
	RegisteredAt                 int64
}

// SyncAdminDirectory mirrors public identities, including accounts with no usage.
func (s *SQLite) SyncAdminDirectory(users []DirectoryEntry, now time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`INSERT INTO admin_directory(owner,username,nickname,auth_role,registered_at) VALUES(?,?,?,?,?)
ON CONFLICT(owner) DO UPDATE SET username=excluded.username,nickname=excluded.nickname,auth_role=excluded.auth_role,registered_at=excluded.registered_at`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	access, err := tx.Prepare("INSERT OR IGNORE INTO user_access(owner,first_seen,last_active) VALUES(?,?,0)")
	if err != nil {
		return err
	}
	defer access.Close()
	for _, u := range users {
		if _, err = stmt.Exec(u.ID, u.Username, u.Nickname, u.Role, u.RegisteredAt); err != nil {
			return err
		}
		first := u.RegisteredAt
		if first == 0 {
			first = now.Unix()
		}
		if _, err = access.Exec(u.ID, first); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type AdminQuery struct {
	Page, Size                                                      int
	Search, Plan, Status, Sort, Owner, Resource, Kind, MemberStatus string
	From, To                                                        int64
	Active                                                          bool
}
type AdminPage struct {
	Items []map[string]any `json:"items"`
	Total int              `json:"total"`
	Page  int              `json:"page"`
	Size  int              `json:"size"`
}

func readMaps(rows *sql.Rows) ([]map[string]any, error) {
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	for rows.Next() {
		values, ptrs := make([]any, len(cols)), make([]any, len(cols))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err = rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		m := map[string]any{}
		for i, k := range cols {
			if b, ok := values[i].([]byte); ok {
				m[k] = string(b)
			} else {
				m[k] = values[i]
			}
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
func (s *SQLite) adminPage(base string, args []any, where []string, order string, q AdminQuery) (AdminPage, error) {
	if q.Page < 1 {
		q.Page = 1
	}
	if q.Page > 100000000 {
		q.Page = 100000000
	}
	if q.Size != 20 && q.Size != 50 && q.Size != 100 {
		q.Size = 20
	}
	filter := ""
	if len(where) > 0 {
		filter = " WHERE " + strings.Join(where, " AND ")
	}
	from := " FROM (" + base + ") AS result" + filter
	out := AdminPage{Page: q.Page, Size: q.Size, Items: []map[string]any{}}
	if err := s.db.QueryRow("SELECT COUNT(*)"+from, args...).Scan(&out.Total); err != nil {
		return out, err
	}
	params := append(append([]any{}, args...), q.Size, (q.Page-1)*q.Size)
	rows, err := s.db.Query("SELECT *"+from+" ORDER BY "+order+" LIMIT ? OFFSET ?", params...)
	if err != nil {
		return out, err
	}
	out.Items, err = readMaps(rows)
	return out, err
}
func addFilter(where *[]string, args *[]any, clause string, values ...any) {
	*where = append(*where, clause)
	*args = append(*args, values...)
}
func (s *SQLite) AdminUsers(q AdminQuery, now time.Time, members bool) (AdminPage, error) {
	base := `SELECT d.owner,d.username,d.nickname,d.auth_role,d.registered_at,a.role,a.test_plan,a.test_exempt,a.frozen,a.last_active,
CASE WHEN d.auth_role='guest' THEN 'guest' WHEN EXISTS(SELECT 1 FROM subscriptions s WHERE s.owner=d.owner AND s.revoked=0 AND s.starts<=? AND s.expires>?) THEN 'pro' ELSE 'free' END AS plan,
COALESCE((SELECT MAX(s.expires) FROM subscriptions s WHERE s.owner=d.owner AND s.revoked=0 AND s.starts<=? AND s.expires>?),
 (SELECT MAX(s.expires) FROM subscriptions s WHERE s.owner=d.owner),0) AS expires,
CASE WHEN EXISTS(SELECT 1 FROM subscriptions s WHERE s.owner=d.owner AND s.revoked=0 AND s.starts<=? AND s.expires>?) THEN 'active'
 WHEN EXISTS(SELECT 1 FROM subscriptions s WHERE s.owner=d.owner AND s.revoked=0 AND s.expires<=?) THEN 'expired'
 WHEN EXISTS(SELECT 1 FROM subscriptions s WHERE s.owner=d.owner AND s.revoked=0) THEN 'scheduled'
 WHEN EXISTS(SELECT 1 FROM subscriptions s WHERE s.owner=d.owner AND s.revoked=1) THEN 'revoked'
 ELSE 'none' END AS subscription_status
FROM admin_directory d JOIN user_access a ON a.owner=d.owner`
	args := []any{now.Unix(), now.Unix(), now.Unix(), now.Unix(), now.Unix(), now.Unix(), now.Unix()}
	where := []string{}
	if q.Search != "" {
		v := strings.ToLower(q.Search)
		addFilter(&where, &args, "(instr(lower(username),?)>0 OR instr(lower(nickname),?)>0 OR instr(lower(owner),?)>0)", v, v, v)
	}
	if members {
		addFilter(&where, &args, "subscription_status!='none'")
		if q.MemberStatus == "active" || q.MemberStatus == "expired" || q.MemberStatus == "revoked" || q.MemberStatus == "scheduled" {
			addFilter(&where, &args, "subscription_status=?", q.MemberStatus)
		}
	} else if q.Plan == "registered" {
		addFilter(&where, &args, "auth_role!='guest'")
	} else if q.Plan != "" {
		addFilter(&where, &args, "plan=?", q.Plan)
	}
	if q.Active {
		addFilter(&where, &args, "EXISTS(SELECT 1 FROM admin_activity x WHERE x.owner=result.owner AND x.day>=? AND x.day<?)", q.From, q.To)
	}
	if q.Status == "frozen" {
		addFilter(&where, &args, "frozen=1")
	} else if q.Status == "normal" {
		addFilter(&where, &args, "frozen=0")
	}
	order := "last_active DESC,owner ASC"
	switch q.Sort {
	case "name":
		order = "username COLLATE NOCASE ASC,owner ASC"
	case "newest":
		order = "registered_at DESC,owner ASC"
	case "expiry":
		order = "expires ASC,owner ASC"
	}
	return s.adminPage(base, args, where, order, q)
}
func (s *SQLite) AdminUsage(q AdminQuery) (AdminPage, error) {
	base := `SELECT 'q:'||l.operation||':'||l.resource AS id,l.owner,COALESCE(d.username,'') AS username,l.resource,l.amount,l.delivered,l.state,l.created AS at,'quota' AS kind,NULL AS cost_microyuan
FROM usage_logs l LEFT JOIN admin_directory d ON d.owner=l.owner
UNION ALL
SELECT 'c:'||c.operation||':'||c.category,c.owner,COALESCE(d.username,''),c.category,c.quantity,c.quantity,'recorded',c.at,'cost',c.cost_microyuan
FROM usage_costs c LEFT JOIN admin_directory d ON d.owner=c.owner`
	where, args := []string{}, []any{}
	if q.Owner != "" {
		addFilter(&where, &args, "owner=?", q.Owner)
	}
	if q.Search != "" {
		v := strings.ToLower(q.Search)
		addFilter(&where, &args, "(instr(lower(owner),?)>0 OR instr(lower(username),?)>0)", v, v)
	}
	if q.Resource != "" {
		addFilter(&where, &args, "resource=?", q.Resource)
	}
	if q.Kind != "" {
		addFilter(&where, &args, "kind=?", q.Kind)
	}
	if q.From > 0 {
		addFilter(&where, &args, "at>=?", q.From)
	}
	if q.To > 0 {
		addFilter(&where, &args, "at<?", q.To)
	}
	return s.adminPage(base, args, where, "at DESC,id ASC", q)
}
func (s *SQLite) AdminFeedback(q AdminQuery) (AdminPage, error) {
	base := `SELECT f.id,f.owner_id AS owner,COALESCE(d.username,'') AS username,f.kind,f.description,f.created_at,
COALESCE(r.status,'pending') AS status,COALESCE(r.updated_at,0) AS updated_at,COALESCE(r.actor,'') AS actor
FROM feedback f LEFT JOIN admin_directory d ON d.owner=f.owner_id LEFT JOIN feedback_resolution r ON r.id=f.id`
	where, args := []string{}, []any{}
	if q.Search != "" {
		v := strings.ToLower(q.Search)
		addFilter(&where, &args, "(instr(lower(description),?)>0 OR instr(lower(username),?)>0 OR instr(lower(owner),?)>0 OR instr(lower(id),?)>0)", v, v, v, v)
	}
	if q.Kind == "issue" || q.Kind == "suggestion" {
		addFilter(&where, &args, "kind=?", q.Kind)
	}
	if q.Status == "pending" || q.Status == "resolved" {
		addFilter(&where, &args, "status=?", q.Status)
	}
	if q.From > 0 {
		addFilter(&where, &args, "julianday(created_at)>=julianday(?,'unixepoch')", q.From)
	}
	if q.To > 0 {
		addFilter(&where, &args, "julianday(created_at)<julianday(?,'unixepoch')", q.To)
	}
	return s.adminPage(base, args, where, "julianday(created_at) DESC,id ASC", q)
}
func (s *SQLite) AdminAudit(q AdminQuery) (AdminPage, error) {
	base := `SELECT id,actor,target,action,at,before_value,after_value FROM membership_audit`
	where, args := []string{}, []any{}
	if q.From > 0 {
		addFilter(&where, &args, "at>=?", q.From)
	}
	if q.To > 0 {
		addFilter(&where, &args, "at<?", q.To)
	}
	return s.adminPage(base, args, where, "at DESC,id ASC", q)
}
func (s *SQLite) ResolveFeedback(actor, id, status string, now time.Time) error {
	if status != "pending" && status != "resolved" {
		return ErrAccess
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	a, err := accessTx(tx, actor, now.Unix())
	if err != nil || a.Role != "admin" || a.Frozen {
		return ErrAccess
	}
	var exists string
	if err = tx.QueryRow("SELECT id FROM feedback WHERE id=?", id).Scan(&exists); err != nil {
		return err
	}
	before := "pending"
	err = tx.QueryRow("SELECT status FROM feedback_resolution WHERE id=?", id).Scan(&before)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	if before == status {
		return nil
	}
	if _, err = tx.Exec("INSERT INTO feedback_resolution(id,status,actor,updated_at) VALUES(?,?,?,?) ON CONFLICT(id) DO UPDATE SET status=excluded.status,actor=excluded.actor,updated_at=excluded.updated_at", id, status, actor, now.Unix()); err != nil {
		return err
	}
	if err = auditTx(tx, actor, id, "feedback_status", before, status, now.Unix()); err != nil {
		return err
	}
	return tx.Commit()
}
func (s *SQLite) AdminPlans() ([]Plan, error) {
	rows, err := s.db.Query("SELECT payload FROM plans ORDER BY name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Plan{}
	for rows.Next() {
		var raw string
		var p Plan
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(raw), &p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
func (s *SQLite) AdminAccountDetail(owner string, now time.Time) (map[string]any, error) {
	a, err := s.Access(owner)
	if err != nil {
		return nil, err
	}
	var u map[string]any
	rows, err := s.db.Query("SELECT owner,username,nickname,auth_role,registered_at FROM admin_directory WHERE owner=?", owner)
	if err != nil {
		return nil, err
	}
	list, err := readMaps(rows)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, sql.ErrNoRows
	}
	u = list[0]
	m, err := s.Membership(owner, u["auth_role"] == "guest", now)
	if err != nil {
		return nil, err
	}
	costs, err := s.AdminCosts(owner, 0, 0)
	if err != nil {
		return nil, err
	}
	return map[string]any{"user": u, "access": a, "membership": m, "costs": costs}, nil
}
func (s *SQLite) AdminCosts(owner string, from, to int64) ([]map[string]any, error) {
	return s.AdminFilteredCosts(AdminQuery{Owner: owner, From: from, To: to})
}
func (s *SQLite) AdminFilteredCosts(q AdminQuery) ([]map[string]any, error) {
	query := "SELECT c.category,SUM(c.quantity) AS quantity,SUM(c.cost_microyuan) AS cost_microyuan,COUNT(*)-COUNT(c.cost_microyuan) AS unknown FROM usage_costs c LEFT JOIN admin_directory d ON d.owner=c.owner WHERE 1=1"
	args := []any{}
	if q.Owner != "" {
		query += " AND c.owner=?"
		args = append(args, q.Owner)
	}
	if q.Search != "" {
		query += " AND (instr(lower(c.owner),?)>0 OR instr(lower(COALESCE(d.username,'')),?)>0)"
		v := strings.ToLower(q.Search)
		args = append(args, v, v)
	}
	if q.Resource != "" {
		query += " AND c.category=?"
		args = append(args, q.Resource)
	}
	if q.Kind == "quota" {
		query += " AND 1=0"
	}
	if q.From > 0 {
		query += " AND c.at>=?"
		args = append(args, q.From)
	}
	if q.To > 0 {
		query += " AND c.at<?"
		args = append(args, q.To)
	}
	rows, err := s.db.Query(query+" GROUP BY c.category ORDER BY c.category", args...)
	if err != nil {
		return nil, err
	}
	return readMaps(rows)
}
func (s *SQLite) AdminSummary(days int, now time.Time) (map[string]any, error) {
	if days != 1 && days != 7 && days != 30 {
		days = 7
	}
	n := now.In(beijing)
	today := time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, beijing)
	start, end := today.AddDate(0, 0, 1-days).Unix(), today.AddDate(0, 0, 1).Unix()
	out := map[string]any{"from": start, "to": end, "days": days}
	queries := map[string]struct {
		sql  string
		args []any
	}{
		"registered":         {"SELECT COUNT(*) FROM admin_directory WHERE auth_role!='guest'", nil},
		"new_registered":     {"SELECT COUNT(*) FROM admin_directory WHERE auth_role!='guest' AND registered_at>=? AND registered_at<?", []any{start, end}},
		"unknown_registered": {"SELECT COUNT(*) FROM admin_directory WHERE auth_role!='guest' AND registered_at=0", nil},
		"active":             {"SELECT COUNT(DISTINCT owner) FROM admin_activity WHERE day>=? AND day<?", []any{start, end}},
		"active_pro":         {"SELECT COUNT(DISTINCT owner) FROM subscriptions WHERE revoked=0 AND starts<=? AND expires>?", []any{now.Unix(), now.Unix()}},
		"new_feedback":       {"SELECT COUNT(*) FROM feedback WHERE julianday(created_at)>=julianday(?,'unixepoch') AND julianday(created_at)<julianday(?,'unixepoch')", []any{start, end}},
		"activity_start":     {"SELECT value FROM admin_metadata WHERE key='activity_start'", nil},
	}
	for key, q := range queries {
		var v int64
		if err := s.db.QueryRow(q.sql, q.args...).Scan(&v); err != nil {
			return nil, err
		}
		out[key] = v
	}
	costs, err := s.AdminCosts("", start, end)
	if err != nil {
		return nil, err
	}
	out["costs"] = costs
	trends := make([]map[string]any, 0, days)
	// Each day is bounded in Beijing time. Legacy registrations with no timestamp
	// are excluded, and activity before tracking began remains unknown.
	for i := days - 1; i >= 0; i-- {
		day := today.AddDate(0, 0, -i).Unix()
		next := today.AddDate(0, 0, 1-i).Unix()
		t := map[string]any{"day": day}
		for k, sqlText := range map[string]string{
			"registered": "SELECT COUNT(*) FROM admin_directory WHERE auth_role!='guest' AND registered_at>=? AND registered_at<?",
			"active":     "SELECT COUNT(DISTINCT owner) FROM admin_activity WHERE day>=? AND day<?",
		} {
			var v int
			if err = s.db.QueryRow(sqlText, day, next).Scan(&v); err != nil {
				return nil, err
			}
			t[k] = v
		}
		rows, e := s.db.Query("SELECT resource,SUM(delivered) FROM usage_logs WHERE created>=? AND created<? AND state IN ('settled','recovered','reserved') GROUP BY resource", day, next)
		if e != nil {
			return nil, e
		}
		usage := map[string]int{}
		for rows.Next() {
			var resource string
			var count int
			if e = rows.Scan(&resource, &count); e != nil {
				rows.Close()
				return nil, e
			}
			usage[resource] = count
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return nil, e
		}
		t["usage"] = usage
		cost, e := s.AdminCosts("", day, next)
		if e != nil {
			return nil, e
		}
		t["costs"] = cost
		trends = append(trends, t)
	}
	out["trend"] = trends
	feedback, e := s.AdminFeedback(AdminQuery{Size: 20})
	if e != nil {
		return nil, e
	}
	audit, e := s.AdminAudit(AdminQuery{Size: 20})
	if e != nil {
		return nil, e
	}
	out["recent_feedback"] = feedback.Items[:min(3, len(feedback.Items))]
	out["recent_audit"] = audit.Items[:min(3, len(audit.Items))]
	return out, nil
}
