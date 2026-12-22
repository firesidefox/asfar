package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/center"
	"github.com/firesidefox/asfar/internal/aftersales/gitknowledge"
	"github.com/firesidefox/asfar/internal/aftersales/publication"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/database"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestRefreshLinksRequiresExplicitPublicationOnly(t *testing.T) {
	for _, o := range []options{
		{}, {publishFull: true, template: "template"}, {publishFull: true, refresh: []string{"blob"}},
		{publishFull: true, bindIssues: true}, {publishFull: true, listSources: true},
	} {
		o.refreshLinks = true
		require.ErrorContains(t, run(t.Context(), o), "-refresh-links")
	}
}

func TestSyncExistingTenant(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(root, "sources"), 0700))
	o := options{path: filepath.Join(root, time.Now().Format("tmp-20060102-nsag.db")), root: root, tenant: 42, kb: uuid.NewString(), template: uuid.NewString()}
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
	var selected bytes.Buffer
	require.NoError(t, listSourceModules(ctx, o, &selected))
	require.JSONEq(t, "[]", selected.String())
	git := func(repo, stdin string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", append([]string{"--git-dir=" + filepath.Join(root, repo+".git")}, args...)...)
		cmd.Env = []string{"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_ALLOW_PROTOCOL=", "GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.test", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.test"}
		cmd.Stdin = strings.NewReader(stdin)
		var diagnostics strings.Builder
		cmd.Stderr = &diagnostics
		b, err := cmd.Output()
		require.NoError(t, err, "%s", diagnostics.String())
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
	put("AGENTS.md", "referenceonly")
	change()
	require.ErrorContains(t, run(ctx, o), "拒绝清空")
	current, err := product(ctx, db, o.tenant)
	require.NoError(t, err)
	require.Equal(t, p.Revision, current.Revision, "failed import must roll back version and KB creation together")
	put("00_产品事实/guide.md", "查看管理页面的运行状态。\n\n"+strings.Repeat("比对修改前后的代理请求头。\n\n", 220)+"最后检查回退结果。")
	change()
	require.NoError(t, run(ctx, o))
	current, err = product(ctx, db, o.tenant)
	require.NoError(t, err)
	require.Len(t, current.Versions, 1)
	require.Empty(t, current.Versions[0].Modules)
	require.Equal(t, "active", current.Versions[0].Status)
	require.Empty(t, current.Versions[0].ReleasedAt)
	require.Len(t, current.Resources, 2)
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
	t.Run("only explicitly bound local modules use the release mirror", func(t *testing.T) {
		current.Resources = append(current.Resources,
			catalog.Resource{Kind: "repository", Ref: "nsag", Scope: catalog.Scope{All: true}},
			catalog.Resource{Kind: "repository", Ref: "console", Scope: catalog.Scope{All: true}, GitURL: "https://git.example.com/org/console.git"},
			catalog.Resource{Kind: "repository", Ref: "vpn", Scope: catalog.Scope{All: true}, SourceDisabled: true},
			catalog.Resource{Kind: "repository", Ref: "other", Scope: catalog.Scope{All: true}},
		)
		require.NoError(t, center.Update(ctx, db, &current))
		selected.Reset()
		require.NoError(t, listSourceModules(ctx, o, &selected))
		require.JSONEq(t, `["nsag"]`, selected.String())
		versions := o
		versions.listVersions = true
		selected.Reset()
		require.Error(t, listSourceModules(ctx, versions, &selected))
		versions.expectedCommit = strings.Repeat("0", 40)
		require.ErrorContains(t, listSourceModules(ctx, versions, &selected), "main 已更新")
		require.Empty(t, selected.String())
		versions.expectedCommit = git("knowledge", "", "rev-parse", "refs/heads/main")
		require.NoError(t, listSourceModules(ctx, versions, &selected))
		require.JSONEq(t, `{"nsag":["7.0.21.1"]}`, selected.String())
		require.NoError(t, run(ctx, o))
		bound, err := product(ctx, db, o.tenant)
		require.NoError(t, err)
		require.Equal(t, current.Revision+1, bound.Revision)
		require.Len(t, bound.Versions[0].Modules, 1)
		require.Equal(t, sha, bound.Versions[0].Modules[0].CommitSHA)
		require.NoError(t, run(ctx, o))
		current, err = product(ctx, db, o.tenant)
		require.NoError(t, err)
		require.Equal(t, bound, current)
	})
	t.Run("explicit issue binding persists once", func(t *testing.T) {
		opt := o
		opt.bindIssues = true
		require.NoError(t, run(ctx, opt))
		require.NoError(t, run(ctx, opt))
		require.NoError(t, run(ctx, o))
		got, err := product(ctx, db, o.tenant)
		require.NoError(t, err)
		require.Equal(t, current.Revision+1, got.Revision)
		require.Contains(t, got.Resources, catalog.Resource{Kind: "issue", Purpose: "answer", Ref: "nsag-redmine", Scope: catalog.Scope{All: true}})
	})
	t.Run("explicit full publication follows only tracked documents", func(t *testing.T) {
		opt := o
		search := func(text, version string) []retrieval.Evidence {
			t.Helper()
			snap, err := publication.Load(ctx, db, opt.tenant, "D")
			require.NoError(t, err)
			hits, err := snap.Engine.Search(ctx, retrieval.Query{ProductID: p.ID, Query: text, Version: version})
			require.NoError(t, err)
			return hits.Evidence
		}
		require.Empty(t, search("运行状态", ""))
		refs := func() map[string]string {
			result, err := gitknowledge.ReadReferences(ctx, db, opt.tenant, opt.kb)
			require.NoError(t, err)
			return result
		}
		require.Nil(t, refs(), "ordinary sync does not publish references")
		seedReviews(t, ctx, db, opt)
		require.Empty(t, search("运行状态", "7.0.21.1"))
		require.Empty(t, search("回退结果", "7.0.21.1"))
		opt.publishFull = true
		publish := func(changed bool, count int) {
			t.Helper()
			r, w, err := os.Pipe()
			require.NoError(t, err)
			defer r.Close()
			original := os.Stdout
			os.Stdout = w
			err = run(ctx, opt)
			os.Stdout = original
			require.NoError(t, w.Close())
			require.NoError(t, err)
			var report map[string]any
			require.NoError(t, json.NewDecoder(r).Decode(&report))
			if opt.expectedCommit != "" {
				require.Equal(t, opt.expectedCommit, report["commit"])
			}
			require.Equal(t, changed, report["publication_changed"])
			require.EqualValues(t, count, report["published_git_documents"])
			require.EqualValues(t, 1, report["git_references"])
		}
		publish(true, 1)
		opt.refreshLinks = true
		publish(false, 1)
		opt.refreshLinks = false
		recheck := opt
		recheck.refresh = []string{"short"}
		require.ErrorContains(t, run(ctx, recheck), "未在当前知识库跟踪")
		var blob string
		require.NoError(t, db.Table("support_git_documents").Select("blob").Where("kb_id=?", opt.kb).Scan(&blob).Error)
		recheck.refresh = []string{blob}
		require.NoError(t, run(ctx, recheck))
		recheck.publishFull = false
		require.ErrorContains(t, run(ctx, recheck), "-publish-full")
		require.Equal(t, map[string]string{"AGENTS.md": "referenceonly"}, refs())
		require.Empty(t, search("referenceonly", "7.0.21.1"))
		hits := search("运行状态", "7.0.21.1")
		require.Len(t, hits, 1)
		require.Contains(t, hits[0].Excerpt, "查看管理页面的运行状态。")
		require.NotEmpty(t, search("回退结果", "7.0.21.1"), "later chunks must be available too")
		require.Empty(t, search("运行状态", ""), "expanding the Git excerpt must retain its version restriction")
		manual := search("reviewedalpha", "")
		require.Len(t, manual, 1)
		require.Equal(t, "reviewedalpha", manual[0].Excerpt)
		require.Empty(t, search("hiddenbeta", ""))
		require.Empty(t, search("unreviewedgamma", ""))
		// A routine no-op must be able to finish while another connection
		// holds the WAL writer slot for background work.
		require.NoError(t, db.Exec("CREATE TABLE queue_probe (id INTEGER)").Error)
		func() {
			writer := db.Begin()
			require.NoError(t, writer.Error)
			defer writer.Rollback()
			require.NoError(t, writer.Exec("INSERT INTO queue_probe VALUES (1)").Error)
			publish(false, 1)
		}()

		// A guide-only update must invalidate the live snapshot without
		// re-approving or re-indexing an unchanged answer document.
		var cache publication.Cache
		checkGuide := func(want string) string {
			s, err := cache.Load(ctx, db, opt.tenant, "D")
			require.NoError(t, err)
			got, _ := s.Engine.GitGuide(retrieval.Query{ProductID: p.ID, Purpose: "answer", Version: "7.0.21.1"})
			require.Equal(t, want, got)
			return s.ID
		}
		original := checkGuide("referenceonly")
		put("AGENTS.md", "updatedguide")
		change()
		opt.refreshLinks = true
		require.ErrorContains(t, run(ctx, opt), "参考资料有变化")
		require.Equal(t, "referenceonly", refs()["AGENTS.md"])
		require.Equal(t, original, checkGuide("referenceonly"))
		opt.refreshLinks = false
		publish(false, 1)
		require.NotEqual(t, original, checkGuide("updatedguide"))
		put("AGENTS.md", "referenceonly")
		change()
		publish(false, 1)
		// A new published commit can contain different image blobs even
		// when all reference and answer text is unchanged.
		restored := checkGuide("referenceonly")
		require.NotEqual(t, original, restored)
		original = restored

		published := git("knowledge", "", "rev-parse", "refs/heads/main")
		assertOldPublication := func(t *testing.T) {
			t.Helper()
			snap, err := publication.Load(ctx, db, opt.tenant, "D")
			require.NoError(t, err)
			require.Equal(t, original, snap.ID)
			q := retrieval.Query{ProductID: p.ID, Purpose: "answer", Version: "7.0.21.1"}
			page, err := snap.Engine.ReadGitDocument(ctx, q, hits[0].DocumentID, hits[0].MatchStart)
			require.NoError(t, err)
			require.NotEmpty(t, page.Passages)
			require.Contains(t, page.Passages[0].Excerpt, "查看管理页面的运行状态。")
			require.Len(t, search("运行状态", "7.0.21.1"), 1)
			require.Empty(t, search("addedtext", ""))
		}
		const extra = "10_现场支持/second.md"
		put(extra, "addedtext")
		put("20_研发工作/private.md", "excludedtext")
		put("00_产品事实/guide.md", "revisedtext")
		change()
		candidate := git("knowledge", "", "rev-parse", "refs/heads/main")
		t.Run("a concurrent fetch cannot substitute another commit", func(t *testing.T) {
			pinned := opt
			pinned.expectedCommit = published
			require.ErrorContains(t, syncSnapshot(ctx, pinned, filepath.Join(root, "knowledge.git"), published), "知识库 main 已更新")
			require.ErrorContains(t, run(ctx, pinned), "知识库 main 已更新")
			assertOldPublication(t)
		})
		// Change main while Git references are being read, after the fast
		// check or write transaction has already verified the document tree.
		for _, tc := range []struct{ name, start, moved string }{
			{"read-only check", published, candidate},
			{"write rollback", candidate, published},
		} {
			t.Run(tc.name, func(t *testing.T) {
				git("knowledge", "", "update-ref", "refs/heads/main", tc.start)
				defer git("knowledge", "", "update-ref", "refs/heads/main", candidate)
				realGit, err := exec.LookPath("git")
				require.NoError(t, err)
				dir := t.TempDir()
				script := filepath.Join(dir, time.Now().Format("tmp-20060102-git-switch"))
				wrapper := `#!/bin/sh
set -e
if [ "$3" = ls-tree ] && [ "$7" = AGENTS.md ]; then
  "` + realGit + `" "$1" update-ref refs/heads/main ` + tc.moved + `
fi
exec "` + realGit + `" "$@"
`
				require.NoError(t, os.WriteFile(script, []byte(wrapper), 0700))
				require.NoError(t, os.Symlink(script, filepath.Join(dir, "git")))
				t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
				pinned := opt
				pinned.expectedCommit = tc.start
				require.ErrorContains(t, run(ctx, pinned), "知识库 main 已更新")
				require.Equal(t, tc.moved, git("knowledge", "", "rev-parse", "refs/heads/main"))
				assertOldPublication(t)
			})
		}
		opt.refreshLinks = true
		require.ErrorContains(t, run(ctx, opt), "普通同步")
		opt.refreshLinks = false
		opt.expectedCommit = candidate
		publish(true, 2)
		publish(false, 2)
		opt.expectedCommit = ""
		require.Empty(t, search("运行状态", "7.0.21.1"))
		require.Len(t, search("revisedtext", "7.0.21.1"), 1)
		require.Empty(t, search("revisedtext", ""))
		require.Len(t, search("addedtext", ""), 1)
		require.Empty(t, search("excludedtext", ""))
		t.Run("controlled rollback and resume", func(t *testing.T) {
			head := func() string { return git("knowledge", "", "rev-parse", "refs/heads/main") }
			release := func() publication.GitRelease {
				last, err := publication.ReadGitRelease(db, opt.tenant, opt.kb, "")
				require.NoError(t, err)
				return last
			}
			call := func(o options) map[string]any {
				buf := new(bytes.Buffer)
				o.out = buf
				require.NoError(t, run(ctx, o))
				var result map[string]any
				require.NoError(t, json.Unmarshal(buf.Bytes(), &result))
				return result
			}
			active := release()
			require.Equal(t, candidate, active.CommitSHA)
			require.False(t, active.Pinned)
			restore := opt
			restore.restoreCommit = published
			require.ErrorContains(t, run(ctx, restore), "-expected-commit")
			restore.expectedCommit = head()
			unseen := restore
			unseen.restoreCommit = git("knowledge", "", "commit-tree", git("knowledge", "", "write-tree"), "-m", "unpublished")
			require.ErrorContains(t, run(ctx, unseen), "成功发布")
			wrong := restore
			wrong.expectedCommit = strings.Repeat("0", 40)
			require.ErrorContains(t, run(ctx, wrong), "main 已更新")
			preview := call(restore)
			require.Equal(t, true, preview["preview"])
			require.Equal(t, published, preview["commit"])
			require.EqualValues(t, 1, preview["removed"])
			require.Equal(t, active, release())
			require.Len(t, search("addedtext", ""), 1)
			restore.approvePlan = strings.Repeat("b", 64)
			require.ErrorContains(t, run(ctx, restore), "预览")
			require.Equal(t, active, release())
			restore.approvePlan = preview["plan"].(string)
			// A manual review after preview cannot be silently widened.
			where := " WHERE kb_id=? AND purpose='answer'"
			var saved string
			require.NoError(t, db.Raw("SELECT body FROM support_publication_sets"+where, opt.kb).Scan(&saved).Error)
			var approvals map[string]map[string]any
			require.NoError(t, json.Unmarshal([]byte(saved), &approvals))
			key := "document:" + hits[0].DocumentID
			require.Contains(t, approvals, key)
			approvals[key]["excerpt"] = "摘录"
			for _, partial := range []bool{true, false} {
				if !partial {
					delete(approvals, key)
				}
				body, err := json.Marshal(approvals)
				require.NoError(t, err)
				require.NoError(t, db.Exec("UPDATE support_publication_sets SET body=?"+where, string(body), opt.kb).Error)
				require.ErrorContains(t, run(ctx, restore), "审核不完整")
				require.Equal(t, active, release())
			}
			require.NoError(t, db.Exec("UPDATE support_publication_sets SET body=?"+where, saved, opt.kb).Error)
			require.NoError(t, db.Exec("UPDATE support_publication_sets SET revision=revision+1"+where, opt.kb).Error)
			require.ErrorContains(t, run(ctx, restore), "审核")
			require.NoError(t, db.Exec("UPDATE support_publication_sets SET revision=revision-1"+where, opt.kb).Error)
			require.Equal(t, false, call(restore)["preview"])
			pin := release()
			require.True(t, pin.Pinned)
			require.Equal(t, published, pin.CommitSHA)
			require.Greater(t, pin.Revision, active.Revision)
			require.Equal(t, candidate, head())
			require.Empty(t, search("addedtext", ""))
			require.NotEmpty(t, search("运行状态", "7.0.21.1"))
			require.Empty(t, search("运行状态", ""))
			require.NotEmpty(t, search("reviewedalpha", ""))
			require.Empty(t, search("hiddenbeta", ""))
			require.Empty(t, search("unreviewedgamma", ""))
			require.ErrorContains(t, run(ctx, opt), "暂停")
			require.ErrorContains(t, run(ctx, o), "暂停")
			require.ErrorContains(t, syncSnapshot(ctx, opt, filepath.Join(root, "knowledge.git"), candidate), "暂停")
			resume := opt
			resume.expectedCommit = candidate
			resume.resumeMain = true
			approved := call(resume)
			require.Equal(t, pin, release())
			resume.approvePlan = approved["plan"].(string)
			require.NoError(t, db.Exec("CREATE TRIGGER fail_receipt BEFORE INSERT ON support_git_publications BEGIN SELECT RAISE(ABORT,'receipt failed'); END").Error)
			require.ErrorContains(t, run(ctx, resume), "receipt failed")
			require.Equal(t, pin, release())
			require.Empty(t, search("addedtext", ""))
			require.NoError(t, db.Exec("DROP TRIGGER fail_receipt").Error)
			// A manual review of unrelated material invalidates the preview
			// without making a fresh resume impossible.
			require.NoError(t, db.Exec("UPDATE support_publication_sets SET revision=revision+1"+where, opt.kb).Error)
			require.ErrorContains(t, run(ctx, resume), "预览")
			resume.approvePlan = ""
			resume.approvePlan = call(resume)["plan"].(string)
			call(resume)
			require.False(t, release().Pinned)
			require.Greater(t, release().Revision, pin.Revision)
			require.Len(t, search("addedtext", ""), 1)
			require.Len(t, search("revisedtext", "7.0.21.1"), 1)
			require.Empty(t, search("revisedtext", ""))
			require.ErrorContains(t, run(ctx, resume), "未处于")
			require.ErrorContains(t, run(ctx, restore), "预览")
			current := release()
			publish(false, 2)
			require.Equal(t, current, release())
			// During a hold the fetched main may gain a new version. New
			// catalog IDs are random and cannot be used as preview keys.
			restore.approvePlan = ""
			restore.approvePlan = call(restore)["plan"].(string)
			call(restore)
			git("sources/nsag", "", "tag", "7.0.21.2", sha)
			put(indexPath, strings.ReplaceAll(index, "7.0.21.1", "7.0.21.2"))
			change()
			require.ErrorContains(t, run(ctx, resume), "main 已更新")
			resume.expectedCommit = head()
			resume.approvePlan = ""
			resume.approvePlan = call(resume)["plan"].(string)
			call(resume)
			updated, err := product(ctx, db, opt.tenant)
			require.NoError(t, err)
			require.Len(t, updated.Versions, 2)
			restore.expectedCommit = head()
			restore.approvePlan = ""
			require.ErrorContains(t, run(ctx, restore), "版本清单不一致")
			put(indexPath, index)
			change()
			publish(false, 2)
		})

		// An older job has resolved main, but a second job publishes a
		// withdrawal before the first acquires the SQLite writer slot.
		stale := git("knowledge", "", "rev-parse", "refs/heads/main")
		git("knowledge", "0 "+strings.Repeat("0", 40)+"\t"+extra+"\n", "update-index", "--index-info")
		change()
		publish(true, 1)
		require.ErrorContains(t, syncSnapshot(ctx, opt, filepath.Join(root, "knowledge.git"), stale), "知识库 main 已更新，请重试")
		require.Empty(t, search("addedtext", ""))
		require.Len(t, search("reviewedalpha", ""), 1)
		// A failed publication must roll back the document update too.
		require.NoError(t, db.Exec(`CREATE TRIGGER interrupt_publish BEFORE UPDATE ON support_publication_sets
			BEGIN SELECT RAISE(ABORT,'forced publication failure'); END`).Error)
		publish(false, 1)
		put("00_产品事实/guide.md", "replacementtext")
		put("AGENTS.md", "replacementreference")
		change()
		require.ErrorContains(t, run(ctx, opt), "forced publication failure")
		require.Equal(t, "referenceonly", refs()["AGENTS.md"])
		require.Len(t, search("revisedtext", "7.0.21.1"), 1)
		require.Empty(t, search("replacementtext", "7.0.21.1"))
		require.NoError(t, db.Exec("DROP TRIGGER interrupt_publish").Error)
		require.NoError(t, run(ctx, o), "without the flag the updated text must wait for review")
		require.Empty(t, search("replacementtext", "7.0.21.1"))
		publish(true, 1)
		require.Equal(t, "replacementreference", refs()["AGENTS.md"])
		require.Len(t, search("replacementtext", "7.0.21.1"), 1)
		require.Empty(t, search("replacementtext", ""))

		// No Git changes: changing only the binding invalidates approval
		// hashes. Republish the tracked document, never the manual approval.
		edited, err := product(ctx, db, opt.tenant)
		require.NoError(t, err)
		for i, r := range edited.Resources {
			if r.Ref == opt.kb {
				edited.Resources[i].Scope = catalog.Scope{Include: []string{"7.0.21.1"}}
			}
		}
		require.NoError(t, center.Update(ctx, db, &edited))
		require.Empty(t, search("replacementtext", "7.0.21.1"))
		publish(true, 1)
		require.Len(t, search("replacementtext", "7.0.21.1"), 1)
		require.Empty(t, search("reviewedalpha", "7.0.21.1"))
		publish(false, 1)
		t.Run("approved port table preserves local port without address", func(t *testing.T) {
			const ports = "00_产品事实/系统管理/系统内部网络.md"
			put(ports, "# 端口映射表\n\n"+
				"| 监听地址 | 作用 | 所属容器 | 所属服务 | API 网关路由 | 备注 |\n"+
				"|---|---|---|---|---|---|\n"+
				"| http://127.0.0.1:54327 | 管理端口 | component-a/component-b | admin | | |\n"+
				"| http://127.0.0.1:54329/?token=privatevalue | 示例 | example | | | |\n")
			change()
			publish(true, 2)
			publish(false, 2)
			available := search("54327", "7.0.21.1")
			require.Len(t, available, 1)
			hit := available[0]
			require.True(t, hit.Readable)
			require.Empty(t, search("54327", ""), "binding still applies")
			snap, err := publication.Load(ctx, db, opt.tenant, "D")
			require.NoError(t, err)
			q := retrieval.Query{ProductID: p.ID, Purpose: "answer", Version: "7.0.21.1"}
			page, err := snap.Engine.ReadGitDocument(ctx, q, hit.DocumentID, hit.MatchStart)
			require.NoError(t, err)
			require.Len(t, page.Passages, 1)
			for _, body := range []string{hit.Excerpt, page.Passages[0].Excerpt} {
				require.Contains(t, body, "54327")
				require.Contains(t, body, "component-a/component-b")
				for _, value := range []string{"127.0.0.1", "http://", "54329", "privatevalue"} {
					require.NotContains(t, body, value)
				}
			}
		})
	})
	o.kb = p.Resources[0].Ref
	o.publishFull = true
	require.ErrorContains(t, run(ctx, o), "非 Git")
}

// Seed an existing Git excerpt, a manual excerpt and a pending manual document
// in the same binding through the normal review workflow.
func seedReviews(t *testing.T, ctx context.Context, db *gorm.DB, o options) {
	t.Helper()
	for id, text := range map[string]string{"manual": "reviewedalpha hiddenbeta", "pending": "unreviewedgamma"} {
		require.NoError(t, db.Create(&types.Knowledge{ID: id, TenantID: o.tenant, KnowledgeBaseID: o.kb, FileName: id, ParseStatus: "completed", EnableStatus: "enabled"}).Error)
		require.NoError(t, db.Create(&types.Chunk{ID: id, TenantID: o.tenant, KnowledgeBaseID: o.kb, KnowledgeID: id, Content: text, ChunkType: "text", IndexStatus: "ready"}).Error)
	}
	r := gin.New()
	publication.Register(r.Group("/products"), db)
	req := map[string]any{"kb_id": o.kb, "purpose": "answer"}
	call := func(method string) []byte {
		t.Helper()
		b, err := json.Marshal(req)
		require.NoError(t, err)
		w := httptest.NewRecorder()
		request := httptest.NewRequestWithContext(ctx, method, "/products/nsag/review", bytes.NewReader(b))
		request.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, request)
		require.Equal(t, 200, w.Code, w.Body.String())
		return w.Body.Bytes()
	}
	var result struct {
		Data struct {
			Revision    int64
			Fingerprint string
			Items       []struct{ ID, Content string }
		}
	}
	require.NoError(t, json.Unmarshal(call("POST"), &result))
	var guide string
	for _, item := range result.Data.Items {
		if strings.Contains(item.Content, "查看管理页面") {
			guide = item.ID
		}
	}
	require.NotEmpty(t, guide)
	req["revision"], req["fingerprint"] = result.Data.Revision, result.Data.Fingerprint
	req["items"] = []map[string]any{
		{"id": guide, "scope": map[string]any{"series": []string{"7.x"}}, "excerpt": "查看管理页面"},
		{"id": "document:manual", "scope": map[string]bool{"all": true}, "excerpt": "reviewedalpha"},
	}
	call("PUT")
}
