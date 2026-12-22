// Command aftersales-bot runs one dedicated DingTalk Stream channel.
package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/publication"
	"github.com/firesidefox/asfar/internal/aftersales/roster"
	"github.com/firesidefox/asfar/internal/database"
	"github.com/firesidefox/asfar/internal/im/dingtalk"
	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type options struct {
	mode, path, bot, corp, agent, channel, chat, sdk, home, secret string
	sourceRoot, gatewayRoot, imageOCR                              string
	publishedLinks, publishedImages                                string
	gitImageRepo, gitImageApprovals                                string
	cardTemplate                                                   string
	clientKB, clientSourceRoot, issueIndex, kws                    string
	issueEvidence                                                  bool
	pg, images, configuredGroupsOnly                               bool
	key                                                            []byte
	tenant                                                         uint64
	maxBytes, maxMentions                                          int
}

func (o *options) parse(args []string) error {
	flags := flag.NewFlagSet("aftersales-bot", flag.ContinueOnError)
	flags.StringVar(&o.mode, "mode", "check", "provision, check, enable, disable, rotate, serve, backfill-ticket-senders")
	flags.StringVar(&o.path, "db", "", "Existing WeKnora SQLite database")
	flags.BoolVar(&o.pg, "postgres", false, "Read WEKNORA_SUPPORT_POSTGRES_DSN instead of SQLite")
	flags.Uint64Var(&o.tenant, "tenant", 0, "WeKnora tenant ID")
	flags.StringVar(&o.agent, "agent", "", "Existing custom reasoning agent ID")
	flags.StringVar(&o.bot, "bot", "", "DingTalk client ID (robot code)")
	flags.StringVar(&o.corp, "corp", "", "DingTalk enterprise ID")
	flags.StringVar(&o.channel, "channel", "", "Provisioned support channel ID")
	flags.StringVar(&o.chat, "chat", "", "Verify a configured group in check mode or restrict serve to this one group")
	flags.StringVar(&o.cardTemplate, "ai-card-template", "", "Pilot AI reply cards (requires -chat and a supported public template ID)")
	flags.StringVar(&o.sdk, "sdk", "", "Absolute Codex SDK entry path")
	flags.StringVar(&o.home, "home", "", "Absolute private runtime directory for this channel")
	flags.StringVar(&o.sourceRoot, "source-root", "", "Optional absolute directory of approved local bare <repository_ref>.git mirrors")
	flags.StringVar(&o.publishedLinks, "published-links", "", "Optional absolute path to the approved publication links manifest")
	flags.StringVar(&o.gitImageRepo, "git-image-repo", "", "Local bare Git knowledge repository for reply images")
	flags.StringVar(&o.gitImageApprovals, "git-image-approvals", "", "Reviewed Git image path to SHA256 manifest")
	flags.StringVar(&o.publishedImages, "published-images", "", "Optional absolute path to the approved reply images manifest")
	flags.StringVar(&o.clientKB, "nsag-client-kb", "", "Private client guidance SQLite snapshot")
	flags.StringVar(&o.clientSourceRoot, "nsag-client-sources", "", "Pinned client repository directory")
	flags.StringVar(&o.gatewayRoot, "nsag-module-sources", "", "Auxiliary module snapshots outside the gateway release index")
	flags.StringVar(&o.issueIndex, "nsag-issue-index", "", "Private Redmine scope and patch index")
	flags.StringVar(&o.kws, "nsag-kws", "", "Optional KWS executable for explicitly named, indexed ticket status")
	flags.BoolVar(&o.issueEvidence, "nsag-kws-evidence", false, "Enable explicit single-ticket body and named text attachment checks on the configured channel")
	flags.IntVar(&o.maxBytes, "max-bytes", 0, "Verified encoded Session Webhook body limit")
	flags.IntVar(&o.maxMentions, "max-mentions", 0, "Verified per-message @ limit")
	flags.BoolVar(&o.images, "trusted-redacted-images", false, "Only for groups restricted to pre-redacted screenshots")
	flags.StringVar(&o.imageOCR, "image-ocr", "", "Absolute offline OCR executable. Send extracted screenshot text instead of pixels")
	flags.BoolVar(&o.configuredGroupsOnly, "configured-groups-only", true, "Restrict replies to configured groups (false enables general questions in unlisted groups)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	switch o.mode {
	case "provision", "check", "enable", "disable", "rotate", "serve", "backfill-ticket-senders":
	default:
		return errors.New("未知的运行模式")
	}
	if flags.NArg() != 0 || o.pg == (o.path != "") || o.tenant == 0 || (o.mode == "provision") != (o.channel == "") || o.mode != "check" && o.mode != "serve" && o.chat != "" {
		return errors.New("请核对 -mode、数据库、租户与频道参数")
	}
	if o.pg && strings.TrimSpace(os.Getenv("WEKNORA_SUPPORT_POSTGRES_DSN")) == "" {
		return errors.New("请设置 WEKNORA_SUPPORT_POSTGRES_DSN")
	}
	for _, s := range []string{o.bot, o.corp, o.agent} {
		if s == "" || strings.TrimSpace(s) != s || strings.ContainsAny(s, "\x00\r\n\t ") {
			return errBinding
		}
	}
	var err error
	o.key, err = hex.DecodeString(os.Getenv("WEKNORA_SUPPORT_KEY"))
	if err != nil || len(o.key) != 32 {
		return errors.New("请设置 64 位十六进制 WEKNORA_SUPPORT_KEY")
	}
	o.secret = os.Getenv("WEKNORA_DINGTALK_SECRET")
	if o.mode != "disable" && strings.TrimSpace(o.secret) == "" {
		return errors.New("请设置 WEKNORA_DINGTALK_SECRET")
	}
	if o.mode == "serve" && (o.maxBytes <= 0 || o.maxMentions <= 0 || !filepath.IsAbs(o.sdk) || !filepath.IsAbs(o.home)) {
		return errors.New("启动需提供 -max-bytes、-max-mentions 和 -sdk、-home 的绝对路径")
	}
	if o.cardTemplate != "" && (o.mode != "serve" || o.chat == "" || !dingtalk.ValidSupportCardTemplate(o.cardTemplate)) {
		return errors.New("AI 卡片试点需指定唯一服务群及受支持的卡片模板")
	}
	if o.sourceRoot != "" && !filepath.IsAbs(o.sourceRoot) {
		return errors.New("-source-root 需指定本地只读仓库根目录的绝对路径")
	}
	if o.publishedLinks != "" && !filepath.IsAbs(o.publishedLinks) {
		return errors.New("-published-links 需指定已核准资料入口清单的绝对路径")
	}
	if (o.gitImageRepo != "" || o.gitImageApprovals != "") && (!filepath.IsAbs(o.gitImageRepo) || !filepath.IsAbs(o.gitImageApprovals)) {
		return errors.New("Git 配图需配置镜像和审核清单的绝对路径")
	}
	if o.publishedImages != "" && !filepath.IsAbs(o.publishedImages) {
		return errors.New("-published-images 需指定已核准回复配图清单的绝对路径")
	}
	if o.imageOCR != "" && (!o.images || !filepath.IsAbs(o.imageOCR)) {
		return errors.New("-image-ocr 需启用预脱敏截图并提供本机识别程序的绝对路径")
	}
	for _, path := range []string{o.clientKB, o.clientSourceRoot, o.gatewayRoot, o.issueIndex, o.kws} {
		if path != "" && !filepath.IsAbs(path) {
			return errors.New("NSAG 关联资料必须提供绝对路径")
		}
	}
	if o.issueEvidence && (o.kws == "" || o.chat == "") {
		return errors.New("工单证据读取需指定 KWS 和唯一服务群")
	}
	if o.kws != "" && o.issueIndex == "" {
		return errors.New("KWS 需配套工单索引")
	}
	return nil
}

