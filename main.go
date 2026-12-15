package main

import (
	"log"
	"net"
	"net/http"
	"os"

	"strings"

	"writing-workbench/internal/auth"
	"writing-workbench/internal/httpapi"
	"writing-workbench/internal/memory"
	"writing-workbench/internal/model"
	"writing-workbench/internal/store"
	"writing-workbench/internal/webresearch"
	"writing-workbench/internal/writing"
)

func main() {
	addr := os.Getenv("WORKBENCH_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8091"
	}
	// Acquire the port before migrating files, so an old running server cannot
	// keep writing the pre-migration snapshot after a second instance starts.
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		log.Fatalf("启动服务失败：%v", err)
	}
	defer listener.Close()
	accounts, err := auth.Open("auth.json")
	if err != nil {
		log.Fatalf("读取账号失败：%v", err)
	}
	moonshot := model.Moonshot{}
	databasePath := os.Getenv("WORKBENCH_DB")
	if databasePath == "" {
		databasePath = "workbench.db"
	}
	database, err := store.OpenSQLite(databasePath)
	if err != nil {
		log.Fatalf("打开 SQLite 数据库失败：%v", err)
	}
	defer database.Close()
	changed := false
	runs := map[string]writing.Run{
		"1": {ID: "1", Status: "running", Result: "", Topic: "topic1"},
		"2": {ID: "2", Status: "completed", Result: "success", Topic: "topic2"},
		"3": {ID: "3", Status: "failed", Result: "error", Topic: "topic3"},
	}
	nextID := 4
	conversations := map[string]writing.Conversation{}
	nextConversationID := 1
	snapshot, err := database.Load()
	if os.IsNotExist(err) {
		snapshot, err = store.LoadSnapshot()
		changed = true // Import legacy JSON once, or persist a fresh database.
	}
	switch {
	case os.IsNotExist(err):
		// 第一次运行，没有快照，使用上面初始化的任务和编号。
	case err != nil:
		log.Fatalf("读取任务快照失败：%v", err)
	default:
		if snapshot.Runs == nil || snapshot.NextID < 1 {
			log.Fatal("任务快照缺少 runs 或 next_id")
		}
		runs = snapshot.Runs
		nextID = snapshot.NextID
		log.Printf("已加载 %d 条任务，下一个任务 ID：%d", len(runs), nextID)
		for id, run := range runs {
			if run.Status != "running" {
				continue
			}
			run.Status = "failed"
			run.Result = "上次生成因服务重启而中断，请重新提交。"
			if run.Intent == "create" && strings.TrimSpace(run.Outline) != "" {
				run.Result = "正文生成因服务重启而中断，可以按已确认的提纲重试。"
			}
			runs[id] = run
			changed = true
		}

		if store.PrepareConversations(&snapshot) {
			changed = true
		}
		conversations = snapshot.Conversations
		nextConversationID = snapshot.NextConversationID
	}
	snapshot = store.RunSnapshot{Runs: runs, NextID: nextID, Conversations: conversations, NextConversationID: nextConversationID}
	if store.AssignLegacyOwner(&snapshot, accounts.AdminID) {
		if err := store.BackupLegacySnapshot(); err != nil {
			log.Fatalf("备份历史数据失败：%v", err)
		}
		changed = true
	}
	if changed {
		if err := database.Save(snapshot); err != nil {
			log.Fatalf("保存历史数据归属失败：%v", err)
		}
	}
	handler := httpapi.NewConversationHandler(runs, nextID, conversations, nextConversationID, moonshot, func(runs map[string]writing.Run, nextID int, conversations map[string]writing.Conversation, nextConversationID int) error {
		return database.Save(store.RunSnapshot{Runs: runs, NextID: nextID, Conversations: conversations, NextConversationID: nextConversationID})
	}, httpapi.WithLongTermMemory(database, func(r map[string]writing.Run, n int, c map[string]writing.Conversation, nc int, owner string, change memory.Change) error {
		return database.SaveWithMemory(store.RunSnapshot{Runs: r, NextID: n, Conversations: c, NextConversationID: nc}, owner, change)
	}), httpapi.WithPreferences(database), httpapi.WithWebResearch(newWebClient(), database))

	log.Printf("Listening on http://%s", addr)
	log.Fatal(http.Serve(listener, accounts.Handler(handler)))
}

func newWebClient() *webresearch.Client {
	client := webresearch.NewClient(configValue("SEARXNG_BASE_URL"))
	client.DeepSeekAPIKey = configValue("DEEPSEEK_API_KEY")
	return client
}

// configValue follows the same local .env convention used for MOONSHOT_API_KEY.
// Process environment variables take precedence for server deployments.
func configValue(name string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	data, err := os.ReadFile(".env")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		key, value, found := strings.Cut(strings.TrimSpace(line), "=")
		if found && strings.TrimSpace(key) == name {
			return strings.Trim(strings.TrimSpace(value), `"'`)
		}
	}
	return ""
}
