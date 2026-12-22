// Command aftersales-init creates a new standalone WeKnora SQLite database for
// pilot products. Only pass reviewed documents covered by the chosen scope.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/mail"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/center"
	"github.com/firesidefox/asfar/internal/aftersales/publication"
	"github.com/firesidefox/asfar/internal/application/repository/retriever/sqlite"
	"github.com/firesidefox/asfar/internal/application/service"
	"github.com/firesidefox/asfar/internal/database"
	"github.com/firesidefox/asfar/internal/infrastructure/chunker"
	"github.com/firesidefox/asfar/internal/logger"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/firesidefox/asfar/internal/types/interfaces"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
	gormlog "gorm.io/gorm/logger"
)

type options struct {
	path, email, agentID string
	tenant               uint64
	sources              []source
}

type source struct {
	Code  string   `json:"code"`
	Name  string   `json:"name"`
	Scope string   `json:"scope"`
	Files []string `json:"files"`
}

type imported struct {
	KBID      string `json:"kb_id"`
	ProductID string `json:"product_id"`
	Documents int    `json:"documents"`
	Chunks    int    `json:"chunks"`
}

type summary struct {
	TenantID uint64 `json:"tenant_id"`
	AgentID  string `json:"agent_id"`
	*imported
	Products []imported `json:"products,omitempty"`
}

func main() {
	logger.SetOutput(os.Stderr)
	if err := run(context.Background(), os.Args[1:], os.Stdout); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, w io.Writer) error {
	var o options
	var one source
	flags := flag.NewFlagSet("aftersales-init", flag.ContinueOnError)
	flags.StringVar(&o.path, "db", "", "new standalone SQLite path (must not exist)")
	flags.Uint64Var(&o.tenant, "tenant", 0, "tenant ID")
	flags.StringVar(&o.agentID, "agent", "", "custom reasoning agent ID")
	flags.StringVar(&one.Code, "product", "", "product code")
	flags.StringVar(&one.Name, "name", "", "product name, defaults to product code")
	flags.StringVar(&o.email, "owner-email", "", "optional tenant owner, password from WEKNORA_SUPPORT_OWNER_PASSWORD")
	flags.Func("file", "reviewed UTF-8 Markdown or text file to publish; repeatable", func(s string) error { one.Files = append(one.Files, s); return nil })
	manifest := flags.String("catalog", "", "JSON array of products with code, name, scope and files")
	flags.StringVar(&one.Scope, "scope", "", "approve all listed sources for all, a series (7.x), or a specific release")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || o.path == "" || o.tenant == 0 || !regexp.MustCompile(`^[a-zA-Z0-9_-]{1,36}$`).MatchString(o.agentID) || strings.HasPrefix(o.agentID, "builtin-") {
		return errors.New("请指定新库 -db、-tenant、-agent 和产品资料参数，详见 -help")
	}
	info := summary{TenantID: o.tenant, AgentID: o.agentID}
	if *manifest != "" {
		if len(one.Files) != 0 || one.Name != "" || one.Code != "" || one.Scope != "" {
			return errors.New("-catalog 与单产品参数不能同时使用")
		}
		f, err := os.Open(*manifest)
		if err != nil {
			return err
		}
		defer f.Close()
		dec := json.NewDecoder(f)
		dec.DisallowUnknownFields()
		if dec.Decode(&o.sources) != nil || dec.Decode(new(any)) != io.EOF || len(o.sources) == 0 {
			return errors.New("产品清单需为非空 JSON 数组")
		}
		for _, s := range o.sources {
			for j, file := range s.Files {
				if !filepath.IsAbs(file) {
					s.Files[j] = filepath.Join(filepath.Dir(*manifest), file)
				}
			}
		}
	} else {
		o.sources = []source{one}
	}
	for _, suffix := range []string{"", "-journal", "-wal", "-shm"} {
		if _, err := os.Lstat(o.path + suffix); !os.IsNotExist(err) {
			return errors.New("目标文件或数据库日志已存在，初始化不会覆盖已有库")
		}
	}
	// Link only a fully closed and validated database. The same-directory
	// hard link is atomic and cannot replace an existing file, even in a race.
	f, err := os.CreateTemp(filepath.Dir(o.path), "tmp-"+time.Now().Format("20060102")+"-support-init-*.sqlite")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err = f.Close(); err != nil {
		return err
	}
	if err = o.initialize(ctx, tmp, &info); err != nil {
		return err
	}
	if err = os.Link(tmp, o.path); err != nil {
		return err
	}
	if *manifest == "" {
		info.imported = &info.Products[0]
		info.Products = nil
	}
	return json.NewEncoder(w).Encode(info)
}

