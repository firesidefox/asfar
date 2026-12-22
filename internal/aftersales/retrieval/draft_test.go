package retrieval_test

import (
	"context"
	"testing"

	r "github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func draftDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, db.AutoMigrate(&types.KnowledgeBase{}, &types.Knowledge{}, &types.Chunk{}, &types.WikiPage{}))
	return db
}

func TestReadDraftIsolatedUnapprovedSnapshot(t *testing.T) {
	db := draftDB(t)
	ctx := context.Background()
	kb := types.KnowledgeBase{ID: "docs", TenantID: 7, Type: "document", IndexingStrategy: types.IndexingStrategy{WikiEnabled: true}}
	require.NoError(t, db.Create(&kb).Error)
	for _, test := range []struct {
		id, base string
		tenant   uint64
		state    string
	}{
		{"d", "docs", 7, "enabled"}, {"other", "docs", 8, "enabled"}, {"next", "docs2", 7, "enabled"}, {"off", "docs", 7, "disabled"},
	} {
		doc := types.Knowledge{ID: test.id, FileName: "系统诊断", TenantID: test.tenant, KnowledgeBaseID: test.base, ParseStatus: "completed", EnableStatus: test.state}
		require.NoError(t, db.Create(&doc).Error)
	}
	for _, test := range []struct {
		id, doc, base string
		tenant        uint64
		kind          types.ChunkType
		index         string
	}{
		{"c", "d", "docs", 7, "text", "ready"}, {"unrelated", "d", "docs", 8, "text", "ready"},
		{"another", "d", "docs2", 7, "text", "ready"}, {"bad-parent", "other", "docs", 7, "text", "ready"},
		{"wrong-kb", "next", "docs", 7, "text", "ready"}, {"disabled", "off", "docs", 7, "text", "ready"},
		{"f", "d", "docs", 7, "text", "failed"}, {"generated", "d", "docs", 7, "summary", "ready"},
		{"deleted", "d", "docs", 7, "text", "ready"}, {"hidden", "d", "docs", 7, "text", "ready"},
	} {
		chunk := types.Chunk{ID: test.id, TenantID: test.tenant, KnowledgeBaseID: test.base, KnowledgeID: test.doc, Content: "导出日志", ChunkType: test.kind, IndexStatus: test.index, Status: int(types.ChunkStatusIndexed)}
		if test.id == "c" {
			// Native text ingests set index_status=ready but leave status at zero.
			chunk.Status = int(types.ChunkStatusDefault)
		}
		require.NoError(t, db.Create(&chunk).Error)
	}
	require.NoError(t, db.Where("id=?", "deleted").Delete(&types.Chunk{}).Error)
	require.NoError(t, db.Model(&types.Chunk{}).Where("id=?", "hidden").Update("is_enabled", false).Error)
	for _, test := range []struct {
		id, base       string
		tenant         uint64
		source, status string
	}{
		{"page", "docs", 7, "d", "published"}, {"other-page", "docs", 8, "d", "published"},
		{"next-page", "docs2", 7, "d", "published"}, {"invalid", "docs", 7, "other", "published"},
		{"draft", "docs", 7, "d", "draft"},
	} {
		page := types.WikiPage{ID: test.id, Slug: test.id, TenantID: test.tenant, KnowledgeBaseID: test.base, Title: "日志", Content: "日志导出流程", SourceRefs: types.StringArray{test.source + "|系统诊断"}, ChunkRefs: types.StringArray{"c"}, Status: test.status}
		require.NoError(t, db.Create(&page).Error)
	}

	for _, tenant := range []uint64{0, 8} {
		_, err := r.ReadDraft(ctx, db, tenant, "docs")
		require.Error(t, err)
	}
	_, err := r.ReadDraft(context.WithValue(ctx, types.TenantIDContextKey, uint64(8)), db, 7, "docs")
	require.Error(t, err)
	draft, err := r.ReadDraft(ctx, db, 7, "docs")
	require.NoError(t, err)
	require.Equal(t, "docs", draft.KBID)
	require.Zero(t, draft.Scope)
	require.Len(t, draft.Items, 2)
	c, page := draft.Items[0], draft.Items[1]
	require.Equal(t, "c", c.ID)
	require.Equal(t, "系统诊断", c.Title)
	require.NotEmpty(t, c.Revision)
	require.False(t, c.Approved)
	require.Equal(t, "page", page.ID)
	require.False(t, page.Approved)
	require.Equal(t, []r.Source{{ID: c.ID, Revision: c.Revision}}, page.Sources)
	require.Empty(t, page.SourceID)
	require.Empty(t, page.PassageRef)
	require.NoError(t, db.Model(&types.Chunk{}).Where("id=?", "c").Update("content", "修改后").Error)
	revised, err := r.ReadDraft(ctx, db, 7, "docs")
	require.NoError(t, err)
	require.NotEqual(t, c.Revision, revised.Items[0].Revision)
	require.NotEqual(t, page.Revision, revised.Items[1].Revision)
}

