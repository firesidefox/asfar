package publication_test

import (
	"encoding/json"
	"testing"

	"github.com/Tencent/WeKnora/internal/aftersales/gitlinks"
	"github.com/Tencent/WeKnora/internal/aftersales/publication"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/stretchr/testify/require"
)

func TestGitDocumentNavigationSurvivesRedactionButRequiresFullApproval(t *testing.T) {
	db, call := reviewAPI(t)
	require.NoError(t, db.Exec("CREATE TABLE IF NOT EXISTS support_git_documents(tenant_id integer,kb_id text,path text,knowledge_id text)").Error)
	require.NoError(t, db.Create(&types.KnowledgeBase{ID: "git", TenantID: 1, Name: "Git", Type: "document"}).Error)
	const path = "docs/guide.md"
	raw := []byte("[原始标题](密码机/verify.md#连接-SSL) [内部](private.md#raw-secret) [撤销](gone.md)")
	meta := gitlinks.Encode(path, raw, func(string) bool { return true })
	all := map[string]any{"all": true}
	scoped := map[string]any{"include": []string{"7.0.29.2"}}
	var approved []any
	for _, d := range []struct {
		id, path, content string
		meta              []byte
		scope             map[string]any
	}{
		{"guide", path, "操作指南\n[说明](【已隐藏】\n[错误目标](wrong.md)", meta, all},
		{"target", "docs/密码机/verify.md", "第一节\n## 连接 SSL\n只读查看结果", nil, scoped},
		{"other", "docs/other/verify.md", "其他目录下同名文档", nil, all},
		{"old", "docs/gone.md", "未批准文档", nil, nil},
		{"wrong", "docs/wrong.md", "过滤后的意外链接", nil, all},
		{"private", "docs/private.md", "只公开了这句话，没有原始锚点", nil, all},
	} {
		require.NoError(t, db.Exec("INSERT INTO support_git_documents(tenant_id,kb_id,path,knowledge_id) VALUES (1,'git',?,?)", d.path, d.id).Error)
		require.NoError(t, db.Create(&types.Knowledge{ID: d.id, FileName: d.id + ".md", TenantID: 1, KnowledgeBaseID: "git", ParseStatus: "completed", EnableStatus: "enabled"}).Error)
		c := types.Chunk{ID: "c-" + d.id, TenantID: 1, KnowledgeBaseID: "git", KnowledgeID: d.id, Content: d.content, Metadata: d.meta, ChunkType: "text", IndexStatus: "ready", EndAt: len([]rune(d.content))}
		require.NoError(t, db.Create(&c).Error)
		if d.scope != nil {
			approved = append(approved, map[string]any{"id": "document:" + d.id, "scope": d.scope})
		}
	}
	call("POST", "", map[string]any{"code": "NSAG", "name": "网关", "enabled": true, "resources": []any{map[string]any{"kind": "document", "ref": "git", "scope": all}}}, 200)
	req := map[string]any{"kb_id": "git", "purpose": "answer"}
	r := call("POST", "/nsag/review", req, 200)
	req["revision"], req["fingerprint"], req["items"] = r["revision"], r["fingerprint"], approved
	call("PUT", "/nsag/review", req, 200)
	snap, err := publication.Load(t.Context(), db, 1, "D")
	require.NoError(t, err)
	for _, v := range []string{"7.0.29.2", "", "7.0.21.27"} {
		q := retrieval.Query{ProductID: "nsag", Purpose: "answer", Version: v}
		page, err := snap.Engine.ReadGitDocument(t.Context(), q, "guide", 1)
		require.NoError(t, err)
		public, err := json.Marshal(page)
		require.NoError(t, err)
		for _, s := range []string{"原始标题", "docs/密码机", "raw-secret", "git_links", gitlinks.Key("docs/private.md")} {
			require.NotContains(t, string(public), s)
		}
		want := []retrieval.RelatedDocument{{DocumentID: "private", Title: "private.md"}}
		if v == "7.0.29.2" {
			want = append([]retrieval.RelatedDocument{{DocumentID: "target", Title: "target.md", Anchor: "连接-ssl", Start: 1}}, want...)
		}
		require.Equal(t, want, page.Related, v)
	}
	// Changing the relationships alone must invalidate the source's approval.
	require.NoError(t, db.Model(&types.Chunk{}).Where("id=?", "c-guide").Update("metadata", nil).Error)
	changed, err := publication.Load(t.Context(), db, 1, "D")
	require.NoError(t, err)
	_, err = changed.Engine.ReadGitDocument(t.Context(), retrieval.Query{ProductID: "nsag", Purpose: "answer"}, "guide", 1)
	require.Error(t, err)
}
