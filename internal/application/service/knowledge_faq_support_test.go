package service

import (
	"testing"

	"github.com/firesidefox/asfar/internal/application/repository"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/firesidefox/asfar/internal/types/interfaces"
	"github.com/hibiken/asynq"
	"github.com/stretchr/testify/require"
)

func supportFAQFixture(t *testing.T) (*faqAdmissionFixture, types.FAQEntryPayload) {
	t.Helper()
	f := newFAQAdmissionFixture(t)
	f.svc.chunkRepo = repository.NewChunkRepository(f.db)
	require.NoError(t, f.db.Exec("CREATE TABLE support_product_resources (tenant_id INTEGER, resource_ref TEXT, resource_type TEXT)").Error)
	require.NoError(t, f.db.Exec("INSERT INTO support_product_resources VALUES (7,'kb','faq')").Error)
	old := types.FAQEntryPayload{StandardQuestion: "邮件告警？", SimilarQuestions: []string{"邮件通知"}, Answers: []string{"5.x 设置页", "保存"}}
	meta, err := sanitizeFAQEntryPayload(&old)
	require.NoError(t, err)
	meta.AnswerStrategy = "" // legacy rows with the default strategy
	var c types.Chunk
	require.NoError(t, f.db.First(&c, "id=?", "one").Error)
	require.NoError(t, c.SetFAQMetadata(meta))
	c.Status = int(types.ChunkStatusIndexed)
	require.NoError(t, f.db.Save(&c).Error)
	return f, old
}

func TestSupportFAQImportProtectsMixedVersions(t *testing.T) {
	f, old := supportFAQFixture(t)
	fresh := types.FAQEntryPayload{StandardQuestion: "7.x 邮件告警", Answers: []string{"7.x 维护页"}}
	for _, mode := range []string{types.FAQBatchModeAppend, types.FAQBatchModeReplace} {
		for _, conflict := range []types.FAQEntryPayload{
			{StandardQuestion: "邮件告警", Answers: fresh.Answers},
			{StandardQuestion: "邮件告警？", Answers: []string{"保存", "5.x 设置页"}},
			{StandardQuestion: "邮件通知", Answers: fresh.Answers},
			{StandardQuestion: "7.x 其它问", SimilarQuestions: []string{"邮件告警？"}, Answers: fresh.Answers},
			{StandardQuestion: fresh.StandardQuestion, Answers: old.Answers},
		} {
			_, err := f.svc.UpsertFAQEntries(f.ctx, f.kb.ID, &types.FAQBatchUpsertPayload{Mode: mode, Entries: []types.FAQEntryPayload{fresh, conflict}})
			require.ErrorContains(t, err, "第 2")
			require.ErrorContains(t, err, "版本")
		}
	}
	require.Empty(t, f.queue.tasks)
	for _, mode := range []string{types.FAQBatchModeAppend, types.FAQBatchModeReplace} {
		id, err := f.svc.UpsertFAQEntries(f.ctx, f.kb.ID, &types.FAQBatchUpsertPayload{Mode: mode, Entries: []types.FAQEntryPayload{old, fresh}, DryRun: true})
		require.NoError(t, err)
		task := f.queue.tasks[len(f.queue.tasks)-1]
		require.NoError(t, f.svc.ProcessFAQImport(f.ctx, task))
		progress, err := f.svc.GetFAQImportProgress(f.ctx, id)
		require.NoError(t, err)
		require.Equal(t, types.FAQImportStatusCompleted, progress.Status)
	}
}

func TestSupportFAQImportRechecksBindingBeforeWrites(t *testing.T) {
	f, old := supportFAQFixture(t)
	require.NoError(t, f.db.Exec("UPDATE support_product_resources SET tenant_id=8").Error)
	old.Answers = []string{"7.x 维护页"}
	id, err := f.svc.UpsertFAQEntries(f.ctx, f.kb.ID, &types.FAQBatchUpsertPayload{Mode: "append", Entries: []types.FAQEntryPayload{old}})
	require.NoError(t, err)
	require.NoError(t, f.db.Exec("UPDATE support_product_resources SET tenant_id=7").Error)
	require.NoError(t, f.db.Model(&types.Chunk{}).Where("id=?", "one").Update("status", types.ChunkStatusStored).Error)
	require.ErrorIs(t, f.svc.ProcessFAQImport(f.ctx, f.queue.tasks[0]), asynq.SkipRetry)
	progress, err := f.svc.GetFAQImportProgress(f.ctx, id)
	require.NoError(t, err)
	require.Equal(t, types.FAQImportStatusFailed, progress.Status)
	require.Contains(t, progress.Error, "版本")
	marker, err := f.svc.getRunningFAQImportInfo(f.ctx, f.kb.ID)
	require.NoError(t, err)
	require.Nil(t, marker)
	var c types.Chunk
	require.NoError(t, f.db.First(&c, "id=?", "one").Error)
	meta, err := c.FAQMetadata()
	require.NoError(t, err)
	require.Equal(t, "5.x 设置页", meta.Answers[0])
}

