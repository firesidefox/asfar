package gitknowledge

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/gitlinks"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/database"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const manual = "00_产品事实/密码安全/操作 指南.md"

type fixture struct {
	t          *testing.T
	ctx        context.Context
	db         *gorm.DB
	repo, work string
}

func setup(t *testing.T) *fixture {
	dir := t.TempDir()
	file := filepath.Join(dir, "tmp-20261217-git-sync.db")
	require.NoError(t, database.RunMigrationsWithOptions("sqlite3://unused", database.MigrationOptions{SQLiteDBPath: file}))
	db, err := database.OpenSQLite(file, &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.CloseDB(db) })
	ctx := context.WithValue(t.Context(), types.TenantIDContextKey, uint64(42))
	ctx = context.WithValue(ctx, types.UserIDContextKey, "owner")
	require.NoError(t, db.Create(&types.KnowledgeBase{TenantID: 42, ID: "kb", Name: "NSAG",
		Type: types.KnowledgeBaseTypeDocument, IndexingStrategy: types.IndexingStrategy{KeywordEnabled: true}}).Error)
	f := &fixture{t: t, ctx: ctx, db: db, repo: filepath.Join(dir, "tmp-20261217-knowledge.git"), work: filepath.Join(dir, "tmp-20261217-files")}
	require.NoError(t, os.Mkdir(f.work, 0700))
	f.git("init", "--bare", "--quiet", f.repo)
	return f
}

func (f *fixture) git(args ...string) string {
	f.t.Helper()
	cmd := exec.CommandContext(f.ctx, "git", args...)
	cmd.Env = []string{"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_DIR=" + f.repo, "GIT_WORK_TREE=" + f.work,
		"GIT_AUTHOR_NAME=fixture", "GIT_AUTHOR_EMAIL=fixture@example.test", "GIT_COMMITTER_NAME=fixture", "GIT_COMMITTER_EMAIL=fixture@example.test"}
	if args[0] == "init" {
		cmd.Env = cmd.Env[:2]
	}
	cmd.Dir = f.work
	var diagnostics strings.Builder
	cmd.Stderr = &diagnostics
	out, err := cmd.Output()
	require.NoError(f.t, err, "%s", diagnostics.String())
	return strings.TrimSpace(string(out))
}

func (f *fixture) write(name, body string) {
	f.t.Helper()
	file := filepath.Join(f.work, name)
	require.NoError(f.t, os.MkdirAll(filepath.Dir(file), 0700))
	require.NoError(f.t, os.WriteFile(file, []byte(body), 0600))
}

func (f *fixture) commit() string {
	f.git("add", "-A")
	return f.git("commit-tree", f.git("write-tree"), "-m", "fixture")
}

func (f *fixture) sync(commit string) (r Report, err error) {
	err = f.db.Transaction(func(tx *gorm.DB) error {
		var e error
		r, e = Sync(f.ctx, tx, "kb", f.repo, commit)
		return e
	})
	return
}

func (f *fixture) document(id string) types.Knowledge {
	var doc types.Knowledge
	require.NoError(f.t, f.db.Take(&doc, "id=?", id).Error)
	return doc
}

