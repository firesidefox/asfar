// Command aftersales-sync imports a locally mirrored NSAG knowledge snapshot,
// release manifest and verified component pins into an existing SQLite tenant.
package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/center"
	"github.com/firesidefox/asfar/internal/aftersales/gitknowledge"
	"github.com/firesidefox/asfar/internal/aftersales/gitreleases"
	"github.com/firesidefox/asfar/internal/aftersales/publication"
	"github.com/firesidefox/asfar/internal/database"
	"github.com/firesidefox/asfar/internal/logger"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/google/uuid"
	"github.com/mattn/go-sqlite3"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	gormlog "gorm.io/gorm/logger"
)

const indexPath = ".agents/skills/nsag-version-capability-verification/references/release-component-index.json"

var fullCommit = regexp.MustCompile("^[0-9a-f]{40}$")

type options struct {
	listGaps                                  bool
	resolveGap, resolutionPath, evaluationRef string
	path, root, kb, template                  string
	expectedCommit                            string
	restoreCommit, approvePlan                string
	resumeMain                                bool
	out                                       io.Writer
	tenant                                    uint64
	publishFull                               bool
	refreshLinks                              bool
	bindIssues                                bool
	listSources                               bool
	listVersions                              bool
	pullOnline                                bool
	onlineHosts                               string
	indexVectors, enableWorkflowIndexes       bool
	vectorLimit                               int
	buildWiki                                 bool
	wikiLimit                                 int
	refresh                                   []string
}