func TestSupportFAQImportKeepsOriginalChunks(t *testing.T) {
	f, old := supportFAQFixture(t)
	waiting := types.FAQEntryPayload{StandardQuestion: "排队中", Answers: []string{"5.x"}}
	meta, err := sanitizeFAQEntryPayload(&waiting)
	require.NoError(t, err)
	chunk := types.Chunk{ID: "queued", SeqID: 3, TenantID: 7, KnowledgeBaseID: "kb", KnowledgeID: "faq", ChunkType: types.ChunkTypeFAQ, Status: int(types.ChunkStatusStored)}
	require.NoError(t, chunk.SetFAQMetadata(meta))
	require.NoError(t, f.db.Create(&chunk).Error)
	next := types.FAQEntryPayload{StandardQuestion: "7.x 邮件告警", Answers: []string{"7.x 维护页"}, TagID: 11}
	engine := &parentChildRetrieveEngine{}
	f.svc.retrieveEngine = &fakeFanoutRegistry{byStore: map[string]interfaces.RetrieveEngineService{*f.kb.VectorStoreID: engine}}
	f.svc.modelService = parentChildModelService{embedder: parentChildEmbedder{}}
	f.svc.chunkService = &chunkService{chunkRepository: f.chunks, knowledgeRepo: f.svc.repo, kbRepository: &imageReaderKBRepo{kb: f.kb}}

	_, err = f.svc.UpsertFAQEntries(f.ctx, f.kb.ID, &types.FAQBatchUpsertPayload{Mode: "replace", Entries: []types.FAQEntryPayload{old, next}})
	require.ErrorContains(t, err, "删除")
	disabled := false
	old.IsEnabled = &disabled
	_, err = f.svc.UpsertFAQEntries(f.ctx, f.kb.ID, &types.FAQBatchUpsertPayload{Mode: "append", Entries: []types.FAQEntryPayload{old}})
	require.ErrorContains(t, err, "冲突")
	old.IsEnabled = nil
	id, err := f.svc.UpsertFAQEntries(f.ctx, f.kb.ID, &types.FAQBatchUpsertPayload{Mode: "replace", Entries: []types.FAQEntryPayload{old, waiting, next}})
	require.NoError(t, err)
	task := f.queue.tasks[0]
	require.NoError(t, f.svc.ProcessFAQImport(f.ctx, task))
	require.NoError(t, f.svc.ProcessFAQImport(f.ctx, task))
	progress, err := f.svc.GetFAQImportProgress(f.ctx, id)
	require.NoError(t, err)
	require.Equal(t, 1, progress.AddedCount)
	require.Equal(t, 2, progress.SkippedCount)
	var kept types.Chunk
	require.NoError(t, f.db.First(&kept, "id=?", "queued").Error)
	require.Equal(t, int(types.ChunkStatusStored), kept.Status)
	var indexed types.Chunk
	require.NoError(t, f.db.First(&indexed, "id=?", "one").Error)
	require.True(t, indexed.IsEnabled)
	require.Len(t, engine.indexed, 1)
	require.NotEqual(t, "one", engine.indexed[0].ChunkID)
}

func TestSupportFAQImportCannotMergeAfterPreflight(t *testing.T) {
	f, old := supportFAQFixture(t)
	f.svc.modelService = parentChildModelService{embedder: parentChildEmbedder{}}
	// A competing writer created the same question since preflight.
	old.Answers = []string{"7.x 维护页"}
	err := f.svc.executeFAQImport(f.ctx, "import", f.kb.ID,
		&types.FAQBatchUpsertPayload{Mode: faqInsertOnly, Entries: []types.FAQEntryPayload{old}},
		f.kb.TenantID, 0, &types.FAQImportProgress{})
	require.ErrorContains(t, err, "重新核对")
	var saved types.Chunk
	require.NoError(t, f.db.First(&saved, "id=?", "one").Error)
	meta, err := saved.FAQMetadata()
	require.NoError(t, err)
	require.Equal(t, "5.x 设置页", meta.Answers[0])
}