func TestGitLinkImportAndRefresh(t *testing.T) {
	f := setup(t)
	const target = "00_产品事实/密码安全/诊断.md"
	const links = "[关联](诊断.md#定位) [另一章](诊断.md#复测)"
	raw := strings.Repeat("操作前请先确认设备状态。\n\n", 220) + links + " [越界](../../20_研发工作/内部.md)"
	f.write(manual, raw)
	f.write(target, "# 定位\n查看设备信息\n# 复测\n复查结果")
	sha := f.commit()
	first, err := f.sync(sha)
	require.NoError(t, err)
	id := first.Paths[manual]
	parts := func() []types.Chunk {
		var chunks []types.Chunk
		require.NoError(t, f.db.Where("knowledge_id=?", id).Order("chunk_index").Find(&chunks).Error)
		return chunks
	}
	expected := types.JSON(gitlinks.Encode(manual, []byte(links), documentPath))
	require.NotEmpty(t, expected)
	current := parts()
	require.Greater(t, len(current), 1)
	require.Equal(t, expected, current[0].Metadata)
	for _, c := range current[1:] {
		require.Empty(t, c.Metadata)
	}

	// Simulate the legacy importer, including the fingerprint it would have saved.
	var tracked source
	require.NoError(t, f.db.Take(&tracked, "knowledge_id=?", id).Error)
	setMetadata := func(meta types.JSON) {
		require.NoError(t, f.db.Model(&current[0]).UpdateColumn("metadata", meta).Error)
		hash, err := tracked.fingerprint(f.db)
		require.NoError(t, err)
		require.NoError(t, f.db.Model(&tracked).UpdateColumn("fingerprint", hash).Error)
	}
	setMetadata(nil)
	f.summarize(id)
	doc, before := f.document(id), parts()
	require.Empty(t, before[0].Metadata)
	again, err := f.sync(sha)
	require.NoError(t, err)
	require.Equal(t, 2, again.Unchanged)
	require.Equal(t, before, parts())
	refresh := func(commit string) (out Report, err error) {
		err = f.db.Transaction(func(tx *gorm.DB) error {
			var e error
			out, e = RefreshLinks(f.ctx, tx, "kb", f.repo, commit)
			return e
		})
		return
	}
	f.write(target, "另一个版本")
	_, err = refresh(f.commit())
	require.Error(t, err)
	require.Equal(t, before, parts())
	updated, err := refresh(sha)
	require.NoError(t, err)
	require.Equal(t, Report{Paths: first.Paths, Blobs: first.Blobs, Updated: 1, Unchanged: 1}, updated)
	before[0].Metadata = expected
	require.Equal(t, before, parts())
	require.Equal(t, doc, f.document(id))
	for _, check := range []func(string) (Report, error){refresh, f.sync} {
		got, err := check(sha)
		require.NoError(t, err)
		require.Equal(t, again, got)
	}
	// Only the exact old first-link projection of the same blob is ours.
	legacy := types.JSON(gitlinks.Encode(manual, []byte("[关联](诊断.md#定位)"), documentPath))
	require.NotEqual(t, expected, legacy)
	setMetadata(legacy)
	updated, err = refresh(sha)
	require.NoError(t, err)
	require.Equal(t, 1, updated.Updated)
	require.Equal(t, before, parts())
	require.Equal(t, doc, f.document(id))
	repeated, err := refresh(sha)
	require.NoError(t, err)
	require.Equal(t, again, repeated)
	edited := types.JSON(gitlinks.Encode(manual, []byte("[改过](诊断.md#复测)"), documentPath))
	setMetadata(edited)
	_, err = refresh(sha)
	require.ErrorIs(t, err, ErrConflict)
	require.Equal(t, edited, parts()[0].Metadata)
	custom := types.JSON(`{"custom":"preserve"}`)
	setMetadata(custom)
	_, err = refresh(sha)
	require.ErrorIs(t, err, ErrConflict)
	require.Equal(t, custom, parts()[0].Metadata)
	require.NoError(t, f.db.Model(&current[0]).UpdateColumn("metadata", nil).Error)
	_, err = refresh(sha)
	require.ErrorIs(t, err, ErrConflict)
	setMetadata(expected)
	f.write(manual, "已经没有关联文档")
	changed, err := f.sync(f.commit())
	require.NoError(t, err)
	require.Equal(t, 2, changed.Updated)
	require.Empty(t, parts()[0].Metadata)
}

