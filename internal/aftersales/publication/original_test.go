package publication_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/publication"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/stretchr/testify/require"
)

func TestGitOriginalAcrossRedactionBatches(t *testing.T) {
	db, call := reviewAPI(t)
	require.NoError(t, db.Exec("CREATE TABLE support_git_documents(tenant_id integer,kb_id text,path text,knowledge_id text)").Error)
	require.NoError(t, db.Exec("INSERT INTO support_git_documents VALUES (1,'git','docs/menu.md','doc')").Error)
	require.NoError(t, db.Create(&types.KnowledgeBase{ID: "git", TenantID: 1, Name: "Git", Type: "document"}).Error)
	require.NoError(t, db.Create(&types.Knowledge{ID: "doc", FileName: "菜单.md", TenantID: 1, KnowledgeBaseID: "git", ParseStatus: "completed", EnableStatus: "enabled"}).Error)
	// Exercise both equal and different search/original inputs across worker boundaries.
	var chunks []types.Chunk
	var want strings.Builder
	end := 0
	for i := range 259 {
		text := fmt.Sprintf("%03d 密码登录。token=VerySecret\n", i)
		start := end
		end += len([]rune(text))
		if i%2 == 1 {
			text = "重复表头\n" + text
		}
		chunks = append(chunks, types.Chunk{ID: fmt.Sprint(i), TenantID: 1, KnowledgeBaseID: "git", KnowledgeID: "doc",
			ChunkIndex: i, ChunkType: "text", IndexStatus: "ready", Content: text, StartAt: start, EndAt: end})
		fmt.Fprintf(&want, "%03d 密码登录。%s\n", i, types.RedactedMemoryPlaceholder)
	}
	require.NoError(t, db.CreateInBatches(&chunks, 30).Error)
	scope := map[string]bool{"all": true}
	call("POST", "", map[string]any{"code": "NSAG", "name": "网关", "enabled": true, "resources": []map[string]any{{"kind": "document", "ref": "git", "scope": scope}}}, 200)
	req := map[string]any{"kb_id": "git", "purpose": "answer"}
	r := call("POST", "/nsag/review", req, 200)
	req["revision"], req["fingerprint"], req["items"] = r["revision"], r["fingerprint"], []any{map[string]any{"id": "document:doc", "scope": scope}}
	call("PUT", "/nsag/review", req, 200)
	snap, err := publication.Load(t.Context(), db, 1, "D")
	require.NoError(t, err)
	page, err := snap.Engine.ReadGitDocument(t.Context(), retrieval.Query{ProductID: "nsag", Purpose: "answer"}, "doc", 1)
	require.NoError(t, err)
	require.NotEmpty(t, page.Passages)
	require.NotNil(t, page.Passages[0].OriginalSpan)
	require.Equal(t, want.String(), page.Passages[0].OriginalSpan.Text)
}

func TestGitDocumentOnlyReassemblesFullApprovedText(t *testing.T) {
	db, call := reviewAPI(t)
	require.NoError(t, db.Exec("CREATE TABLE IF NOT EXISTS support_git_documents(tenant_id integer,kb_id text,path text,knowledge_id text)").Error)
	require.NoError(t, db.Exec("INSERT INTO support_git_documents(tenant_id,kb_id,path,knowledge_id) VALUES (1,'git','console/menu.md','doc')").Error)
	require.NoError(t, db.Create(&types.KnowledgeBase{ID: "git", TenantID: 1, Name: "Git", Type: "document"}).Error)
	require.NoError(t, db.Create(&types.Knowledge{ID: "doc", FileName: "菜单.md", TenantID: 1, KnowledgeBaseID: "git", ParseStatus: "completed", EnableStatus: "enabled"}).Error)
	const login = "账号密码登录走 HTTPS 反代，管理员登录方式（口令 vs UKey 证书）。核对密码机配置、密钥不落地。ERR_SSL_CLIENT_AUTH_NO_COMMON_ALGORITHMS。"
	const protected = "密码=VerySecret"
	for i, c := range []types.Chunk{
		{ID: "a", Content: "自定义字段，保存。", StartAt: 0, EndAt: 9},
		{ID: "b", Content: "附加表头\n保存。发布节点。", StartAt: 6, EndAt: 14},
		{ID: "c", Content: "发布节点。" + login + protected, StartAt: 9, EndAt: 14 + len([]rune(login+protected))},
	} {
		c.TenantID, c.KnowledgeID, c.KnowledgeBaseID, c.IndexStatus, c.ChunkType, c.ChunkIndex = 1, "doc", "git", "ready", "text", i
		require.NoError(t, db.Create(&c).Error)
	}
	scope := map[string]bool{"all": true}
	call("POST", "", map[string]any{"code": "NSAG", "name": "网关", "enabled": true, "resources": []map[string]any{{"kind": "document", "ref": "git", "scope": scope}}}, 200)
	for _, excerpt := range []string{"自定义字段", ""} {
		req := map[string]any{"kb_id": "git", "purpose": "answer"}
		r := call("POST", "/nsag/review", req, 200)
		req["revision"], req["fingerprint"], req["items"] = r["revision"], r["fingerprint"], []any{map[string]any{"id": "document:doc", "excerpt": excerpt, "scope": scope}}
		call("PUT", "/nsag/review", req, 200)
		snap, err := publication.Load(t.Context(), db, 1, "D")
		require.NoError(t, err)
		page, err := snap.Engine.ReadGitDocument(t.Context(), retrieval.Query{ProductID: "nsag", Purpose: "answer"}, "doc", 1)
		hits, searchErr := snap.Engine.Search(t.Context(), retrieval.Query{ProductID: "nsag", Purpose: "answer", Query: "账号密码登录"})
		require.NoError(t, searchErr)
		if excerpt != "" {
			require.Error(t, err)
			for _, h := range hits.Evidence {
				require.NotContains(t, h.Excerpt, "密码登录")
			}
			continue
		}
		require.NoError(t, err)
		require.Len(t, page.Passages, 3)
		require.Contains(t, page.Passages[2].Excerpt, login)
		require.NotContains(t, page.Passages[2].Excerpt, "VerySecret")
		var excerpts []string
		for _, h := range hits.Evidence {
			excerpts = append(excerpts, h.Excerpt)
		}
		require.Contains(t, strings.Join(excerpts, " "), login)
		require.NotContains(t, strings.Join(excerpts, " "), "VerySecret")
		require.Equal(t, 2, page.Passages[1].MatchStart)
		require.Equal(t, "自定义字段，保存。发布节点。", page.Passages[0].Excerpt+page.Passages[1].Excerpt)
	}
}

