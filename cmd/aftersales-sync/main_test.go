package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/center"
	"github.com/Tencent/WeKnora/internal/database"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestSyncExistingTenant(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(root, "sources"), 0700))
	o := options{path: filepath.Join(root, "tmp-20261217-nsag.db"), root: root, tenant: 42, kb: uuid.NewString(), template: "manual"}
	require.NoError(t, database.RunMigrationsWithOptions("sqlite3://unused", database.MigrationOptions{SQLiteDBPath: o.path}))
	db, err := database.OpenSQLite(o.path, &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	defer database.CloseDB(db)
	ctx := context.WithValue(t.Context(), types.TenantIDContextKey, o.tenant)
	ctx = context.WithValue(ctx, types.UserIDContextKey, "test")
	require.NoError(t, db.Create(&types.KnowledgeBase{ID: o.template, TenantID: o.tenant, Name: "售后", Type: "document", CreatorID: "owner", EmbeddingModelID: "local"}).Error)
	p := catalog.Product{Code: "NSAG", Name: "网关", Enabled: true, Resources: []catalog.Resource{
		{Kind: "document", Ref: o.template, Purpose: "answer", Scope: catalog.Scope{All: true}},
	}}
	require.NoError(t, center.Create(ctx, db, &p))
	git := func(repo, stdin string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", append([]string{"--git-dir=" + filepath.Join(root, repo+".git")}, args...)...)
		cmd.Env = []string{"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_ALLOW_PROTOCOL=", "GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.test", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.test"}
		cmd.Stdin = strings.NewReader(stdin)
		b, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", b)
		return strings.TrimSpace(string(b))
	}
	for _, repo := range []string{"knowledge", "sources/nsag"} {
		git(repo, "", "init", "-q", "--bare")
	}
	sha := git("sources/nsag", "", "commit-tree", git("sources/nsag", "", "mktree"), "-m", "deploy")
	git("sources/nsag", "", "tag", "7.0.21.1", sha)
	index := `{"schema_version":1,"deployment":{"source_repository":"NSAG"},"releases":{"7.0.21.1":{"product_ref":"refs/tags/7.0.21.1","product_commit":"` + sha + `","distribution_status":"released","distribution_evidence":"baseline","components":{}}}}`
	put := func(path, content string) {
		blob := git("knowledge", content, "hash-object", "-w", "--stdin")
		git("knowledge", "", "update-index", "--add", "--cacheinfo", "100644,"+blob+","+path)
	}
	change := func() {
		commit := git("knowledge", "", "commit-tree", git("knowledge", "", "write-tree"), "-m", "snapshot")
		git("knowledge", "", "update-ref", "refs/heads/main", commit)
	}
	put(indexPath, index)
	change()
	require.ErrorContains(t, run(ctx, o), "拒绝清空")
	current, err := product(ctx, db, o.tenant)
	require.NoError(t, err)
	require.Equal(t, p.Revision, current.Revision, "failed import must roll back version and KB creation together")
	put("00_产品事实/guide.md", "查看管理页面的运行状态。")
	change()
	require.NoError(t, run(ctx, o))
	current, err = product(ctx, db, o.tenant)
	require.NoError(t, err)
	require.Len(t, current.Versions, 1)
	require.Equal(t, sha, current.Versions[0].Modules[0].CommitSHA)
	var kb types.KnowledgeBase
	require.NoError(t, db.Take(&kb, "id=?", o.kb).Error)
	require.Equal(t, "owner", kb.CreatorID)
	require.Equal(t, "local", kb.EmbeddingModelID)
	require.False(t, kb.IsVectorEnabled())
	require.ErrorContains(t, run(ctx, o), "首次导入")
	o.template = ""
	require.NoError(t, run(ctx, o))
	again, err := product(ctx, db, o.tenant)
	require.NoError(t, err)
	require.Equal(t, current, again)
	o.kb = p.Resources[0].Ref
	require.ErrorContains(t, o.bind(db, &p), "非 Git")
}