func TestIncrementalSync(t *testing.T) {
	f := setup(t)
	for _, name := range []string{"20_研发工作/private.md", "AGENTS.md", "00_产品事实/脚本/a.md", "10_现场支持/source-material/input.md",
		"10_现场支持/_素材/input.md", "10_现场支持/uploads/input.md", "00_产品事实/script.py", "10_现场支持/.agents/a.md",
		"10_现场支持/AGENTS.md", "10_现场支持/token=example.md", "10_现场支持/scripts/test.md"} {
		f.write(name, "not a document")
	}
	f.write("00_产品事实/binary.md", "bin\x00ary")
	f.write("10_现场支持/empty.md", "   ")
	f.write(manual, "# 诊断向导\n操作：旧版诊断。\n检查密码机连接。\n密码=never-show\nhttps://invalid.test/never-show\n192.168.100.8\n")
	const support = "10_现场支持/诊断.md"
	f.write(support, "旧名手册里的售后资料")
	require.NoError(t, os.Symlink("../20_研发工作/private.md", filepath.Join(f.work, "10_现场支持/link.md")))
	sha := f.commit()
	f.write(manual, "新版本已改为导出日志")
	_, err := Check(f.ctx, f.db, "kb", f.repo, sha)
	require.ErrorIs(t, err, ErrNeedsWrite)
	require.False(t, f.db.Migrator().HasTable(&source{}))
	first, err := f.sync(sha)
	require.NoError(t, err)
	require.Equal(t, 2, first.Added)
	require.Len(t, first.Paths, 2)
	require.Equal(t, f.git("rev-parse", sha+":"+manual), first.Blobs[manual])
	id := first.Paths[manual]
	doc := f.document(id)
	require.Contains(t, string(doc.Metadata), "密码机连接")
	require.Contains(t, string(doc.CustomMetadata), sha)
	require.Contains(t, string(doc.CustomMetadata), manual)
	require.Contains(t, string(doc.CustomMetadata), first.Blobs[manual])
	require.Equal(t, "00_产品事实/密码安全", doc.FolderPath)
	require.NotContains(t, string(doc.Metadata), "never-show")
	require.NotContains(t, string(doc.Metadata), "192.168.100.8")
	load := func() retrieval.Binding {
		draft, err := retrieval.ReadDraft(f.ctx, f.db, 42, "kb")
		require.NoError(t, err)
		for _, item := range draft.Items {
			require.False(t, item.Approved)
			require.NotContains(t, item.Content, "never-show")
		}
		return draft
	}
	before := load()
	require.Len(t, before.Items, 2)
	indexed := func(query string, want int64) {
		var n int64
		require.NoError(t, f.db.Table("lite_embeddings").Where("content LIKE ?", "%"+query+"%").Count(&n).Error)
		require.Equal(t, want, n)
		if f.db.Migrator().HasTable("lite_embeddings_fts") {
			require.NoError(t, f.db.Raw("SELECT count(*) FROM lite_embeddings_fts WHERE lite_embeddings_fts MATCH ?", query).Scan(&n).Error)
			require.Equal(t, want, n)
		}
	}
	indexed("旧版", 1)
	indexed("旧名", 1)
	again, err := f.sync(sha)
	require.NoError(t, err)
	require.Equal(t, 2, again.Unchanged)
	require.Equal(t, first.Paths, again.Paths)
	checked, err := Check(f.ctx, f.db, "kb", f.repo, sha)
	require.NoError(t, err, "ignored binary and empty files must not require a writer")
	require.Equal(t, again, checked)
	require.Equal(t, before, load())
	require.Equal(t, doc.UpdatedAt, f.document(id).UpdatedAt)

	const renamed = "10_现场支持/新名.md"
	require.NoError(t, os.Rename(filepath.Join(f.work, support), filepath.Join(f.work, renamed)))
	changed := f.commit()
	_, err = Check(f.ctx, f.db, "kb", f.repo, changed)
	require.ErrorIs(t, err, ErrNeedsWrite)
	require.Equal(t, before, load())
	next, err := f.sync(changed)
	require.NoError(t, err)
	require.Equal(t, 1, next.Added)
	require.Equal(t, 1, next.Removed)
	require.Equal(t, 1, next.Updated)
	require.Equal(t, id, next.Paths[manual])
	require.NotEqual(t, first.Paths[support], next.Paths[renamed])
	require.NotContains(t, next.Paths, support)
	require.NotEqual(t, before, load())
	indexed("旧版", 0)
	indexed("导出", 1)
	require.NoError(t, os.Remove(filepath.Join(f.work, renamed)))
	final, err := f.sync(f.commit())
	require.NoError(t, err)
	require.Equal(t, 1, final.Removed)
	require.Equal(t, 1, final.Unchanged)
	indexed("旧名", 0)
	require.Len(t, load().Items, 1)
}

// Match the separate derived chunk written by WeKnora's document summarizer.
func (f *fixture) summarize(id string) {
	f.t.Helper()
	var chunks []types.Chunk
	require.NoError(f.t, f.db.Where("knowledge_id=? AND chunk_type=?", id, types.ChunkTypeText).
		Order("chunk_index").Find(&chunks).Error)
	require.NotEmpty(f.t, chunks)
	require.NoError(f.t, f.db.Model(&types.Knowledge{}).Where("id=?", id).Updates(map[string]any{
		"description": "派生的文档摘要", "profile": &types.KnowledgeProfile{Gist: "自动概述"},
		"summary_status": types.SummaryStatusCompleted,
	}).Error)
	require.NoError(f.t, f.db.Create(&types.Chunk{
		ID: "summary-" + chunks[0].ID, TenantID: 42, KnowledgeBaseID: "kb", KnowledgeID: id,
		ChunkType: types.ChunkTypeSummary, ChunkIndex: chunks[len(chunks)-1].ChunkIndex + 1,
		ParentChunkID: chunks[0].ID, IsEnabled: true, Content: "# Summary\n自动概述\n\n派生的文档摘要",
	}).Error)
}

