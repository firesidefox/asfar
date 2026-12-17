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
	"time"

	"github.com/Tencent/WeKnora/internal/aftersales"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/Tencent/WeKnora/internal/database"
	"github.com/Tencent/WeKnora/internal/im/dingtalk"
	"github.com/Tencent/WeKnora/internal/logger"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

//go:embed catalog.json
var exampleCatalog []byte

//go:embed replay.jsonl
var exampleInput []byte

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
	catalog := flags.String("catalog", "", "产品知识快照 JSON 数组，默认使用 NSAG 演示数据")
	group := flags.String("group", "D", "检索试验组 A、B、C 或 D")
	input := flags.String("input", "", "脱敏钉钉 Stream JSONL，使用 - 从标准输入读取")
	sdk := flags.String("sdk", "", "可选的真实 Codex SDK 绝对路径，会向模型发送数据，需设置 WEKNORA_CODEX_API_KEY 和 WEKNORA_CODEX_MODEL")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("请使用 -input 指定回放文件")
	}
	raw := exampleCatalog
	if *catalog != "" {
		data, err := os.ReadFile(*catalog)
		if err != nil {
			return err
		}
		raw = data
	}
	var products []retrieval.Product
	if err := json.Unmarshal(raw, &products); err != nil {
		return err
	}
	engine, err := retrieval.New(products, retrieval.WithGroup(*group))
	if err != nil {
		return err
	}
	var source io.Reader = bytes.NewReader(exampleInput)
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
	if *sdk == "" {
		cfg.Model, cfg.APIKey = "offline", "offline"
		cfg.SDKPath = filepath.Join(root, prefix+".mjs")
		if err := os.WriteFile(cfg.SDKPath, offlineSDK, 0600); err != nil {
			return err
		}
	} else {
		cfg.Model, cfg.APIKey = os.Getenv("WEKNORA_CODEX_MODEL"), os.Getenv("WEKNORA_CODEX_API_KEY")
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
	if err := db.Exec(`INSERT INTO custom_agents(id,tenant_id,name,config) VALUES ('agent',1,'售后','{"agent_mode":"smart-reasoning"}')`).Error; err != nil {
		return err
	}
	if err := db.Exec(`INSERT INTO im_channels (id,tenant_id,platform,agent_id,bot_identity,scenario,binding_revision,connection_epoch)
		VALUES ('channel',1,'dingtalk','agent','dingtalk:bot','after_sales',1,1)`).Error; err != nil {
		return err
	}
	key := make([]byte, 32)
	rand.Read(key)
	return replay(ctx, aftersales.Config{
		DB: db, Key: key, Runtime: rt, Knowledge: engine, Image: exampleImage,
		Groups:   map[string][]string{"room": {"nsag"}},
		Binding:  aftersales.Binding{TenantID: 1, ChannelID: "channel", BotID: "bot", AgentID: "agent", Revision: 1, Connection: 1},
		Snapshot: fmt.Sprintf("%x-%s-%s", sha256.Sum256(raw), *group, cfg.Model),
	}, source, stdout, *group)
}

func replay(ctx context.Context, cfg aftersales.Config, source io.Reader, stdout io.Writer, group string) error {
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
		record := map[string]any{"line": line, "group": group, "receipt": receipt.Status, "duplicate": receipt.Duplicate}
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