func (o options) initialize(ctx context.Context, path string, info *summary) (err error) {
	if err = database.RunMigrationsWithOptions("sqlite3://unused", database.MigrationOptions{SQLiteDBPath: path}); err != nil {
		return err
	}
	db, err := database.OpenSQLite(path, &gorm.Config{Logger: gormlog.Discard})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, database.CloseDB(db)) }()
	ctx = context.WithValue(ctx, types.TenantIDContextKey, o.tenant)
	if err = db.Create(&types.Tenant{ID: o.tenant, Name: "售后试点", Business: "after_sales"}).Error; err != nil {
		return err
	}
	owner := ""
	if o.email != "" {
		a, parseErr := mail.ParseAddress(o.email)
		if parseErr != nil || a.Address != o.email {
			return errors.New("请核对空间所有者邮箱")
		}
		password := os.Getenv("WEKNORA_SUPPORT_OWNER_PASSWORD")
		if err = service.ValidatePasswordPolicy(password, true); err != nil {
			return errors.New("请通过 WEKNORA_SUPPORT_OWNER_PASSWORD 设置符合复杂度要求的独立密码")
		}
		hash, hashErr := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if hashErr != nil {
			return hashErr
		}
		owner = uuid.NewString()
		if err = db.Create(&types.User{ID: owner, TenantID: o.tenant, Email: o.email, Username: "support-owner", PasswordHash: string(hash), IsActive: true}).Error; err != nil {
			return err
		}
		if err = db.Create(&types.TenantMember{UserID: owner, TenantID: o.tenant, Role: types.TenantRoleOwner, Status: types.TenantMemberStatusActive, JoinedAt: time.Now()}).Error; err != nil {
			return err
		}
	}
	ctx = context.WithValue(ctx, types.UserIDContextKey, "aftersales-init")
	agent := types.CustomAgent{ID: o.agentID, TenantID: o.tenant, CreatedBy: owner, Name: "售后支持",
		Config: types.CustomAgentConfig{AgentMode: types.AgentModeSmartReasoning, KBSelectionMode: "selected"}}
	index := sqlite.NewSQLiteRetrieveEngineRepository(db)
	for i, src := range o.sources {
		kb, importErr := src.ingest(ctx, db, index, o.tenant, owner)
		if importErr != nil {
			return fmt.Errorf("第 %d 个产品初始化失败: %w", i+1, importErr)
		}
		agent.Config.KnowledgeBases = append(agent.Config.KnowledgeBases, kb.KBID)
		info.Products = append(info.Products, kb)
	}
	agent.EnsureDefaults()
	if err = db.Create(&agent).Error; err != nil {
		return err
	}
	_, err = publication.Load(ctx, db, o.tenant, "D")
	return err
}

func (s source) ingest(ctx context.Context, db *gorm.DB, index interfaces.RetrieveEngineRepository, tenant uint64, owner string) (imported, error) {
	info := imported{KBID: uuid.NewString(), Documents: len(s.Files)}
	if s.Scope == "" || len(s.Files) == 0 {
		return info, errors.New("需指定已审核资料和适用范围")
	}
	var scope catalog.Scope
	switch {
	case s.Scope == "all":
		scope.All = true
	case strings.HasSuffix(s.Scope, ".x"):
		scope.Series = []string{s.Scope}
	default:
		scope.Include = []string{s.Scope}
	}
	if err := scope.Validate(); err != nil {
		return info, err
	}
	if s.Name == "" {
		s.Name = s.Code
	}
	binding := catalog.Resource{Ref: info.KBID, Kind: types.KnowledgeBaseTypeDocument, Purpose: "answer", Scope: scope}
	product := catalog.Product{Code: s.Code, Name: s.Name, Enabled: true, Resources: []catalog.Resource{binding}}
	cfg := chunker.DefaultConfig()
	cfg.Strategy = chunker.StrategyAuto
	kb := types.KnowledgeBase{ID: info.KBID, Name: s.Name + "售后资料", TenantID: tenant, CreatorID: owner, Type: binding.Kind,
		IndexingStrategy: types.IndexingStrategy{KeywordEnabled: true},
		ChunkingConfig:   types.ChunkingConfig{ChunkSize: cfg.ChunkSize, ChunkOverlap: cfg.ChunkOverlap, Separators: cfg.Separators, Strategy: cfg.Strategy}}
	if err := db.Create(&kb).Error; err != nil {
		return info, err
	}
	if err := center.Create(ctx, db, &product); err != nil {
		return info, err
	}
	info.ProductID = product.ID
	var docs []string
	for _, file := range s.Files {
		id, n, err := importFile(ctx, db, index, kb, cfg, file)
		if err != nil {
			return info, fmt.Errorf("第 %d 份资料导入失败: %w", len(docs)+1, err)
		}
		docs = append(docs, id)
		info.Chunks += n
	}
	return info, publication.PublishReviewedDocuments(ctx, db, product.ID, binding, docs)
}