func TestSyncPreservesGeneratedSummaryWithoutImportingIt(t *testing.T) {
	f := setup(t)
	f.write(manual, "操作指南")
	sha := f.commit()
	initial, err := f.sync(sha)
	require.NoError(t, err)
	id := initial.Paths[manual]
	before, err := retrieval.ReadDraft(f.ctx, f.db, 42, "kb")
	require.NoError(t, err)
	f.summarize(id)
	again, err := f.sync(sha)
	require.NoError(t, err)
	require.Equal(t, 1, again.Unchanged)
	require.Equal(t, initial.Paths, again.Paths)
	require.Equal(t, "派生的文档摘要", f.document(id).Description)
	after, err := retrieval.ReadDraft(f.ctx, f.db, 42, "kb")
	require.NoError(t, err)
	require.Equal(t, before, after)
}

func TestSyncInvalidatesSummaryOnlyWhenSourceChanges(t *testing.T) {
	f := setup(t)
	f.write(manual, "初版操作")
	initial, err := f.sync(f.commit())
	require.NoError(t, err)
	id := initial.Paths[manual]
	f.summarize(id)

	f.write(manual, "修订后的操作")
	sha := f.commit()
	updated, err := f.sync(sha)
	require.NoError(t, err)
	require.Equal(t, 1, updated.Updated)
	doc := f.document(id)
	require.Contains(t, string(doc.Metadata), "修订后的操作")
	require.Empty(t, doc.Description)
	require.Nil(t, doc.Profile)
	require.Equal(t, types.SummaryStatusNone, doc.SummaryStatus)

	f.summarize(id)
	again, err := f.sync(sha)
	require.NoError(t, err)
	require.Equal(t, 1, again.Unchanged)
}

func TestGeneratedSummaryDoesNotMaskManualChanges(t *testing.T) {
	f := setup(t)
	f.write(manual, "原始正文")
	initial, err := f.sync(f.commit())
	require.NoError(t, err)
	id := initial.Paths[manual]
	f.summarize(id)
	f.write(manual, "上游修订")
	sha := f.commit()
	for name, edit := range map[string]string{
		"title":       "UPDATE knowledges SET title='人工标题' WHERE id=?",
		"description": "UPDATE knowledges SET description='人工说明' WHERE id=?",
		"summary":     "UPDATE chunks SET content='人工摘要' WHERE knowledge_id=? AND chunk_type='summary'",
		"revision":    "UPDATE chunks SET content_revision=1 WHERE knowledge_id=? AND chunk_type='summary'",
		"body":        "UPDATE chunks SET content='人工正文' WHERE knowledge_id=? AND chunk_type='text'",
		"source":      "UPDATE chunks SET source_content='变更原文' WHERE knowledge_id=? AND chunk_type='text'",
	} {
		t.Run(name, func(t *testing.T) {
			tx := f.db.Begin()
			defer tx.Rollback()
			result := tx.Exec(edit, id)
			require.NoError(t, result.Error)
			require.EqualValues(t, 1, result.RowsAffected)
			_, err := Sync(f.ctx, tx, "kb", f.repo, sha)
			require.ErrorIs(t, err, ErrConflict)
		})
	}
}