func main() {
	logger.SetOutput(os.Stderr)
	var o options
	flag.StringVar(&o.path, "db", "", "Existing SQLite database")
	flag.StringVar(&o.root, "root", "", "Absolute path containing knowledge.git and sources/")
	flag.Func("expected-commit", "Require knowledge.git main to match this fetched full SHA-1", func(sha string) error {
		if !fullCommit.MatchString(sha) {
			return errors.New("请提供完整的 Git 提交 SHA-1")
		}
		o.expectedCommit = sha
		return nil
	})
	flag.Uint64Var(&o.tenant, "tenant", 0, "NSAG tenant ID")
	flag.StringVar(&o.kb, "kb", "", "Dedicated Git document knowledge base UUID")
	flag.StringVar(&o.template, "create-from", "", "First run only: bound NSAG document KB to copy storage and model settings from")
	flag.BoolVar(&o.publishFull, "publish-full", false, "Publish all tracked NSAG Git documents for answers, including previously excerpt-only documents")
	flag.Func("restore-commit", "Preview restoring an earlier publication by full Git SHA and suspending automatic publication", func(value string) error {
		if !fullCommit.MatchString(value) {
			return errors.New("请提供完整的回退提交 SHA-1")
		}
		o.restoreCommit = value
		return nil
	})
	flag.BoolVar(&o.resumeMain, "resume-main", false, "Preview returning to the current main and resuming automatic publication")
	flag.Func("approve-plan", "Apply a reviewed restore or resume plan using its full preview digest", func(value string) error {
		if !planID.MatchString(value) {
			return errors.New("请提供完整的预览摘要")
		}
		o.approvePlan = value
		return nil
	})
	flag.BoolVar(&o.refreshLinks, "refresh-links", false, "Backfill missing document and section links on an unchanged Git snapshot (requires -publish-full)")
	flag.Func("refresh-blob", "Reprocess one unchanged Git blob by full SHA-1 (repeatable, requires -publish-full)", func(id string) error {
		o.refresh = append(o.refresh, id)
		return nil
	})
	flag.BoolVar(&o.bindIssues, "bind-issue-index", false, "Bind the local nsag-redmine scope and patch index once")
	flag.BoolVar(&o.listSources, "list-source-modules", false, "Print the enabled local NSAG mirror names as JSON and exit (requires -db and -tenant)")
	flag.BoolVar(&o.listVersions, "list-source-versions", false, "Print the in-scope incoming versions per local mirror as JSON (requires -db, -tenant, -root and -expected-commit)")
	flag.BoolVar(&o.pullOnline, "pull-configured-sources", false, "Refresh enabled product repositories with a configured Git URL")
	flag.StringVar(&o.onlineHosts, "source-hosts", "", "Comma-separated allowed online source Git hosts")
	flag.BoolVar(&o.indexVectors, "index-vectors", false, "Incrementally populate native embeddings for an approved product knowledge base")
	flag.BoolVar(&o.buildWiki, "build-wiki", false, "Generate approved-source navigation Wiki topics with the configured summary model")
	flag.IntVar(&o.wikiLimit, "wiki-limit", 0, "Maximum new Wiki topics per invocation (0 = all)")
	flag.IntVar(&o.vectorLimit, "vector-limit", 0, "Maximum number of new native vectors to index in one invocation (0 = all)")
	flag.BoolVar(&o.enableWorkflowIndexes, "enable-workflow-indexes", false, "Enable native vector and Wiki strategy for the selected bound knowledge base")
	flag.BoolVar(&o.listGaps, "list-gaps", false, "Export open after-sales knowledge maintenance candidates")
	flag.StringVar(&o.resolveGap, "resolve-gap", "", "Close a reviewed gap with a published original and passing evaluation")
	flag.StringVar(&o.resolutionPath, "resolution-path", "", "Git document path of the current reviewed source")
	flag.StringVar(&o.evaluationRef, "evaluation-ref", "", "Reference of the independent passing evaluation")
	flag.Parse()
	o.out = os.Stdout
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	timeout := 10 * time.Minute
	if o.indexVectors || o.buildWiki {
		timeout = 90 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := run(ctx, o); err != nil {
		fmt.Fprintln(os.Stderr, "NSAG 同步失败:", err)
		os.Exit(1)
	}
}

func readGit(ctx context.Context, repo string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-replace-objects", "--git-dir=" + repo}, args...)...)
	cmd.Env = []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_ALLOW_PROTOCOL=", "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0"}
	return cmd.Output()
}

func resolveMain(ctx context.Context, repo, expected string) (string, error) {
	raw, err := readGit(ctx, repo, "rev-parse", "--verify", "refs/heads/main^{commit}")
	sha := strings.TrimSpace(string(raw))
	if err != nil || !fullCommit.MatchString(sha) {
		return "", errors.New("未找到知识库 main 快照")
	}
	if expected != "" && sha != expected {
		return "", errors.New("知识库 main 已更新，请重试")
	}
	return sha, nil
}

func listSourceModules(ctx context.Context, o options, out io.Writer) error {
	if o.path == "" || o.tenant == 0 {
		return errors.New("请指定 -db 和 -tenant")
	}
	path, err := filepath.Abs(o.path)
	if err != nil {
		return err
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path)}
	db, err := gorm.Open(sqlite.Open(database.BuildSQLiteReadDSN(u.String())), &gorm.Config{Logger: gormlog.Discard})
	if err != nil {
		return err
	}
	defer database.CloseDB(db)
	p, err := product(ctx, db, o.tenant)
	if err != nil {
		return err
	}
	if !o.listVersions {
		return json.NewEncoder(out).Encode(gitreleases.LocalModules(p))
	}
	if !filepath.IsAbs(o.root) || !fullCommit.MatchString(o.expectedCommit) {
		return errors.New("列出源码适用版本需要 -root 绝对路径和 -expected-commit")
	}
	repo := filepath.Join(o.root, "knowledge.git")
	sha, err := resolveMain(ctx, repo, o.expectedCommit)
	if err != nil {
		return err
	}
	index, err := readGit(ctx, repo, "show", sha+":"+indexPath)
	if err != nil {
		return fmt.Errorf("读取版本清单失败: %w", err)
	}
	versions, err := gitreleases.LocalVersions(p, index)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(versions)
}

