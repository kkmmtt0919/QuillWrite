package main

import (
	"log"
	"net/http"
	"os"

	"strings"

	"writing-workbench/internal/httpapi"
	"writing-workbench/internal/model"
	"writing-workbench/internal/store"
	"writing-workbench/internal/writing"
)

func main() {
	moonshot := model.Moonshot{}
	runs := map[string]writing.Run{
		"1": {ID: "1", Status: "running", Result: "", Topic: "topic1"},
		"2": {ID: "2", Status: "completed", Result: "success", Topic: "topic2"},
		"3": {ID: "3", Status: "failed", Result: "error", Topic: "topic3"},
	}
	nextID := 4
	conversations := map[string]writing.Conversation{}
	nextConversationID := 1
	snapshot, err := store.LoadSnapshot()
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
		changed := false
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
		if changed {
			if err := store.SaveSnapshot(snapshot); err != nil {
				log.Printf("保存中断状态失败: %v", err)
			}
		}
	}
	handler := httpapi.NewConversationHandler(runs, nextID, conversations, nextConversationID, moonshot, func(runs map[string]writing.Run, nextID int, conversations map[string]writing.Conversation, nextConversationID int) error {
		return store.SaveSnapshot(store.RunSnapshot{Runs: runs, NextID: nextID, Conversations: conversations, NextConversationID: nextConversationID})
	})

	const addr = "127.0.0.1:8091"
	log.Printf("Listening on http://%s", addr)
	log.Fatal(http.ListenAndServe(addr, handler))
}
