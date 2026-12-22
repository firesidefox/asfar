package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/publication"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/database"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
)

func TestNativePublication(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "tmp-20261217-export-manual.md")
	other := filepath.Join(dir, "tmp-20261217-service.txt")
	const body = "# 日志导出\r\n\r\n维护中心选择导出诊断日志，下载压缩包。\r\n"
	require.NoError(t, os.WriteFile(input, []byte(body), 0600))
	require.NoError(t, os.WriteFile(other, []byte(strings.Repeat("仅测试用材料，分块保存。\n", 110)), 0600))
	dbPath := filepath.Join(dir, "tmp-20261217-knowledge.db")
	t.Setenv("WEKNORA_SUPPORT_OWNER_PASSWORD", "local-only-Fake#80")
	var buf bytes.Buffer
	args := []string{"-db", dbPath, "-tenant", "42", "-agent", "after-sales", "-product", "NSAG", "-name", "网关", "-scope", "7.0.28", "-file", input, "-file", other, "-owner-email", "operator@example.test"}
	require.NoError(t, run(t.Context(), args, &buf))
	require.NotContains(t, buf.String(), "Fake")
	require.NotContains(t, buf.String(), dir)
	var result struct {
		Tenant    uint64 `json:"tenant_id"`
		Product   string `json:"product_id"`
		Agent     string `json:"agent_id"`
		KB        string `json:"kb_id"`
		Documents int
		Chunks    int
	}
	require.NoError(t, json.Unmarshal(buf.Bytes(), &result))
	require.Equal(t, uint64(42), result.Tenant)
	require.Equal(t, "nsag", result.Product)
	require.NotEmpty(t, result.KB)
	require.Equal(t, 2, result.Documents)
	require.Greater(t, result.Chunks, 2)
	st, err := os.Stat(dbPath)
	require.NoError(t, err)
	require.Zero(t, st.Mode().Perm()&0077)
	db, err := publication.OpenReadOnly(dbPath)
	require.NoError(t, err)
	defer database.CloseDB(db)
	var indexed int64
	require.NoError(t, db.Table("lite_embeddings").Where("knowledge_base_id=? AND is_enabled=?", result.KB, true).Count(&indexed).Error)
	require.EqualValues(t, result.Chunks, indexed)
	if db.Migrator().HasTable("lite_embeddings_fts") {
		require.NoError(t, db.Raw("SELECT COUNT(*) FROM lite_embeddings_fts WHERE lite_embeddings_fts MATCH ?", "诊断").Scan(&indexed).Error)
		require.Positive(t, indexed)
	}
	var owner types.User
	require.NoError(t, db.First(&owner, "email=?", "operator@example.test").Error)
	require.NoError(t, bcrypt.CompareHashAndPassword([]byte(owner.PasswordHash), []byte(os.Getenv("WEKNORA_SUPPORT_OWNER_PASSWORD"))))
	var membership types.TenantMember
	require.NoError(t, db.First(&membership, "tenant_id=42 and user_id=?", owner.ID).Error)
	require.Equal(t, types.TenantRoleOwner, membership.Role)
	var agent types.CustomAgent
	require.NoError(t, db.First(&agent, "id=? AND tenant_id=42", result.Agent).Error)
	require.True(t, agent.IsAgentMode())
	require.Equal(t, owner.ID, agent.CreatedBy)
	require.Equal(t, []string{result.KB}, agent.Config.KnowledgeBases)
	var doc types.Knowledge
	require.NoError(t, db.First(&doc, "file_name=?", filepath.Base(input)).Error)
	meta, err := doc.ManualMetadata()
	require.NoError(t, err)
	require.Contains(t, meta.Content, "下载压缩包")
	require.Equal(t, fmt.Sprintf("%x", sha256.Sum256([]byte(body))), doc.FileHash)
	snap, err := publication.Load(t.Context(), db, result.Tenant, "D")
	require.NoError(t, err)
	q := retrieval.Query{ProductID: result.Product, Query: "导出诊断日志", Version: "7.0.28"}
	got, err := snap.Engine.Search(t.Context(), q)
	require.NoError(t, err)
	require.NotEmpty(t, got.Evidence)
	require.Contains(t, got.Evidence[0].Excerpt, "下载压缩包")
	require.Equal(t, doc.ID, got.Evidence[0].DocumentID)
	require.Contains(t, got.Evidence[0].Title, "export-manual")
	q.Version = "7.0.29"
	got, err = snap.Engine.Search(t.Context(), q)
	require.NoError(t, err)
	require.Empty(t, got.Evidence)
	before, err := os.ReadFile(dbPath)
	require.NoError(t, err)
	require.Error(t, run(t.Context(), args, &buf))
	after, err := os.ReadFile(dbPath)
	require.NoError(t, err)
	require.True(t, bytes.Equal(before, after))
}