func run(ctx context.Context, o options) error {
	if o.listGaps || o.resolveGap != "" {
		if o.listGaps && o.resolveGap != "" || o.indexVectors || o.buildWiki || o.publishFull || o.pullOnline || o.controlled() {
			return errors.New("知识缺口维护命令须单独使用")
		}
		if o.out == nil {
			o.out = os.Stdout
		}
		return maintainGaps(ctx, o)
	}
	if err := o.validateRestore(); err != nil {
		return err
	}
	if o.listVersions && (o.listSources || o.publishFull || o.refreshLinks || len(o.refresh) != 0 || o.bindIssues || o.template != "") {
		return errors.New("-list-source-versions 须单独使用")
	}
	if o.refreshLinks && (!o.publishFull || len(o.refresh) != 0 || o.template != "" || o.listSources || o.bindIssues) {
		return errors.New("-refresh-links 仅可用于已绑定的 Git 知识库，须与 -publish-full 单独使用")
	}
	if len(o.refresh) > 0 && (!o.publishFull || o.template != "" || o.listSources || o.bindIssues) {
		return errors.New("重新处理指定对象需要已有知识库和 -publish-full")
	}
	if o.buildWiki {
		if o.listSources || o.listVersions || o.publishFull || o.pullOnline || o.indexVectors || o.controlled() {
			return errors.New("-build-wiki 须单独使用")
		}
		return buildWiki(ctx, o, os.Stdout)
	}
	if o.indexVectors {
		if o.listSources || o.listVersions || o.publishFull || o.pullOnline || o.refreshLinks || o.controlled() {
			return errors.New("-index-vectors 须单独使用")
		}
		return vectorIndex(ctx, o, os.Stdout)
	}
	if o.enableWorkflowIndexes {
		return errors.New("-enable-workflow-indexes 须配合 -index-vectors")
	}
	if o.pullOnline {
		if o.listSources || o.listVersions || o.publishFull || o.refreshLinks || len(o.refresh) != 0 || o.bindIssues || o.template != "" || o.controlled() {
			return errors.New("-pull-configured-sources 须单独使用")
		}
		return pullConfiguredSources(ctx, o, os.Stdout)
	}
	if o.listSources || o.listVersions {
		return listSourceModules(ctx, o, os.Stdout)
	}
	id, err := uuid.Parse(o.kb)
	if err != nil || id == uuid.Nil || id.String() != o.kb || o.kb == o.template || o.path == "" || o.tenant == 0 || !filepath.IsAbs(o.root) {
		return errors.New("请指定 -db、-root 绝对路径、-tenant 和独立的 -kb UUID")
	}
	repo := filepath.Join(o.root, "knowledge.git")
	sha, err := resolveMain(ctx, repo, o.expectedCommit)
	if err != nil {
		return err
	}
	return syncSnapshot(ctx, o, repo, sha)
}

