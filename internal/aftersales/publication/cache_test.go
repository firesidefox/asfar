package publication_test

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/publication"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Pause a real build after its input signature has been read. A matching
// request must release its transaction while waiting for that build.
func TestConcurrentPublicationBuild(t *testing.T) {
	for _, mode := range []string{"share", "cancel-waiter", "cancel-builder", "revision"} {
		t.Run(mode, func(t *testing.T) {
			db, call := reviewAPI(t)
			product := call("POST", "", map[string]any{"code": "EDGE", "name": "旧版", "enabled": true}, 200)
			require.NoError(t, db.Exec("PRAGMA journal_mode=WAL").Error)
			var file string
			require.NoError(t, db.Raw("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&file).Error)
			require.NotEmpty(t, file)
			read := func() *gorm.DB {
				r, err := gorm.Open(sqlite.Open(file+"?mode=ro"), &gorm.Config{Logger: logger.Discard})
				require.NoError(t, err)
				conn, err := r.DB()
				require.NoError(t, err)
				t.Cleanup(func() { _ = conn.Close() })
				return r
			}
			leader, follower := read(), read()
			ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
			defer stop()
			hold, building, started := make(chan struct{}), make(chan struct{}), make(chan struct{})
			var reads atomic.Int32
			require.NoError(t, leader.Callback().Query().After("gorm:query").Register("pause", func(tx *gorm.DB) {
				if strings.Contains(tx.Statement.SQL.String(), "support_products") && reads.Add(1) == 2 {
					close(building)
					select {
					case <-hold:
					case <-ctx.Done():
					}
				}
			}))
			var first sync.Once
			require.NoError(t, follower.Callback().Query().After("gorm:query").Register("checked", func(tx *gorm.DB) {
				if strings.Contains(tx.Statement.SQL.String(), "support_products") {
					first.Do(func() { close(started) })
				}
			}))
			type result struct {
				publication.Snapshot
				err error
			}
			var cache publication.Cache
			load := func(ctx context.Context, reader *gorm.DB) <-chan result {
				out := make(chan result, 1)
				go func() { s, err := cache.Load(ctx, reader, 1, "D"); out <- result{s, err} }()
				return out
			}
			parent, cancelParent := context.WithCancel(ctx)
			defer cancelParent()
			other, cancelOther := context.WithCancel(ctx)
			defer cancelOther()
			a := load(parent, leader)
			select {
			case <-building:
			case <-ctx.Done():
				t.Fatal("builder did not start")
			}
			b := load(other, follower)
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal("reader did not check inputs")
			}
			conn, _ := follower.DB()
			require.Eventually(t, func() bool { return conn.Stats().InUse == 0 }, 2*time.Second, time.Millisecond)
			var newer publication.Snapshot
			if mode == "revision" {
				product["name"] = "新版"
				call("PUT", "/edge", product, 200)
				// A new input key must be able to build even with the old one paused.
				var err error
				newer, err = cache.Load(other, follower, 1, "D")
				require.NoError(t, err)
				require.Equal(t, "新版", newer.Products[0].Name)
			}
			if mode == "cancel-builder" {
				cancelParent()
			}
			if mode == "cancel-waiter" {
				cancelOther()
				require.ErrorIs(t, (<-b).err, context.Canceled)
			}
			close(hold)
			one := <-a
			if mode == "cancel-builder" {
				require.Error(t, one.err)
			} else {
				require.NoError(t, one.err)
			}
			if mode == "cancel-waiter" {
				return
			}
			two := <-b
			require.NoError(t, two.err)
			require.NotNil(t, two.Engine)
			switch mode {
			case "share":
				require.Same(t, one.Engine, two.Engine)
				one.Products[0].Name = "私有副本"
				require.Equal(t, "旧版", two.Products[0].Name)
			case "revision":
				require.NotEqual(t, one.ID, two.ID)
				require.Equal(t, "新版", two.Products[0].Name)
				require.Same(t, newer.Engine, two.Engine, "a slow old build must not evict the new revision")
			}
		})
	}
}

func TestCacheRevalidatesLivePublicationInputs(t *testing.T) {
	db, call := reviewAPI(t)
	ctx := t.Context()
	require.NoError(t, db.Create(&types.KnowledgeBase{ID: "manual", TenantID: 1, Name: "Manual", Type: "document"}).Error)
	require.NoError(t, db.Create(&types.Knowledge{ID: "doc", FileName: "手册", TenantID: 1, KnowledgeBaseID: "manual", ParseStatus: "completed", EnableStatus: "enabled"}).Error)
	chunk := types.Chunk{ID: "c", TenantID: 1, KnowledgeBaseID: "manual", KnowledgeID: "doc", Content: "打开诊断日志", ChunkType: "text", IndexStatus: "ready"}
	require.NoError(t, db.Create(&chunk).Error)
	scope := map[string]bool{"all": true}
	product := call("POST", "", map[string]any{"code": "EDGE", "name": "网关", "enabled": true,
		"resources": []map[string]any{{"kind": "document", "ref": "manual", "scope": scope}}}, 200)
	approve := func(yes bool) {
		in := map[string]any{"kb_id": "manual", "purpose": "answer"}
		review := call("POST", "/edge/review", in, 200)
		in["revision"], in["fingerprint"], in["items"] = review["revision"], review["fingerprint"], []any{}
		if yes {
			in["items"] = []any{map[string]any{"id": "document:doc", "scope": scope}}
		}
		call("PUT", "/edge/review", in, 200)
	}
	var cache publication.Cache
	check := func(want int) publication.Snapshot {
		s, err := cache.Load(ctx, db, 1, "D")
		require.NoError(t, err)
		fresh, err := publication.Load(ctx, db, 1, "D")
		require.NoError(t, err)
		require.Equal(t, fresh.ID, s.ID)
		got, err := s.Engine.Search(ctx, retrieval.Query{ProductID: "edge", Query: "诊断日志"})
		require.NoError(t, err)
		require.Len(t, got.Evidence, want)
		return s
	}
	check(0)
	approve(true)
	first := check(1)
	first.Products[0].Name = "局部修改"
	second := check(1)
	require.Same(t, first.Engine, second.Engine)
	require.Equal(t, "网关", second.Products[0].Name)
	// Edits may leave content_revision and timestamps unchanged.
	require.NoError(t, db.Model(&chunk).UpdateColumn("content", "新的诊断日志").Error)
	check(0)
	approve(true)
	check(1)
	require.NoError(t, db.Model(&chunk).UpdateColumn("index_status", "pending").Error)
	check(0)
	require.NoError(t, db.Model(&chunk).UpdateColumn("index_status", "ready").Error)
	before := check(1)
	approve(false)
	check(0)
	product["name"] = "修改后"
	call("PUT", "/edge", product, 200)
	after := check(0)
	require.NotEqual(t, before.Products[0].Revision, after.Products[0].Revision)
	require.Equal(t, "修改后", after.Products[0].Name)

	other, err := cache.Load(ctx, db, 2, "D")
	require.NoError(t, err)
	require.Empty(t, other.Products)
	require.NotSame(t, after.Engine, other.Engine)
	_, err = cache.Load(context.WithValue(ctx, types.TenantIDContextKey, uint64(2)), db, 1, "D")
	require.Error(t, err)
	alternate, err := cache.Load(ctx, db, 1, "B")
	require.NoError(t, err)
	require.Equal(t, "B", alternate.Engine.Group())
	require.NotSame(t, after.Engine, alternate.Engine)

	// A failed rebuild must not return a previous successful publication.
	require.NoError(t, db.Exec("UPDATE support_publication_sets SET body='{' WHERE tenant_id=1").Error)
	invalid, err := cache.Load(ctx, db, 1, "B")
	require.Error(t, err)
	require.Nil(t, invalid.Engine)
}

func TestCacheRechecksGitPathAndChunkLayout(t *testing.T) {
	db, call := reviewAPI(t)
	require.NoError(t, db.Create(&types.KnowledgeBase{ID: "git", TenantID: 1, Name: "Git", Type: "document"}).Error)
	require.NoError(t, db.Create(&types.Knowledge{ID: "doc", FileName: "说明.md", TenantID: 1, KnowledgeBaseID: "git", ParseStatus: "completed", EnableStatus: "enabled"}).Error)
	require.NoError(t, db.Create(&types.Chunk{ID: "part", TenantID: 1, KnowledgeBaseID: "git", KnowledgeID: "doc",
		Content: "说明", EndAt: 2, ChunkType: "text", IndexStatus: "ready"}).Error)
	call("POST", "", map[string]any{"code": "EDGE", "name": "网关", "enabled": true, "resources": []map[string]any{
		{"kind": "document", "ref": "git", "scope": map[string]bool{"all": true}},
	}}, 200)
	var cache publication.Cache
	load := func() *retrieval.Engine {
		s, err := cache.Load(t.Context(), db, 1, "D")
		require.NoError(t, err)
		return s.Engine
	}
	prior := load()
	for _, sql := range []string{
		"CREATE TABLE support_git_documents(tenant_id integer,kb_id text,path text,knowledge_id text)",
		"INSERT INTO support_git_documents VALUES (1,'git','docs/one.md','doc')",
		"UPDATE support_git_documents SET path='docs/two.md'",
		"UPDATE chunks SET start_at=1 WHERE id='part'",
		"UPDATE chunks SET end_at=3 WHERE id='part'",
		"UPDATE chunks SET chunk_index=1 WHERE id='part'",
		"UPDATE chunks SET metadata=CAST('{}' AS BLOB) WHERE id='part'",
	} {
		require.NoError(t, db.Exec(sql).Error)
		next := load()
		require.NotSame(t, prior, next, sql)
		require.Same(t, next, load())
		prior = next
	}
}

func TestGitPublicationCacheChangesOnImageOnlyCommit(t *testing.T) {
	db, call := reviewAPI(t)
	require.NoError(t, db.Create(&types.KnowledgeBase{ID: "git", TenantID: 1, Name: "Git", Type: "document"}).Error)
	call("POST", "", map[string]any{"code": "NSAG", "name": "NSAG", "enabled": true, "resources": []map[string]any{{"kind": "document", "ref": "git", "scope": map[string]bool{"all": true}}}}, 200)
	var cache publication.Cache
	load := func() publication.Snapshot {
		snap, err := cache.Load(t.Context(), db, 1, "D")
		require.NoError(t, err)
		return snap
	}
	initial := load()
	for _, commit := range []string{strings.Repeat("a", 40), strings.Repeat("b", 40)} {
		require.NoError(t, publication.SaveGitRelease(db, publication.GitRelease{TenantID: 1, KBID: "git", CommitSHA: commit, Revision: 1}))
		next := load()
		require.NotEqual(t, initial.ID, next.ID)
		require.Same(t, next.Engine, load().Engine)
		initial = next
	}
}
