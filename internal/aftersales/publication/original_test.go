package publication_test

import (
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/aftersales/publication"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/stretchr/testify/require"
)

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