func syncSnapshot(ctx context.Context, o options, repo, sha string) error {
	index, err := readGit(ctx, repo, "show", sha+":"+indexPath)
	if err != nil {
		return fmt.Errorf("读取版本清单失败: %w", err)
	}
	target := sha
	if o.restoreCommit != "" {
		target = o.restoreCommit
		old, err := readGit(ctx, repo, "show", target+":"+indexPath)
		if err != nil || !bytes.Equal(index, old) {
			return errors.New("目标快照缺失或版本清单不一致，不能回退知识")
		}
	}
	path, err := filepath.Abs(o.path)
	if err != nil {
		return err
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: "mode=rw"}
	db, err := database.OpenSQLite(u.String(), &gorm.Config{Logger: gormlog.Discard})
	if err != nil {
		return err
	}
	defer database.CloseDB(db)
	ctx = context.WithValue(ctx, types.TenantIDContextKey, o.tenant)
	ctx = context.WithValue(ctx, types.UserIDContextKey, "aftersales-sync")
	p, err := product(ctx, db, o.tenant)
	if err != nil {
		return err
	}
	before, err := json.Marshal(p)
	if err != nil {
		return err
	}
	releases, err := gitreleases.Merge(ctx, &p, index, filepath.Join(o.root, "sources"))
	if err != nil {
		return err
	}
	var docs gitknowledge.Report
	var publicationChanged bool
	var referenceCount int
	checkOnly := o.template == "" && len(o.refresh) == 0 && !o.refreshLinks && !o.controlled()
	var plan string
	var receipt publication.GitRelease
	syncOnce := func(tx *gorm.DB) error {
		// A document-only publication leaves the product revision unchanged.
		// Recheck main after acquiring the writer slot so a delayed job
		// cannot undo a newer publication or withdrawal. Scheduled runs
		// must also verify the fetched snapshot on a read-only no-op.
		if !checkOnly || o.expectedCommit != "" {
			if _, err := resolveMain(ctx, repo, sha); err != nil {
				return err
			}
		}
		current, err := product(ctx, tx, o.tenant)
		if err != nil {
			return err
		}
		if current.Revision != p.Revision {
			return errors.New("同步期间产品已更新，请重试")
		}
		last, err := publication.ReadGitRelease(tx, o.tenant, o.kb, "")
		if err != nil {
			return err
		}
		if last.Pinned && !o.resumeMain {
			return errors.New("Git 知识已回退，自动发布已暂停，请用 -resume-main 预览恢复")
		}
		if o.controlled() {
			if err := o.checkRelease(tx, current, last); err != nil {
				return err
			}
		}
		if err := o.bind(tx, &p); err != nil {
			return err
		}
		if o.bindIssues {
			bound := false
			for _, r := range p.Resources {
				if r.Kind == "issue" && r.Ref == "nsag-redmine" {
					bound = true // Preserve any existing narrower scope.
				}
			}
			if !bound {
				p.Resources = append(p.Resources, catalog.Resource{Kind: "issue", Ref: "nsag-redmine", Purpose: "answer", Scope: catalog.Scope{All: true}})
			}
		}
		after, err := json.Marshal(p)
		if err != nil {
			return err
		}
		if !bytes.Equal(before, after) {
			if o.restoreCommit != "" {
				return errors.New("产品版本或源码映射有变化，不能回退知识")
			}
			if o.refreshLinks {
				return errors.New("产品版本有变化，请先执行普通同步")
			}
			if checkOnly {
				return gitknowledge.ErrNeedsWrite
			}
			if err := center.Update(ctx, tx, &p); err != nil {
				return fmt.Errorf("保存产品版本: %w", err)
			}
		}
		// Sync removes tracking rows for deleted paths. Remember their IDs
		// first so withdrawals never affect unrelated manual approvals.
		var priorIDs []string
		if o.publishFull && o.template == "" {
			if err := tx.Table("support_git_documents").Where("tenant_id=? AND kb_id=?", o.tenant, o.kb).
				Pluck("knowledge_id", &priorIDs).Error; err != nil {
				return err
			}
		}
		for _, id := range o.refresh {
			var tracked bool
			if err := tx.Raw(`SELECT EXISTS (
				SELECT 1 FROM support_git_documents WHERE tenant_id=? AND kb_id=? AND blob=?
				UNION ALL SELECT 1 FROM support_git_references WHERE tenant_id=? AND kb_id=? AND blob=?
			)`, o.tenant, o.kb, id, o.tenant, o.kb, id).Scan(&tracked).Error; err != nil {
				return err
			}
			if !tracked {
				return errors.New("指定的完整 Git 对象未在当前知识库跟踪")
			}
		}
		if o.refreshLinks {
			docs, err = gitknowledge.RefreshLinks(ctx, tx, o.kb, repo, sha)
		} else if checkOnly {
			docs, err = gitknowledge.Check(ctx, tx, o.kb, repo, sha)
		} else {
			docs, err = gitknowledge.Sync(ctx, tx, o.kb, repo, target, o.refresh...)
		}
		if err != nil {
			return fmt.Errorf("写入知识库: %w", err)
		}
		if len(docs.Paths) == 0 {
			return errors.New("Git 目录没有可导入的文档，拒绝清空知识库")
		}
		if o.publishFull {
			// Reuse the normal reference filters and blob comparisons. The
			// transaction holds one SQLite connection, so only changes made
			// by SyncReferences contribute to this counter difference.
			var beforeRefs int64
			if o.refreshLinks {
				if err := tx.Raw("SELECT total_changes()").Scan(&beforeRefs).Error; err != nil {
					return err
				}
			}
			referenceCount, err = gitknowledge.SyncReferences(ctx, tx, o.tenant, o.kb, repo, target, o.refresh...)
			if err != nil {
				return fmt.Errorf("同步 Git 参考资料: %w", err)
			}
			if o.refreshLinks {
				var changed bool
				if err := tx.Raw("SELECT total_changes() <> ?", beforeRefs).Scan(&changed).Error; err != nil {
					return err
				}
				if changed {
					return errors.New("Git 参考资料有变化，请去掉 -refresh-links 后执行 -publish-full")
				}
			}
			publicationChanged, err = publication.PublishGitDocuments(ctx, tx, p.ID, o.kb, priorIDs, docs.Paths, o.controlled())
			if err != nil {
				return fmt.Errorf("发布 Git 文档: %w", err)
			}
			receipt, err = publication.GitReview(tx, o.tenant, p, o.kb, target, o.restoreCommit != "")
			if err != nil {
				return err
			}
			if o.controlled() {
				plan, err = o.reviewPlan(tx, current, last, receipt)
				if err != nil {
					return err
				}
			}
			if last.CommitSHA != target || last.Revision != receipt.Revision || last.Source != receipt.Source || last.Approval != receipt.Approval || last.Pinned != receipt.Pinned {
				if checkOnly {
					return gitknowledge.ErrNeedsWrite
				}
				if err := publication.SaveGitRelease(tx, receipt); err != nil {
					return err
				}
			}
		}
		_, err = publication.Load(ctx, tx, o.tenant, "D")
		if err == nil && (o.expectedCommit != "" || !checkOnly) {
			// Check before returning to GORM so a mid-sync fetch rolls back
			// documents, references and publication in the same transaction.
			_, err = resolveMain(ctx, repo, sha)
		}
		if err == nil && o.controlled() && o.approvePlan == "" {
			return errPreview
		}
		return err
	}
	// The default SQLite transaction takes the WAL writer slot immediately.
	// On recurring runs verify everything on a consistent read-only snapshot.
	// A product/document change or a write to references/approvals requires
	// a fresh atomic recheck. Never retry conflicts or validation errors.
	db = db.WithContext(ctx)
	if checkOnly {
		err = db.Transaction(syncOnce, &sql.TxOptions{ReadOnly: true})
		var sqliteErr sqlite3.Error
		if errors.Is(err, gitknowledge.ErrNeedsWrite) ||
			(errors.As(err, &sqliteErr) && sqliteErr.Code == sqlite3.ErrReadonly) {
			checkOnly = false
		}
	}
	if !checkOnly {
		err = db.Transaction(syncOnce)
	}
	if err != nil && !errors.Is(err, errPreview) {
		return err
	}
	report := map[string]any{
		"time": time.Now().Format(time.RFC3339), "commit": target, "kb_id": o.kb, "revision": p.Revision,
		"releases": releases, "added": docs.Added, "updated": docs.Updated, "removed": docs.Removed, "unchanged": docs.Unchanged,
	}
	if o.publishFull {
		report["publication_revision"] = receipt.Revision
		report["publication_changed"] = publicationChanged
		report["published_git_documents"] = len(docs.Paths)
		report["git_references"] = referenceCount
	}
	if o.controlled() {
		report["plan"], report["preview"], report["main"], report["pinned"] = plan, errors.Is(err, errPreview), sha, receipt.Pinned
	}
	if o.out == nil {
		o.out = os.Stdout
	}
	return json.NewEncoder(o.out).Encode(report)
}

