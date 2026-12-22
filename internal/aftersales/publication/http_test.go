package publication_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/center"
	"github.com/firesidefox/asfar/internal/aftersales/publication"
	"github.com/firesidefox/asfar/internal/database"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type client func(method, path string, body any, want int) map[string]any

func reviewAPI(t *testing.T) (*gorm.DB, client) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "tmp-20261217-publication.db")
	require.NoError(t, database.RunMigrationsWithOptions("sqlite3://unused", database.MigrationOptions{SQLiteDBPath: file}))
	db, err := gorm.Open(sqlite.Open(file+"?_foreign_keys=on&_txlock=immediate"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	ctx := context.WithValue(t.Context(), types.TenantIDContextKey, uint64(1))
	r := gin.New()
	group := r.Group("/products")
	center.Register(group, db)
	publication.Register(group, db)
	call := func(method, path string, body any, want int) map[string]any {
		t.Helper()
		b, err := json.Marshal(body)
		require.NoError(t, err)
		req := httptest.NewRequest(method, "/products"+path, bytes.NewReader(b)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, want, w.Code, w.Body.String())
		if want != 200 {
			return nil
		}
		var data struct{ Data map[string]any }
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &data))
		return data.Data
	}
	return db, call
}

func TestReviewTracksSourceScopeAndRevision(t *testing.T) {
	db, call := reviewAPI(t)
	kb := types.KnowledgeBase{ID: "manual", TenantID: 1, Name: "手册", Type: "document"}
	require.NoError(t, db.Create(&kb).Error)
	doc := types.Knowledge{ID: "doc", FileName: "安装说明", TenantID: 1, KnowledgeBaseID: "manual", ParseStatus: "completed", EnableStatus: "enabled"}
	require.NoError(t, db.Create(&doc).Error)
	chunk := types.Chunk{ID: "chunk", TenantID: 1, KnowledgeBaseID: "manual", KnowledgeID: "doc", Content: "打开诊断日志", ChunkType: "text", IndexStatus: "ready"}
	require.NoError(t, db.Create(&chunk).Error)
	call("POST", "", map[string]any{"code": "NSAG", "name": "网关", "enabled": true, "resources": []map[string]any{{"kind": "document", "ref": "manual", "scope": map[string]bool{"all": true}}}}, 200)
	path := "/nsag/review"
	req := map[string]any{"kb_id": "manual", "purpose": "answer"}
	review := call("POST", path, req, 200)
	items := review["items"].([]any)
	require.Len(t, items, 1)
	item := items[0].(map[string]any)
	require.False(t, item["approved"].(bool))
	query := map[string]string{"query": "诊断日志", "version": "7.0.28"}
	search := func() map[string]any { return call("POST", "/nsag/search", query, 200) }
	require.Empty(t, search()["evidence"])
	approval := map[string]any{"kb_id": "manual", "purpose": "answer", "revision": review["revision"], "fingerprint": review["fingerprint"], "items": []any{map[string]any{"id": item["id"], "scope": map[string]any{"series": []string{"7.x"}, "exclude": []string{"7.0.29.2"}}}}}
	call("PUT", path, approval, 200)
	call("PUT", path, approval, 409)
	require.Len(t, search()["evidence"], 1)
	query["version"] = "7.0.29.2"
	require.Empty(t, search()["evidence"])
	query["version"] = ""
	require.Empty(t, search()["evidence"])
	current := call("POST", path, req, 200)
	approval["revision"] = current["revision"]
	approval["fingerprint"] = current["fingerprint"]
	require.NoError(t, db.Model(&types.Chunk{}).Where("id=?", "chunk").Update("content", "撤回诊断日志").Error)
	call("PUT", path, approval, 409)
	query["version"] = "7.0.28"
	require.Empty(t, search()["evidence"])
	call("POST", path, map[string]string{"kb_id": "wrong", "purpose": "answer"}, 400)
}