func TestInvalidImportCannotLeavePublishedCopy(t *testing.T) {
	t.Setenv("WEKNORA_SUPPORT_OWNER_PASSWORD", "")
	dir := t.TempDir()
	file := filepath.Join(dir, "tmp-20261217-reference.md")
	dest := filepath.Join(dir, "tmp-20261217-native.sqlite")
	args := []string{"-db", dest, "-tenant", "42", "-agent", "agent", "-product", "NSAG", "-file", file}
	var out bytes.Buffer
	require.NoError(t, os.WriteFile(file, []byte("有效输入。"), 0600))
	require.Error(t, run(t.Context(), args, &out))
	args = append(args, "-scope", "all")
	require.Error(t, run(t.Context(), append(args, "-owner-email", "invalid@example.test"), &out))
	for _, bad := range []string{" ", "\x00binary", "broken\xff"} {
		require.NoError(t, os.WriteFile(file, []byte(bad), 0600))
		require.Error(t, run(t.Context(), args, &out))
		require.NoFileExists(t, dest)
	}
	require.Empty(t, out.String())
	files, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.NoError(t, os.WriteFile(file, []byte("操作手册"), 0600))
	require.NoError(t, os.WriteFile(dest+"-wal", []byte("stale"), 0600))
	require.Error(t, run(t.Context(), args, &out))
	require.NoFileExists(t, dest)
}

func TestCatalogImportsOnlyItsOwnSources(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		path := filepath.Join(dir, "tmp-20261217-"+name)
		require.NoError(t, os.WriteFile(path, []byte(body), 0600))
		return path
	}
	write("gateway.md", "导出诊断日志时选择网关维护。")
	file := write("other.txt", "导出诊断日志时选择应用设置。")
	manifest := write("products.json", fmt.Sprintf(`[
		{"code":"NSAG","name":"网关","files":["tmp-20261217-gateway.md"],"scope":"all"},
		{"code":"AISG","files":[%q],"scope":"7.x"}
	]`, file))
	dest := filepath.Join(dir, "tmp-20261217-multi.sqlite")
	args := []string{"-db", dest, "-tenant", "42", "-agent", "agent", "-catalog", manifest}
	var out bytes.Buffer
	require.Error(t, run(t.Context(), append(args, "-product", "NSAG"), &out))
	require.NoFileExists(t, dest)
	require.NoError(t, run(t.Context(), args, &out))
	var got struct {
		Products []struct {
			KBID      string `json:"kb_id"`
			ProductID string `json:"product_id"`
		}
	}
	require.NoError(t, json.Unmarshal(out.Bytes(), &got))
	require.Len(t, got.Products, 2)
	require.NotEqual(t, got.Products[0].KBID, got.Products[1].KBID)
	db, err := database.OpenSQLite(dest, nil)
	require.NoError(t, err)
	defer database.CloseDB(db)
	var agent types.CustomAgent
	require.NoError(t, db.First(&agent, "id=?", "agent").Error)
	require.ElementsMatch(t, []string{got.Products[0].KBID, got.Products[1].KBID}, agent.Config.KnowledgeBases)
	snap, err := publication.Load(t.Context(), db, 42, "D")
	require.NoError(t, err)
	for _, tt := range []struct{ product, version, want string }{{"nsag", "", "网关维护"}, {"aisg", "7.1.0", "应用设置"}, {"aisg", "8.0.1", ""}} {
		row, err := snap.Engine.Search(t.Context(), retrieval.Query{ProductID: tt.product, Query: "导出诊断日志", Version: tt.version})
		require.NoError(t, err)
		if tt.want == "" {
			require.Empty(t, row.Evidence)
			continue
		}
		require.Len(t, row.Evidence, 1)
		require.Contains(t, row.Evidence[0].Excerpt, tt.want)
	}
	// Changing an imported document invalidates the original approval. The
	// bootstrap entry point cannot silently replace that published review.
	ctx := context.WithValue(t.Context(), types.TenantIDContextKey, uint64(42))
	ref := got.Products[0].KBID
	var doc types.Knowledge
	require.NoError(t, db.First(&doc, "knowledge_base_id=?", ref).Error)
	require.NoError(t, db.Model(&types.Chunk{}).Where("knowledge_id=?", doc.ID).Update("content", "更改后的导出诊断日志").Error)
	for _, p := range snap.Products {
		if p.ID == "nsag" {
			require.Error(t, publication.PublishReviewedDocuments(ctx, db, p.ID, p.Resources[0], []string{doc.ID}))
		}
	}
	next, err := publication.Load(ctx, db, 42, "D")
	require.NoError(t, err)
	require.NotEqual(t, snap.ID, next.ID)
	changed, err := next.Engine.Search(ctx, retrieval.Query{ProductID: "nsag", Query: "导出诊断日志"})
	require.NoError(t, err)
	require.Empty(t, changed.Evidence)
}
