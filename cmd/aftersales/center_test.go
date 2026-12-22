package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/center"
	"github.com/firesidefox/asfar/internal/aftersales/publication"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/database"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestManualChunkPrivacy(t *testing.T) {
	for _, parts := range [][]string{
		{"密码：", "VerySecret"},
		{"密码：", "机诊断日志VerySecret"},
		{"密码机密钥", "：VerySecret"},
		{"密码机密钥", " @VerySecret"},
		{"密码机密钥\n", "\"a VerySecret\""},
		{"密码机诊断日志", "：VerySecret"},
		{"密钥对值=Very", "Secret"},
		{"Access token:", "VerySecret"},
		{"-----BEGIN PRIVATE KEY-----\n", "VerySecret", "\n-----END PRIVATE KEY-----"},
	} {
		var items []retrieval.Item
		for _, part := range parts {
			items = append(items, retrieval.Item{DocumentID: "A", Kind: "document", Content: part})
		}
		items = append(items, retrieval.Item{DocumentID: "B", Kind: "document", Content: "密码机诊断日志"})
		sanitizeManual(items)
		for _, item := range items {
			require.NotContains(t, item.Content, "Secret")
		}
		require.Equal(t, "密码机诊断日志", items[len(items)-1].Content)
	}
}

func TestReplayCenterSnapshot(t *testing.T) {
	requireNode(t)
	path := filepath.Join(t.TempDir(), "tmp-20261217-support-center.db")
	require.NoError(t, database.RunMigrationsWithOptions("sqlite3://unused", database.MigrationOptions{SQLiteDBPath: path}))
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	defer conn.Close()

	// Publish through the same review endpoints used by the product center.
	const tenant = uint64(42)
	require.NoError(t, db.Create(&types.KnowledgeBase{ID: "manual", TenantID: tenant, Name: "手册", Type: "document"}).Error)
	require.NoError(t, db.Create(&types.Knowledge{ID: "doc", TenantID: tenant, KnowledgeBaseID: "manual", FileName: "独立副本手册", ParseStatus: "completed", EnableStatus: "enabled"}).Error)
	require.NoError(t, db.Create(&types.Chunk{ID: "chunk", TenantID: tenant, KnowledgeBaseID: "manual", KnowledgeID: "doc", Content: "在离线维护页导出诊断日志", ChunkType: "text", IndexStatus: "ready"}).Error)
	ctx := context.WithValue(t.Context(), types.TenantIDContextKey, tenant)
	router := gin.New()
	group := router.Group("/products")
	center.Register(group, db)
	publication.Register(group, db)
	call := func(method, target string, payload any) map[string]any {
		t.Helper()
		b, err := json.Marshal(payload)
		require.NoError(t, err)
		req := httptest.NewRequest(method, "/products"+target, bytes.NewReader(b)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, 200, rec.Code, rec.Body.String())
		var response struct{ Data map[string]any }
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &response))
		return response.Data
	}
	scope := map[string]bool{"all": true}
	call("POST", "", map[string]any{"code": "NSAG", "name": "网关", "enabled": true, "resources": []map[string]any{{"kind": "document", "ref": "manual", "scope": scope}}})
	request := map[string]any{"kb_id": "manual", "purpose": "answer"}
	review := call("POST", "/nsag/review", request)
	request["revision"], request["fingerprint"] = review["revision"], review["fingerprint"]
	request["items"] = []map[string]any{{"id": review["items"].([]any)[0].(map[string]any)["id"], "scope": scope}}
	call("PUT", "/nsag/review", request)
	require.NoError(t, conn.Close())

	before, err := os.ReadFile(path)
	require.NoError(t, err)
	row, _, _ := strings.Cut(string(exampleInput), "\n")
	args := []string{"-center-db", path, "-tenant", "42", "-input", "-"}
	var out bytes.Buffer
	require.NoError(t, run(t.Context(), append(args, "-group", "A"), strings.NewReader(row), &out), out.String())
	require.Contains(t, out.String(), "在离线维护页导出诊断日志")
	require.Contains(t, out.String(), "独立副本手册")
	require.NotContains(t, out.String(), "示例手册")
	for _, manual := range []string{"other:manual", "nsag:unknown", "manual"} {
		out.Reset()
		require.Error(t, run(t.Context(), append(args, "-manual", manual), strings.NewReader(row), &out))
		require.Empty(t, out.String())
	}
	out.Reset()
	require.NoError(t, run(t.Context(), append(args, "-manual", "nsag:manual"), strings.NewReader(row), &out))
	require.Contains(t, out.String(), "独立副本手册")
	// Group B uses only Wiki, so this document must disappear.
	out.Reset()
	require.NoError(t, run(t.Context(), append(args, "-group", "B"), strings.NewReader(row), &out))
	require.NotContains(t, out.String(), "独立副本手册")
	require.Contains(t, out.String(), "补充现场产品版本")
	out.Reset()
	require.Error(t, run(t.Context(), []string{"-center-db", path, "-tenant", "1", "-input", "-"}, strings.NewReader(row), &out))
	require.Empty(t, out.String())
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	require.True(t, bytes.Equal(before, after), "source SQLite file was modified by replay")
	files, err := os.ReadDir(filepath.Dir(path))
	require.NoError(t, err)
	require.Len(t, files, 1)

	require.NoError(t, os.WriteFile(path+"-wal", []byte("pending"), 0600))
	out.Reset()
	require.Error(t, run(t.Context(), args, strings.NewReader(row), &out))
	require.Empty(t, out.String())
}

func TestReplayRejectsAmbiguousCenterSources(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tmp-20261217-private.db")
	for _, args := range [][]string{
		{"-center-db", path},
		{"-tenant", "42"},
		{"-center-db", path, "-tenant", "42", "-multi"},
		{"-center-db", path, "-tenant", "42", "-products", "multi-products.json"},
		{"-center-db", path, "-tenant", "42", "-catalog", "multi-catalog.json"},
		{"-center-db", path, "-tenant", "42"},
	} {
		var out bytes.Buffer
		err := run(t.Context(), args, strings.NewReader(""), &out)
		require.Error(t, err)
		require.NotContains(t, err.Error(), path)
		require.Empty(t, out.String())
		require.NoFileExists(t, path)
	}
}