func product(ctx context.Context, db *gorm.DB, tenant uint64) (catalog.Product, error) {
	products, err := center.List(ctx, db, tenant)
	if err != nil {
		return catalog.Product{}, err
	}
	for _, p := range products {
		if p.Enabled && p.ID == "nsag" && strings.EqualFold(p.Code, "nsag") {
			return p, nil
		}
	}
	return catalog.Product{}, errors.New("请先在租户中启用 NSAG 产品")
}

func (o options) bind(tx *gorm.DB, p *catalog.Product) error {
	bound := func(id string) bool {
		for _, r := range p.Resources {
			if r.Kind == types.KnowledgeBaseTypeDocument && r.Purpose == "answer" && r.Ref == id {
				return true
			}
		}
		return false
	}
	if o.template == "" {
		if !bound(o.kb) {
			return errors.New("Git 知识库未绑定，停止同步")
		}
		var count int64
		if err := tx.Table("support_git_documents").Where("tenant_id=? AND kb_id=?", o.tenant, o.kb).Count(&count).Error; err != nil {
			return err
		}
		if count == 0 {
			return errors.New("拒绝向非 Git 知识库导入")
		}
		return nil
	}
	if !bound(o.template) || bound(o.kb) {
		return errors.New("首次导入需指定已绑定的 NSAG 文档模板和新的知识库 ID")
	}
	var seed types.KnowledgeBase
	if err := tx.Where("tenant_id=? AND id=? AND type=? AND is_temporary=?", o.tenant, o.template, types.KnowledgeBaseTypeDocument, false).Take(&seed).Error; err != nil {
		return err
	}
	kb := types.KnowledgeBase{
		ID: o.kb, TenantID: o.tenant, CreatorID: seed.CreatorID,
		Name: "NSAG Git 产品与现场支持", Description: "从 NSAG 产品事实和现场支持目录同步。请在 Git 编辑原文，在产品中心审核适用版本和对外摘录。",
		Type: types.KnowledgeBaseTypeDocument, ChunkingConfig: seed.ChunkingConfig,
		IndexingStrategy: types.IndexingStrategy{KeywordEnabled: true},
		StorageBackendID: seed.StorageBackendID, StorageProviderConfig: seed.StorageProviderConfig,
		EmbeddingModelID: seed.EmbeddingModelID, SummaryModelID: seed.SummaryModelID,
	}
	if err := tx.Create(&kb).Error; err != nil {
		return err
	}
	p.Resources = append(p.Resources, catalog.Resource{Kind: kb.Type, Ref: kb.ID, Purpose: "answer", Scope: catalog.Scope{All: true}})
	return nil
}