func TestGitOriginalRejectsLayoutDriftAfterApproval(t *testing.T) {
	db, call := reviewAPI(t)
	require.NoError(t, db.Exec("CREATE TABLE support_git_documents(tenant_id integer,kb_id text,path text,knowledge_id text)").Error)
	require.NoError(t, db.Exec("INSERT INTO support_git_documents VALUES (1,'git','docs/warning.md','doc')").Error)
	require.NoError(t, db.Create(&types.KnowledgeBase{ID: "git", TenantID: 1, Name: "Git", Type: "document"}).Error)
	const body = "禁止重启\n禁止切换。"
	meta, err := types.NewManualKnowledgeMetadata(body, types.ManualKnowledgeStatusPublish, 1).ToJSON()
	require.NoError(t, err)
	doc := types.Knowledge{ID: "doc", Type: types.KnowledgeTypeManual, FileName: "warning.md", TenantID: 1, KnowledgeBaseID: "git",
		ParseStatus: "completed", EnableStatus: "enabled", Metadata: meta, CustomMetadata: types.JSON(`{"git_path":"docs/warning.md"}`)}
	require.NoError(t, db.Create(&doc).Error)
	for i, c := range []types.Chunk{
		{ID: "first", Content: "禁止重启\n", StartAt: 0, EndAt: 5},
		{ID: "second", Content: "表头\n重启\n禁止切换。", StartAt: 2, EndAt: 10},
	} {
		c.TenantID, c.KnowledgeID, c.KnowledgeBaseID, c.IndexStatus, c.ChunkType, c.ChunkIndex = 1, "doc", "git", "ready", "text", i
		require.NoError(t, db.Create(&c).Error)
	}
	scope := map[string]bool{"all": true}
	call("POST", "", map[string]any{"code": "NSAG", "name": "网关", "enabled": true, "resources": []map[string]any{{"kind": "document", "ref": "git", "scope": scope}}}, 200)
	req := map[string]any{"kb_id": "git", "purpose": "answer"}
	r := call("POST", "/nsag/review", req, 200)
	req["revision"], req["fingerprint"], req["items"] = r["revision"], r["fingerprint"], []any{map[string]any{"id": "document:doc", "scope": scope}}
	call("PUT", "/nsag/review", req, 200)

	var cache publication.Cache
	ctx := t.Context()
	approved, err := cache.Load(ctx, db, 1, "D")
	require.NoError(t, err)
	q := retrieval.Query{ProductID: "nsag", Purpose: "answer"}
	page, err := approved.Engine.ReadGitDocument(ctx, q, "doc", 1)
	require.NoError(t, err)
	require.Equal(t, body, page.Passages[0].Excerpt+page.Passages[1].Excerpt)
	for name, sql := range map[string]string{
		"first segment loses negation":      "UPDATE chunks SET end_at=3 WHERE id='first'",
		"final segment loses negation":      "UPDATE chunks SET end_at=8 WHERE id='second'",
		"overlap consumes synthetic header": "UPDATE chunks SET start_at=1 WHERE id='second'",
		"tracking path":                     "UPDATE support_git_documents SET path='docs/other.md'",
		"import path":                       "UPDATE knowledges SET custom_metadata=json_set(custom_metadata,'$.git_path','docs/other.md')",
		"uncovered tail":                    "UPDATE knowledges SET metadata=json_set(metadata,'$.content',json_extract(metadata,'$.content') || '还有后文')",
	} {
		t.Run(name, func(t *testing.T) {
			tx := db.Begin()
			require.NoError(t, tx.Error)
			defer tx.Rollback()
			require.NoError(t, tx.Exec(sql).Error)
			changed, err := cache.Load(ctx, tx, 1, "D")
			require.ErrorContains(t, err, "请刷新后重新核对")
			require.Nil(t, changed.Engine)
		})
	}
}
