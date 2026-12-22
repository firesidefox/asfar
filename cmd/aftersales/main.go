// Command aftersales replays sanitized DingTalk events in a disposable database.
// The default SDK only contacts the turn's loopback MCP server. Delivery always
// goes to the local writer, even when an operator supplies a real SDK.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/center"
	"github.com/firesidefox/asfar/internal/aftersales/gitknowledge"
	"github.com/firesidefox/asfar/internal/aftersales/publication"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/firesidefox/asfar/internal/database"
	"github.com/firesidefox/asfar/internal/im/dingtalk"
	"github.com/firesidefox/asfar/internal/logger"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

//go:embed catalog.json
var exampleCatalog []byte

//go:embed replay.jsonl
var exampleInput []byte

//go:embed multi-products.json
var multiProducts []byte

//go:embed multi-catalog.json
var multiCatalog []byte

//go:embed multi-replay.jsonl
var multiInput []byte

//go:embed offline.mjs
var offlineSDK []byte

func main() {
	logger.SetOutput(os.Stderr)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, os.Args[1:], os.Stdin, os.Stdout)
	cancel()
	if err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdin io.Reader, stdout io.Writer) error {
	flags := flag.NewFlagSet("aftersales", flag.ContinueOnError)
	catalogPath := flags.String("catalog", "", "产品知识快照 JSON 数组，默认使用 NSAG 演示数据")
	multi := flags.Bool("multi", false, "回放 NSAG、AISG、CA 三产品及版本兼容性示例")
	productPath := flags.String("products", "", "产品档案 JSON 数组，包含版本、资源和兼容记录")
	centerPath := flags.String("center-db", "", "只读加载产品中心的独立 SQLite 离线副本，需指定 -tenant")
	tenant := flags.Uint64("tenant", 0, "产品中心租户 ID，仅与 -center-db 一起使用")
	group := flags.String("group", "D", "检索试验组 A、B、C 或 D")
	input := flags.String("input", "", "脱敏钉钉 Stream JSONL，使用 - 从标准输入读取")
	sdk := flags.String("sdk", "", "可选的真实 Codex SDK 绝对路径，会向模型发送数据，需设置 WEKNORA_CODEX_API_KEY 和 WEKNORA_CODEX_MODEL")
	manual := flags.String("manual", "", "仅回放，明确授权将指定文档库全文供模型查阅，格式 产品ID:知识库ID。不会修改线上发布。")
	links := flags.String("manual-links", "", "仅配合 -manual，已核对的可交付资料 JSON 数组")
	repo := flags.String("manual-git", "", "与 -manual-commit 一起使用，离线 Git 仓库路径，只读绑定库及指定提交的产品指南")
	commit := flags.String("manual-commit", "", "仅配合 -manual-git，完整提交哈希")
	provider := flags.String("provider", "", "仅配合真实 SDK，留空使用默认服务，支持 deepseek、tencent-token-plan 和 aliyun-token-plan")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("请使用 -input 指定回放文件")
	}
	if *manual != "" && (*centerPath == "" || *group != "D") {
		return errors.New("-manual 只用于 D 组的独立产品中心副本")
	}
	if (*repo == "") != (*commit == "") || *repo != "" && *manual == "" {
		return errors.New("文件查证需要 -manual、-manual-git 和 -manual-commit")
	}
	if *links != "" && *manual == "" {
		return errors.New("-manual-links 需指定手册")
	}
	if *provider != "" && *sdk == "" {
		return errors.New("请检查 -provider 和 -sdk")
	}
	app := aftersales.Config{
		Binding:    aftersales.Binding{TenantID: 1, ChannelID: "channel", BotID: "bot", AgentID: "agent", Revision: 1, Connection: 1},
		TrialGroup: *group,
		Image:      exampleImage,
	}
	rows := exampleInput
	if *centerPath != "" {
		if *tenant == 0 || *multi || *catalogPath != "" || *productPath != "" {
			return errors.New("-center-db 需要指定非零 -tenant，不能与 -multi、-products 或 -catalog 混用")
		}
		db, err := publication.OpenReadOnly(*centerPath)
		if err != nil {
			return errors.New("无法只读打开产品中心，请指定已有的独立 SQLite 离线副本")
		}
		conn, err := db.DB()
		if err != nil {
			return errors.New("产品中心数据库不可用")
		}
		defer conn.Close()
		products, err := center.List(ctx, db, *tenant)
		if err != nil || len(products) == 0 {
			return errors.New("无法加载产品档案，请检查租户和产品中心数据库结构")
		}
		app.ProductDB, app.Binding.TenantID, app.Snapshot = db, *tenant, "center"
		if *manual != "" {
			product, kb, _ := strings.Cut(*manual, ":")
			if err := attachManual(ctx, &app, product, kb); err != nil {
				return err
			}
			if *links != "" {
				var resources []aftersales.ManualLink
				raw, err := os.ReadFile(*links)
				if err != nil || json.Unmarshal(raw, &resources) != nil {
					return errors.New("无法读取已审核的资料入口")
				}
				app.Handbook, err = app.Handbook.WithLinks(resources)
				if err != nil {
					return err
				}
			}
			if *repo != "" {
				files, err := gitknowledge.ReplayFiles(ctx, db, *tenant, kb, *repo, *commit)
				if err != nil {
					return err
				}
				app.Handbook, err = app.Handbook.WithLibrary(files)
				if err != nil {
					return err
				}
			}
		}
	} else {
		if *tenant != 0 {
			return errors.New("-tenant 仅与 -center-db 一起使用")
		}
		if *multi {
			rows = multiInput
		}
		if err := loadCatalog(&app, *multi, *catalogPath, *productPath); err != nil {
			return err
		}
	}
	var source io.Reader = bytes.NewReader(rows)
	if *input == "-" {
		source = stdin
	} else if *input != "" {
		f, err := os.Open(*input)
		if err != nil {
			return err
		}
		defer f.Close()
		source = f
	}

	prefix := "tmp-" + time.Now().Format("20060102") + "-support-replay"
	root, err := os.MkdirTemp("", prefix+"-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)
	node, err := exec.LookPath("node")
	if err != nil {
		return err
	}
	cfg := codex.Config{NodePath: node, SDKPath: *sdk, HomeDir: filepath.Join(root, "runtime")}
	if *repo != "" {
		// Multi-step file inspection may take several tool rounds in a replay.
		cfg.Timeout, app.Timeout = 6*time.Minute, 6*time.Minute
	}
	if *sdk == "" {
		cfg.Model, cfg.APIKey = "offline", "offline"
		cfg.SDKPath = filepath.Join(root, prefix+".mjs")
		if err := os.WriteFile(cfg.SDKPath, offlineSDK, 0600); err != nil {
			return err
		}
	} else {
		cfg.Model, cfg.APIKey = os.Getenv("WEKNORA_CODEX_MODEL"), os.Getenv("WEKNORA_CODEX_API_KEY")
		cfg.Provider = *provider
	}
	rt, err := codex.New(cfg)
	if err != nil {
		return err
	}
	path := filepath.Join(root, prefix+".db")
	if err := database.RunMigrationsWithOptions("sqlite3://unused", database.MigrationOptions{SQLiteDBPath: path}); err != nil {
		return err
	}
	db, err := gorm.Open(sqlite.Open(path+"?_busy_timeout=5000&_foreign_keys=on&_txlock=immediate"), &gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Silent)})
	if err != nil {
		return err
	}
	conn, err := db.DB()
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := db.Exec(`INSERT INTO custom_agents(id,tenant_id,name,config) VALUES ('agent',?,'售后','{"agent_mode":"smart-reasoning"}')`, app.Binding.TenantID).Error; err != nil {
		return err
	}
	if err := db.Exec(`INSERT INTO im_channels (id,tenant_id,platform,agent_id,bot_identity,scenario,binding_revision,connection_epoch)
		VALUES ('channel',?,'dingtalk','agent','dingtalk:bot','after_sales',1,1)`, app.Binding.TenantID).Error; err != nil {
		return err
	}
	key := make([]byte, 32)
	rand.Read(key)
	app.DB, app.Key, app.Runtime = db, key, rt
	app.Snapshot += "-" + *group + "-" + cfg.Model
	return replay(ctx, app, source, stdout)
}