func TestReadDraftFAQ(t *testing.T) {
	db := draftDB(t)
	ctx := context.Background()
	require.NoError(t, db.Create(&types.KnowledgeBase{ID: "faq", TenantID: 7, Type: "faq"}).Error)
	require.NoError(t, db.Create(&types.Knowledge{ID: "container", TenantID: 7, KnowledgeBaseID: "faq", Type: "faq", EnableStatus: "enabled", ParseStatus: "completed"}).Error)
	c := types.Chunk{ID: "item", TenantID: 7, KnowledgeBaseID: "faq", KnowledgeID: "container", ChunkType: "faq", Status: int(types.ChunkStatusIndexed)}
	meta := &types.FAQChunkMetadata{StandardQuestion: "如何导出日志", SimilarQuestions: []string{"日志导出"}, Answers: []string{"进入系统诊断"}}
	require.NoError(t, c.SetFAQMetadata(meta))
	require.NoError(t, db.Create(&c).Error)
	draft, err := r.ReadDraft(ctx, db, 7, "faq")
	require.NoError(t, err)
	require.Len(t, draft.Items, 1)
	i := draft.Items[0]
	require.Equal(t, "faq", i.Kind)
	require.False(t, i.Approved)
	require.Equal(t, meta.StandardQuestion, i.Title)
	require.Equal(t, meta.SimilarQuestions, i.Aliases)
	require.Equal(t, "进入系统诊断", i.Content)
	require.Equal(t, []string{}, i.Negatives)
	meta.NegativeQuestions = []string{"如何删除日志"}
	require.NoError(t, c.SetFAQMetadata(meta))
	require.NoError(t, db.Save(&c).Error)
	updated, err := r.ReadDraft(ctx, db, 7, "faq")
	require.NoError(t, err)
	require.NotEqual(t, i.Revision, updated.Items[0].Revision)
	require.Equal(t, meta.NegativeQuestions, updated.Items[0].Negatives)
	// A KB setting can change while the same FAQ row remains untouched.
	previous := updated.Items[0].Revision
	for _, mode := range []string{
		`{"index_mode":"question_only","question_index_mode":"combined"}`,
		`{"index_mode":"question_answer","question_index_mode":"combined"}`,
		`{"index_mode":"question_answer","question_index_mode":"separate"}`,
	} {
		require.NoError(t, db.Model(&types.KnowledgeBase{}).Where("id=?", "faq").Update("faq_config", mode).Error)
		draft, err := r.ReadDraft(ctx, db, 7, "faq")
		require.NoError(t, err)
		require.NotEqual(t, previous, draft.Items[0].Revision)
		previous = draft.Items[0].Revision
	}
	require.NoError(t, db.Model(&c).Update("metadata", nil).Error)
	_, err = r.ReadDraft(ctx, db, 7, "faq")
	require.Error(t, err)
}