func (o options) open() (*gorm.DB, error) {
	cfg := &gorm.Config{Logger: logger.Discard}
	if o.pg {
		return gorm.Open(postgres.Open(os.Getenv("WEKNORA_SUPPORT_POSTGRES_DSN")), cfg)
	}
	path, err := filepath.Abs(o.path)
	if err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: "mode=rw"}
	if o.mode == "check" {
		return gorm.Open(sqlite.Open(database.BuildSQLiteReadDSN(u.String())), cfg)
	}
	return database.OpenSQLite(u.String(), cfg)
}

func run(ctx context.Context, args []string, stdout io.Writer) error {
	var o options
	if err := o.parse(args); err != nil {
		return err
	}
	db, err := o.open()
	if err != nil {
		return errors.New("无法打开现有 WeKnora 数据库")
	}
	defer database.CloseDB(db)
	b, enabled, err := o.configure(db.WithContext(ctx))
	if err != nil {
		return err
	}
	if o.chat != "" {
		if _, err := roster.GroupFor(db.WithContext(ctx), b.TenantID, b.ChannelID, o.chat); err != nil {
			return errors.New("指定服务群未配置或已停用，请核对群和频道")
		}
	}
	if o.mode == "serve" {
		adapter := dingtalk.NewAdapter(o.bot, o.secret, "")
		return o.serve(ctx, db, b, o.connect, dingtalk.SendSupportReply, dingtalk.NewDirectoryClient(o.bot, o.secret), adapter.AcknowledgeSupportMessage)
	}
	if o.mode == "backfill-ticket-senders" {
		key := aftersales.TicketArchiveKey()
		if len(key) == 0 {
			key = o.key
		}
		result, err := aftersales.BackfillTicketSenders(ctx, db, b, o.corp, key)
		if err != nil {
			return err
		}
		return json.NewEncoder(stdout).Encode(result)
	}
	result := map[string]any{"channel_id": b.ChannelID, "binding_revision": b.Revision, "connection_epoch": b.Connection, "enabled": enabled}
	if o.mode == "check" {
		cfg, closeSources, err := o.supplements()
		if err != nil {
			return err
		}
		closeSources()
		if o.gitImageRepo != "" {
			g, _, err := newGitImages(o.gitImageRepo, o.gitImageApprovals)
			if err != nil {
				return err
			}
			snap, err := publication.Load(ctx, db, b.TenantID, "D")
			if err != nil {
				return err
			}
			images := g.load(ctx, snap.ID, snap.Engine)
			result["git_images"] = g.report
			result["git_image_bindings"] = aftersales.CheckPublishedImages(ctx, db, b.TenantID, images)
		}
		if o.publishedImages != "" {
			result["published_images"] = aftersales.CheckPublishedImages(ctx, db, b.TenantID, cfg.ReplyImages)
		}
	}
	return json.NewEncoder(stdout).Encode(result)
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