func loadCatalog(app *aftersales.Config, multi bool, catalogPath, productPath string) error {
	raw := exampleCatalog
	var profiles []byte
	if multi {
		raw, profiles = multiCatalog, multiProducts
	}
	if catalogPath != "" {
		data, err := os.ReadFile(catalogPath)
		if err != nil {
			return err
		}
		raw = data
	}
	if productPath != "" {
		data, err := os.ReadFile(productPath)
		if err != nil {
			return err
		}
		profiles = data
	}
	// aftersales.New validates and fingerprints this catalog exactly as it
	// does for any other explicitly supplied set of product definitions.
	if multi || productPath != "" {
		if json.Unmarshal(profiles, &app.Products) != nil || len(app.Products) == 0 {
			return errors.New("请输入有效的产品档案数组")
		}
	}
	var products []retrieval.Product
	if err := json.Unmarshal(raw, &products); err != nil {
		return err
	}
	engine, err := retrieval.New(products, retrieval.WithGroup(app.TrialGroup))
	if err != nil {
		return err
	}
	app.Knowledge = engine
	app.Groups = map[string][]string{"room": {"nsag"}}
	app.Snapshot = fmt.Sprintf("%x", sha256.Sum256(raw))
	return nil
}

func replay(ctx context.Context, cfg aftersales.Config, source io.Reader, stdout io.Writer) error {
	now := time.UnixMilli(1)
	cfg.Clock = func() time.Time { return now }
	svc, err := aftersales.New(cfg)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(stdout)
	scanner := bufio.NewScanner(source)
	scanner.Buffer(nil, 1<<20)
	for line := 1; scanner.Scan(); line++ {
		if len(bytes.TrimSpace(scanner.Bytes())) == 0 {
			continue
		}
		m, err := dingtalk.ParseSupportMessage(scanner.Bytes(), "corp")
		if err != nil {
			return fmt.Errorf("第 %d 行 %w", line, err)
		}
		// Use a monotone event clock so historical replies can match their
		// own pending question. Never store or call a supplied webhook.
		now = time.UnixMilli(max(now.UnixMilli(), m.CreatedAt))
		m.Webhook, m.WebhookExpiry = "", 0
		receipt, err := svc.Receive(ctx, m)
		if err != nil {
			return fmt.Errorf("第 %d 行 %w", line, err)
		}
		_, processErr := svc.Process(ctx)
		record := map[string]any{"line": line, "group": cfg.TrialGroup, "receipt": receipt.Status, "duplicate": receipt.Duplicate}
		_, err = svc.Deliver(ctx, func(_ context.Context, d aftersales.Delivery) aftersales.Confirmation {
			record["simulated_reply"] = d.Text
			record["simulated_at_ms"] = cfg.Clock().UnixMilli()
			record["image_count"] = len(d.Images)
			return aftersales.Confirmation{Status: "sent", MessageID: "out-" + d.MessageID}
		})
		if err != nil {
			return err
		}
		if err := encoder.Encode(record); err != nil {
			return err
		}
		if processErr != nil {
			return fmt.Errorf("第 %d 行 %w", line, processErr)
		}
	}
	return scanner.Err()
}

// Only these two synthetic placeholders are resolvable. No URL, filesystem
// path or download code from a replay is dereferenced.
func exampleImage(_ context.Context, code string) ([]byte, error) {
	if code != "image-1" && code != "image-2" {
		return nil, errors.New("unknown replay image")
	}
	img := image.NewGray(image.Rect(0, 0, 16, 16))
	img.SetGray(0, 0, color.Gray{Y: code[len(code)-1]})
	var b bytes.Buffer
	err := png.Encode(&b, img)
	return b.Bytes(), err
}
