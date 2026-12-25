package store

import (
	"fmt"
	"testing"
	"time"
)

func TestAdminQueriesLargeDirectoryAndHistory(t *testing.T) {
	s := membershipDB(t)
	now := testMoment(8)
	users := make([]DirectoryEntry, 0, 1206)
	for i := range 1205 {
		users = append(users, DirectoryEntry{
			ID: fmt.Sprintf("user-%04d", i), Username: fmt.Sprintf("作者%04d", i),
			Role: "user", RegisteredAt: now.AddDate(0, 0, -i%5).Unix(),
		})
	}
	users = append(users, DirectoryEntry{ID: "operator", Username: "管理员", Role: "user"})
	if err := s.SyncAdminDirectory(users, now); err != nil {
		t.Fatal(err)
	}
	if err := s.SyncAdminDirectory(users, now); err != nil {
		t.Fatal(err)
	}
	if err := s.GrantAdmin("operator", now); err != nil {
		t.Fatal(err)
	}
	if err := s.TouchAccess("user-1204", now); err != nil {
		t.Fatal(err)
	}
	mustChange(t, s, AdminChange{Action: "grant", Target: "user-1204", Months: 2}, now)
	mustChange(t, s, AdminChange{Action: "freeze", Target: "user-1204", Frozen: true}, now)
	mustChange(t, s, AdminChange{Action: "test", Target: "user-1203", TestPlan: "pro", TestExempt: true}, now)

	check := func(p AdminPage, err error, total int) AdminPage {
		t.Helper()
		if err != nil || p.Total != total {
			t.Fatalf("page=%+v error=%v want total %d", p, err, total)
		}
		return p
	}
	p, err := s.AdminUsers(AdminQuery{Page: 61, Size: 20, Sort: "name"}, now, false)
	p = check(p, err, 1206)
	if len(p.Items) != 6 {
		t.Fatalf("last page: %+v", p)
	}
	p, err = s.AdminUsers(AdminQuery{Search: "user-1204", Plan: "pro", Status: "frozen"}, now, false)
	p = check(p, err, 1)
	if p.Items[0]["owner"] != "user-1204" {
		t.Fatal(p)
	}
	p, err = s.AdminUsers(AdminQuery{Active: true, From: now.AddDate(0, 0, -1).Unix(), To: now.Add(time.Hour).Unix()}, now, false)
	check(p, err, 1)
	p, err = s.AdminUsers(AdminQuery{Plan: "registered", Size: 100}, now, false)
	check(p, err, 1206)
	p, err = s.AdminUsers(AdminQuery{Sort: "expiry"}, now, true)
	check(p, err, 1) // A test Pro identity is not a paid membership.

	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := range 250 {
		id := fmt.Sprintf("f-%04d", i)
		if _, err = tx.Exec("INSERT INTO feedback VALUES(?,?,?,?,?,?)", id, "user-1204", id, "issue", "反馈 "+id, now.Add(time.Duration(i)*time.Second).UTC().Format(time.RFC3339Nano)); err != nil {
			t.Fatal(err)
		}
		if _, err = tx.Exec("INSERT INTO membership_audit VALUES(?,?,?,?,?,?,?)", id, "operator", "user-1204", "adjust", now.Unix()+int64(i), "{}", "{}"); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 150 {
		id := fmt.Sprintf("op-%04d", i)
		if _, err = tx.Exec("INSERT INTO usage_logs VALUES(?,?,?,?,?,?,?,?,?)", id, "writing", "user-1204", id, 5, 5, "settled", now.Unix()+int64(i), now.Unix()+int64(i)); err != nil {
			t.Fatal(err)
		}
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	p, err = s.AdminFeedback(AdminQuery{Page: 13, Size: 20, Kind: "issue", Status: "pending"})
	p = check(p, err, 250)
	if len(p.Items) != 10 || p.Items[0]["id"] != "f-0009" {
		t.Fatalf("feedback last page %+v", p)
	}
	if err = s.ResolveFeedback("operator", "f-0249", "resolved", now); err != nil {
		t.Fatal(err)
	}
	p, err = s.AdminFeedback(AdminQuery{Search: "f-0249", Status: "resolved", From: now.Unix(), To: now.Add(time.Hour).Unix()})
	check(p, err, 1)
	p, err = s.AdminAudit(AdminQuery{Page: 3, Size: 100})
	p = check(p, err, 255)
	if len(p.Items) != 55 {
		t.Fatalf("audit last page %+v", p)
	}
	p, err = s.AdminUsage(AdminQuery{Page: 3, Size: 50, Owner: "user-1204", Resource: "writing"})
	p = check(p, err, 150)
	if len(p.Items) != 50 || p.Items[49]["id"] != "q:op-0000:writing" {
		t.Fatal(p)
	}
	if err = s.RecordCost("user-1204", "unknown-cost", "model_tokens", 42, nil); err != nil {
		t.Fatal(err)
	}
	costs, err := s.AdminCosts("user-1204", 0, 0)
	if err != nil || len(costs) != 1 || costs[0]["cost_microyuan"] != nil || costs[0]["unknown"] != int64(1) {
		t.Fatalf("%+v %v", costs, err)
	}
	summary, err := s.AdminSummary(7, now)
	if err != nil || summary["registered"] != int64(1206) || summary["active"] != int64(1) || summary["active_pro"] != int64(1) {
		t.Fatalf("summary=%+v err=%v", summary, err)
	}
	if len(summary["trend"].([]map[string]any)) != 7 || len(summary["recent_feedback"].([]map[string]any)) != 3 {
		t.Fatal(summary)
	}
	if err = s.ResolveFeedback("user-1203", "f-0249", "pending", now); err != ErrAccess {
		t.Fatalf("unauthorized resolution: %v", err)
	}
}

func TestAdminMembershipHistory(t *testing.T) {
	s := membershipDB(t)
	now := testMoment(8)
	users := []DirectoryEntry{
		{ID: "operator", Role: "user"}, {ID: "active", Role: "user"},
		{ID: "expired", Role: "user"}, {ID: "revoked", Role: "user"}, {ID: "test", Role: "user"},
	}
	if err := s.SyncAdminDirectory(users, now); err != nil {
		t.Fatal(err)
	}
	if err := s.GrantAdmin("operator", now); err != nil {
		t.Fatal(err)
	}
	mustChange(t, s, AdminChange{Action: "grant", Target: "expired", Months: 1}, now.AddDate(0, -2, 0))
	mustChange(t, s, AdminChange{Action: "grant", Target: "revoked", Months: 1}, now.AddDate(0, 0, -1))
	mustChange(t, s, AdminChange{Action: "revoke", Target: "revoked"}, now)
	mustChange(t, s, AdminChange{Action: "grant", Target: "active", Months: 1}, now)
	mustChange(t, s, AdminChange{Action: "test", Target: "test", TestPlan: "pro"}, now)
	p, err := s.AdminUsers(AdminQuery{}, now, true)
	if err != nil || p.Total != 3 {
		t.Fatalf("members=%+v err=%v", p, err)
	}
	for _, status := range []string{"active", "expired", "revoked"} {
		p, err = s.AdminUsers(AdminQuery{MemberStatus: status, Sort: "expiry"}, now, true)
		if err != nil || p.Total != 1 || p.Items[0]["subscription_status"] != status || p.Items[0]["expires"] == int64(0) {
			t.Fatalf("%s: %+v %v", status, p, err)
		}
	}
}