func importFile(ctx context.Context, db *gorm.DB, index interfaces.RetrieveEngineRepository, kb types.KnowledgeBase, cfg chunker.SplitterConfig, path string) (string, int, error) {
	ext := strings.ToLower(filepath.Ext(path))
	stat, err := os.Stat(path)
	if err != nil || !stat.Mode().IsRegular() || (ext != ".md" && ext != ".markdown" && ext != ".txt") || stat.Size() > 800000 {
		return "", 0, errors.New("仅支持 UTF-8 Markdown 或纯文本资料，每份不超过 200000 字")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", 0, err
	}
	if !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 || len(bytes.TrimSpace(raw)) == 0 || utf8.RuneCount(raw) > 200000 {
		return "", 0, errors.New("文件内容为空、过长或不是有效 UTF-8 文本")
	}
	body := chunker.NormalizeLineEndings(string(raw))
	metadata, err := types.NewManualKnowledgeMetadata(body, types.ManualKnowledgeStatusPublish, 1).ToJSON()
	if err != nil {
		return "", 0, err
	}
	now := time.Now()
	doc := types.Knowledge{TenantID: kb.TenantID, KnowledgeBaseID: kb.ID, Type: types.KnowledgeTypeManual,
		Title: filepath.Base(path), FileName: filepath.Base(path), FileType: strings.TrimPrefix(ext, "."), FileSize: int64(len(raw)),
		FileHash: fmt.Sprintf("%x", sha256.Sum256(raw)), Source: "manual", Metadata: metadata, Channel: types.ChannelAPI,
		ParseStatus: types.ParseStatusCompleted, EnableStatus: "enabled", ProcessedAt: &now}
	if err = db.Create(&doc).Error; err != nil {
		return "", 0, err
	}
	var chunks []types.Chunk
	for _, part := range chunker.Split(body, cfg) {
		id := uuid.NewString()
		c := types.Chunk{ID: id, TenantID: kb.TenantID, KnowledgeBaseID: kb.ID, KnowledgeID: doc.ID, ChunkType: types.ChunkTypeText,
			ChunkIndex: part.Seq, Content: part.Content, SourceContent: part.Content, ContextHeader: part.ContextHeader,
			StartAt: part.Start, EndAt: part.End, IndexStatus: "ready", IsEnabled: true}
		if i := len(chunks); i > 0 {
			c.PreChunkID = chunks[i-1].ID
			chunks[i-1].NextChunkID = id
		}
		chunks = append(chunks, c)
	}
	if len(chunks) == 0 {
		return "", 0, errors.New("无法提取有效片段")
	}
	if err := db.CreateInBatches(&chunks, 100).Error; err != nil {
		return "", 0, err
	}
	// Keep the native SQLite keyword index usable independently of the
	// after-sales publication snapshot. No embedding model is required.
	rows := make([]*types.IndexInfo, 0, len(chunks))
	for _, c := range chunks {
		rows = append(rows, &types.IndexInfo{SourceID: c.ID, SourceType: types.ChunkSourceType, ChunkID: c.ID,
			KnowledgeBaseID: kb.ID, KnowledgeID: doc.ID, KnowledgeType: kb.Type, IsEnabled: true,
			Content: doc.Title + "\n" + c.EmbeddingContent()})
	}
	return doc.ID, len(chunks), index.BatchSave(ctx, rows, nil)
}
