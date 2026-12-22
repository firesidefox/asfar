package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/aftersales/roster"
	"github.com/firesidefox/asfar/internal/aftersales/semantic"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/firesidefox/asfar/internal/im/dingtalk"
	"github.com/firesidefox/asfar/internal/ratelimit"
	"gorm.io/gorm"
)

type receiver func(context.Context, ingress.Message) error

type stream interface {
	Start(context.Context) error
	Close()
}

func (o options) connect(receive receiver) stream {
	return dingtalk.NewSupportLongConnClient(o.bot, o.secret, o.corp, receive)
}

func (o options) runtime(ctx context.Context, db *gorm.DB) (aftersales.RuntimeBinding, error) {
	model, direct, err := o.agentModel(ctx, db)
	if err != nil {
		return aftersales.RuntimeBinding{}, err
	}
	node, err := exec.LookPath("node")
	if err != nil {
		return aftersales.RuntimeBinding{}, codex.ErrConfiguration
	}
	model.NodePath, model.SDKPath = node, o.sdk
	model.Timeout = aftersales.PublishedGuidanceTimeout
	// A model switch or key rotation must not resume another provider's thread.
	scope := sha256.Sum256([]byte(model.Provider + "\x00" + model.Model + "\x00" + model.OllamaURL + "\x00" + model.APIKey))
	model.HomeDir = filepath.Join(o.home, o.channel, fmt.Sprintf("%x", scope[:16]))
	rt, err := codex.New(model)
	if err != nil {
		return aftersales.RuntimeBinding{}, err
	}
	sdk, err := os.ReadFile(o.sdk)
	if err != nil {
		return aftersales.RuntimeBinding{}, codex.ErrSDK
	}
	id := fmt.Sprintf("%x/%x/images=%t/configured=%t/bridge=%s", scope, sha256.Sum256(sdk), o.images, o.configuredGroupsOnly, codex.BridgeRevision())
	return aftersales.RuntimeBinding{Runtime: rt, Revision: id, Model: model.Model, DirectImages: direct}, nil
}