func TestEditConflictsAndInvalidInputs(t *testing.T) {
	f := setup(t)
	f.write(manual, "初始版本说明")
	sha := f.commit()
	for _, invalid := range []string{"HEAD", "--all", sha[:8], strings.Repeat("0", 40), f.git("rev-parse", sha+":"+manual)} {
		_, err := f.sync(invalid)
		require.Error(t, err)
	}
	_, err := Sync(context.WithValue(f.ctx, types.TenantIDContextKey, uint64(43)), f.db, "kb", f.repo, sha)
	require.Error(t, err)
	initial, err := f.sync(sha)
	require.NoError(t, err)
	id := initial.Paths[manual]
	require.NoError(t, f.db.Model(&types.Chunk{}).Where("knowledge_id=?", id).Update("content", "保留人工修改").Error)
	_, err = Check(f.ctx, f.db, "kb", f.repo, sha)
	require.ErrorIs(t, err, ErrConflict, "even the same commit must check for native edits")
	f.write(manual, "上游更新")
	out, err := f.sync(f.commit())
	require.ErrorIs(t, err, ErrConflict)
	require.Empty(t, out.Paths)
	var chunk types.Chunk
	require.NoError(t, f.db.Take(&chunk, "knowledge_id=?", id).Error)
	require.Equal(t, "保留人工修改", chunk.Content)
}

func TestSyncRejectsTrackingDrift(t *testing.T) {
	f := setup(t)
	f.write(manual, "旧版资料")
	f.write("10_现场支持/另一篇.md", "保留资料")
	before, err := f.sync(f.commit())
	require.NoError(t, err)
	id := before.Paths[manual]
	f.write(manual, "新版资料")
	updated := f.commit()
	require.NoError(t, os.Remove(filepath.Join(f.work, manual)))
	withdrawn := f.commit()
	for _, tc := range []struct {
		name, commit, edit string
		args               []any
	}{
		{"wrong_blob", updated, "UPDATE support_git_documents SET blob=? WHERE knowledge_id=?", []any{f.git("rev-parse", updated+":"+manual), id}},
		{"missing_row", withdrawn, "DELETE FROM support_git_documents WHERE knowledge_id=?", []any{id}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := f.db.Begin()
			defer tx.Rollback()
			result := tx.Exec(tc.edit, tc.args...)
			require.NoError(t, result.Error)
			require.EqualValues(t, 1, result.RowsAffected)
			_, err := Check(f.ctx, tx, "kb", f.repo, tc.commit)
			require.ErrorIs(t, err, ErrConflict)
			_, err = Sync(f.ctx, tx, "kb", f.repo, tc.commit)
			require.ErrorIs(t, err, ErrConflict)
		})
	}
}

func TestRollbackAndWithdrawalPreserveOtherDocuments(t *testing.T) {
	f := setup(t)
	local := types.Knowledge{TenantID: 42, KnowledgeBaseID: "kb", Type: types.KnowledgeTypeManual, Title: "手工补充"}
	require.NoError(t, f.db.Create(&local).Error)
	f.write(manual, "Git 初稿")
	before, err := f.sync(f.commit())
	require.NoError(t, err)
	require.Len(t, before.Paths, 1)
	id := before.Paths[manual]
	var original types.Chunk
	require.NoError(t, f.db.Take(&original, "knowledge_id=?", id).Error)

	f.write(manual, "Git 修订版")
	sha := f.commit()
	rejected := errors.New("publication rejected")
	err = f.db.Transaction(func(tx *gorm.DB) error {
		if _, err := Sync(f.ctx, tx, "kb", f.repo, sha); err != nil {
			return err
		}
		return rejected
	})
	require.ErrorIs(t, err, rejected)
	require.Contains(t, string(f.document(id).Metadata), "Git 初稿")
	var count int64
	require.NoError(t, f.db.Table("lite_embeddings").Where("chunk_id=?", original.ID).Count(&count).Error)
	require.EqualValues(t, 1, count)
	updated, err := f.sync(sha)
	require.NoError(t, err)
	require.Equal(t, 1, updated.Updated)
	require.Contains(t, string(f.document(id).Metadata), "Git 修订版")
	var replacement types.Chunk
	require.NoError(t, f.db.Take(&replacement, "knowledge_id=?", id).Error)
	require.NotEqual(t, original.ID, replacement.ID)
	require.NotEqual(t, before.Blobs[manual], updated.Blobs[manual])

	// A path replaced with non-document content must no longer provide evidence.
	f.write(manual, "version https://git-lfs.github.com/spec/v1\noid sha256:example")
	removed, err := f.sync(f.commit())
	require.NoError(t, err)
	require.Equal(t, 1, removed.Removed)
	require.Empty(t, removed.Paths)
	require.Equal(t, local.Title, f.document(local.ID).Title)
	require.NoError(t, f.db.Table("lite_embeddings").Where("knowledge_id=?", id).Count(&count).Error)
	require.Zero(t, count)
}