func TestFAQPublicationBindsWholeAnswerAndOriginalQuestion(t *testing.T) {
	db, call := reviewAPI(t)
	require.NoError(t, db.Create(&types.KnowledgeBase{ID: "faq", TenantID: 1, Name: "问答", Type: "faq"}).Error)
	require.NoError(t, db.Create(&types.Knowledge{ID: "container", TenantID: 1, KnowledgeBaseID: "faq", Type: "faq", ParseStatus: "completed", EnableStatus: "enabled"}).Error)
	chunk := types.Chunk{ID: "answer", TenantID: 1, KnowledgeBaseID: "faq", KnowledgeID: "container", ChunkType: "faq", Status: int(types.ChunkStatusIndexed), IndexStatus: "ready"}
	meta := types.FAQChunkMetadata{StandardQuestion: "如何导出日志", Answers: []string{"进入系统诊断"}, NegativeQuestions: []string{"如何删除日志"}}
	require.NoError(t, chunk.SetFAQMetadata(&meta))
	require.NoError(t, db.Create(&chunk).Error)
	call("POST", "", map[string]any{"code": "AISG", "name": "网关", "enabled": true, "resources": []any{map[string]any{"kind": "faq", "ref": "faq", "scope": map[string]bool{"all": true}}}}, 200)
	path := "/aisg/review"
	review := func() map[string]any {
		return call("POST", path, map[string]string{"kb_id": "faq", "purpose": "answer"}, 200)
	}
	start := review()
	edit := map[string]any{"kb_id": "faq", "purpose": "answer", "revision": start["revision"], "fingerprint": start["fingerprint"], "items": []any{map[string]any{"id": "faq:answer", "scope": map[string]any{"series": []string{"7.x"}}}}}
	call("PUT", path, edit, 200)
	call("PUT", path, edit, 409)
	search := func(original, version string) any {
		return call("POST", "/aisg/search", map[string]any{"query": meta.StandardQuestion, "original": original, "version": version, "group": "D"}, 200)["evidence"]
	}
	require.Len(t, search("如何导出日志", "7.0.28"), 1)
	require.Empty(t, search("如何删除日志", "7.0.28"))
	require.Empty(t, search("如何导出日志", "5.1.0"))
	meta.Answers = []string{"新的菜单"}
	require.NoError(t, chunk.SetFAQMetadata(&meta))
	require.NoError(t, db.Model(&chunk).Update("metadata", chunk.Metadata).Error)
	require.Empty(t, search("如何导出日志", "7.0.28"))
	current := review()["items"].([]any)[0].(map[string]any)
	require.Equal(t, true, current["changed"])
	require.Equal(t, false, current["approved"])
}

func TestReviewOnlyPublishesVerbatimExcerpt(t *testing.T) {
	db, call := reviewAPI(t)
	require.NoError(t, db.Create(&types.KnowledgeBase{ID: "git", TenantID: 1, Name: "Git", Type: "document"}).Error)
	require.NoError(t, db.Create(&types.Knowledge{ID: "doc", TenantID: 1, KnowledgeBaseID: "git", FileName: "操作手册", ParseStatus: "completed", EnableStatus: "enabled"}).Error)
	for i, text := range []string{"内部记录。请在管理页面查看运行状态。", "另一条内部记录"} {
		require.NoError(t, db.Create(&types.Chunk{ID: []string{"part-a", "part-b"}[i], TenantID: 1, KnowledgeBaseID: "git", KnowledgeID: "doc", Content: text, ChunkType: "text", IndexStatus: "ready", ChunkIndex: i}).Error)
	}
	scope := map[string]bool{"all": true}
	call("POST", "", map[string]any{"name": "网关", "code": "NSAG", "enabled": true, "resources": []map[string]any{{"kind": "document", "ref": "git", "scope": scope}}}, 200)
	req := map[string]any{"kb_id": "git", "purpose": "answer"}
	review := call("POST", "/nsag/review", req, 200)
	item := map[string]any{"id": "document:doc", "scope": scope, "excerpt": "虚构内容"}
	req["revision"], req["fingerprint"], req["items"] = review["revision"], review["fingerprint"], []any{item}
	call("PUT", "/nsag/review", req, 400)
	item["excerpt"] = "请在管理页面查看运行状态。"
	call("PUT", "/nsag/review", req, 200)
	search := func(q string) []any {
		hits, _ := call("POST", "/nsag/search", map[string]string{"query": q}, 200)["evidence"].([]any)
		return hits
	}
	hits := search("查看运行状态")
	require.Len(t, hits, 1)
	require.Equal(t, item["excerpt"], hits[0].(map[string]any)["excerpt"])
	require.Empty(t, search("内部记录"))
	require.NoError(t, db.Model(&types.Chunk{}).Where("id=?", "part-b").Update("content", "同文件里的其他章节有更改").Error)
	require.Empty(t, search("查看运行状态"))
}