func (o options) serve(ctx context.Context, db *gorm.DB, b aftersales.Binding, connect func(receiver) stream, post func(context.Context, dingtalk.SupportDelivery) (dingtalk.SupportReceipt, error), directory roster.DirectoryReader, acknowledge func(context.Context, string, string) error) error {
	resolve := func(ctx context.Context) (aftersales.RuntimeBinding, error) { return o.runtime(ctx, db) }
	initial, err := resolve(ctx)
	if err != nil {
		return err
	}

	// Fence callbacks from an old process. Previously persisted work keeps
	// its binding revision, so draining it is independent of Stream rotation.
	b.Connection++
	cfg, closeSources, err := o.supplements()
	if err != nil {
		return err
	}
	defer closeSources()
	cfg.DB, cfg.ProductDB, cfg.Binding, cfg.CorpID, cfg.Key, cfg.TrialGroup = db, db, b, o.corp, o.key, "D"
	var nativeSemantic semantic.Cache
	if db.Dialector.Name() == "sqlite" {
		cfg.SemanticKnowledge = func(ctx context.Context, id string, e *retrieval.Engine) *retrieval.Engine {
			return nativeSemantic.Load(ctx, db, b.TenantID, id, e)
		}
	}
	cfg.ArchiveKey = aftersales.TicketArchiveKey()
	if len(cfg.ArchiveKey) == 0 {
		cfg.ArchiveKey = o.key
	}
	cfg.ArchiveReply = func(d aftersales.Delivery) string { return o.request(d).Text }
	cfg.ResolveRuntime, cfg.ValidateDelivery, cfg.Image = resolve, o.validateDelivery, o.imageResolver()
	if len(cfg.ReplyImages) > 0 || cfg.GitReplyImages != nil {
		adapter := dingtalk.NewAdapter(o.bot, o.secret, "")
		cfg.PrepareImages = o.prepareImages(adapter.UploadSupportImages)
	}
	cfg.MaxMentions = o.maxMentions
	cfg.ConfiguredGroupsOnly, cfg.OnlyChatID = o.configuredGroupsOnly || o.chat != "", o.chat
	cfg.ComposeGuidance = true
	cfg.Timeout = aftersales.PublishedGuidanceTimeout
	history := &roster.LoadRecorder{DB: db, Tenant: b.TenantID, Channel: b.ChannelID,
		Revision: b.Revision, Connection: b.Connection, Snapshot: cfg.Supplements.Version(),
		Guidance: aftersales.GuidanceRevision, Bridge: codex.BridgeRevision()}
	cfg.PublicationModel = aftersales.PublicationModel{Name: initial.Model, DirectImages: initial.DirectImages}
	var cards *progressCards
	if o.cardTemplate != "" {
		cards = &progressCards{options: o, api: dingtalk.NewAdapter(o.bot, o.secret, "")}
	}
	cfg.ObservePublication = func(ctx context.Context, id string, engine *retrieval.Engine, model aftersales.PublicationModel) {
		write, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if err := history.Record(write, id, engine, model.Name, model.DirectImages); err != nil {
			log.Print("support_publication_history outcome=unavailable")
		}
	}
	cfg.Observe = func(d aftersales.Diagnostic) {
		record, err := json.Marshal(d)
		if err == nil {
			log.Printf("support_trace %s", record)
		}
		if cards != nil {
			cards.observe(d)
		}
	}
	if err := cfg.BindReleaseSource(o.sourceRoot, b.TenantID); err != nil {
		return err
	}
	svc, err := aftersales.New(cfg)
	if err != nil {
		return errors.New("无法初始化售后运行配置")
	}
	if cards != nil {
		cards.service = svc
	}
	active := func(epoch int64) *gorm.DB {
		return o.channelScope(db.WithContext(ctx)).Where("enabled=? AND binding_revision=? AND connection_epoch=?", true, b.Revision, epoch)
	}
	if result := active(b.Connection-1).UpdateColumn("connection_epoch", b.Connection); result.Error != nil || result.RowsAffected != 1 {
		return errBinding
	}
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	limiter := ratelimit.New(nil, "support:", time.Minute, "")
	go limiter.StartCleanup(run.Done())
	var receiving sync.RWMutex
	conn := connect(func(_ context.Context, m ingress.Message) error {
		receiving.RLock()
		defer receiving.RUnlock()
		if err := run.Err(); err != nil {
			log.Print("support_ingress outcome=stopping")
			return err
		}
		if m.Command == "" && !limiter.Allow(run, m.ChatID+"\x00"+m.UserID, 10) {
			log.Print("support_ingress outcome=rate_limited")
			return errors.New("support intake busy")
		}
		write, stop := context.WithTimeout(run, 10*time.Second)
		defer stop()
		receipt, err := svc.Receive(write, m)
		switch {
		case errors.Is(err, aftersales.ErrInput):
			// Ignore messages outside the configured service groups or triggers.
			log.Print("support_ingress outcome=ignored_input")
			return nil
		case err != nil:
			log.Print("support_ingress outcome=commit_failed")
		case receipt.Duplicate:
			log.Print("support_ingress outcome=duplicate")
		default:
			log.Print("support_ingress outcome=stored")
			if acknowledge != nil && receipt.Status != "ignored" {
				go func() {
					ackCtx, cancelAck := context.WithTimeout(run, 5*time.Second)
					defer cancelAck()
					if err := acknowledge(ackCtx, m.ChatID, m.ID); err != nil {
						log.Print("support_ack outcome=failed")
					} else {
						log.Print("support_ack outcome=sent")
					}
				}()
			}
		}
		return err
	})
	defer func() {
		cancel()
		conn.Close()
		receiving.Lock()
		receiving.Unlock()
	}()
	if err := conn.Start(run); err != nil {
		return errors.New("钉钉 Stream 连接失败")
	}
	if version := cfg.Supplements.Version(); version != "" {
		log.Printf("support_snapshot epoch=%d binding_revision=%d version=%s", b.Connection, b.Revision, version)
	}
	log.Printf("售后频道已连接，开始处理持久化队列 bridge_sha256=%s guidance=%s", codex.BridgeRevision(), aftersales.GuidanceRevision)
	var workers sync.WaitGroup
	// Stop taking jobs at shutdown. Give an in-flight webhook time to record
	// the actual result. The sender never retries on a transport error.
	work, stop := context.WithCancel(context.WithoutCancel(ctx))
	defer func() {
		cancel()
		deadline := time.AfterFunc(20*time.Second, stop)
		workers.Wait()
		deadline.Stop()
		stop()
	}()
	send := o.sender(post)
	if cards != nil {
		send = cards.sender(send)
		workers.Go(func() { cards.run(run) })
	}
	// Warm once after Stream is receiving, before either worker claims a
	// question. Delivery and the channel check below stay independent.
	warm := sync.OnceFunc(func() {
		if db.Dialector.Name() != "sqlite" {
			return
		}
		ctx, cancel := context.WithTimeout(run, 90*time.Second)
		defer cancel()
		start := time.Now()
		outcome := "ready"
		if err := svc.WarmPublications(ctx); err != nil {
			outcome = "failed"
			if ctx.Err() == context.DeadlineExceeded {
				outcome = "timeout"
			} else if run.Err() != nil {
				outcome = "cancelled"
			}
		}
		log.Printf("support_publication_warmup outcome=%s elapsed_ms=%d", outcome, time.Since(start).Milliseconds())
	})
	for range 2 {
		workers.Go(func() {
			warm()
			drain(run, work, svc.Process)
		})
	}
	workers.Go(func() {
		drain(run, work, func(ctx context.Context) (bool, error) { return svc.Deliver(ctx, send) })
	})
	if directory != nil {
		workers.Go(func() {
			for run.Err() == nil {
				syncCtx, done := context.WithTimeout(run, 10*time.Minute)
				_, err := roster.SyncDirectoryOnce(syncCtx, db, b.TenantID, b.ChannelID, "dingtalk:"+o.bot, b.Revision, b.Connection, directory, time.Now())
				done()
				if err != nil && run.Err() == nil {
					log.Print("售后人员同步任务执行失败，请检查后台状态")
				}
				select {
				case <-run.Done():
					return
				case <-time.After(5 * time.Second):
				}
			}
		})
	}

	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
			var n int64
			if err := active(b.Connection).Count(&n).Error; err != nil {
				if ctx.Err() != nil {
					return nil
				}
				return errors.New("无法复核频道状态")
			}
			if n != 1 {
				return errBinding
			}
		}
	}
}

func drain(run, work context.Context, next func(context.Context) (bool, error)) {
	for run.Err() == nil {
		did, err := next(work)
		if err != nil {
			log.Print("售后任务执行或记录失败，请检查后台状态")
		} else if did {
			continue
		}
		select {
		case <-run.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
}
