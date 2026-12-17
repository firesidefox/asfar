// Package aftersales implements the isolated DingTalk support workflow.
// Ordinary WeKnora QA, title generation and attachment ingestion are not invoked.
package aftersales

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Tencent/WeKnora/internal/aftersales/ingress"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/utils"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrBinding    = errors.New("inactive or changed after-sales channel")
	ErrStale      = errors.New("after-sales turn no longer active")
	ErrInput      = errors.New("invalid after-sales message")
	ErrAgent      = errors.New("after-sales agent unavailable or in wrong mode")
	ErrRuntime    = errors.New("after-sales runtime unavailable")
	ErrUnverified = errors.New("unverified after-sales output")
)

type Binding struct {
	TenantID                  uint64
	ChannelID, BotID, AgentID string
	Revision, Connection      int64
}

type Runtime interface {
	Run(context.Context, codex.Input) (codex.Result, error)
}

type Config struct {
	DB          *gorm.DB
	Key         []byte
	Binding     Binding
	Runtime     Runtime
	Knowledge   *retrieval.Engine
	ReplyImages []PublishedImage
	// Snapshot identifies the complete immutable catalog, model and policy.
	// Changing it prevents reuse of queued results and previous SDK threads.
	Snapshot string
	Groups   map[string][]string
	// The pilot only accepts sanitized data. The media resolver must return
	// approved PNG/JPEG bytes, never a path supplied by a user.
	Image   func(context.Context, string) ([]byte, error)
	Timeout time.Duration
	Clock   func() time.Time
}

type Service struct {
	cfg      Config
	instance string
	active   sync.Map
}

func New(c Config) (*Service, error) {
	b := c.Binding
	if c.DB == nil || b.ChannelID == "" || b.TenantID == 0 || b.BotID == "" || b.AgentID == "" || b.Revision < 1 || b.Connection < 1 || len(c.Key) != 32 || c.Snapshot == "" {
		return nil, errors.New("incomplete support binding, snapshot or encryption key")
	}
	c.Key = append([]byte(nil), c.Key...)
	c.Groups = maps.Clone(c.Groups)
	for chat, ids := range c.Groups {
		c.Groups[chat] = slices.Clone(ids)
	}
	// Freeze media together with the publication snapshot.
	c.ReplyImages = append([]PublishedImage(nil), c.ReplyImages...)
	ids := map[string]bool{}
	for i, img := range c.ReplyImages {
		if img.ID == "" || ids[img.ID] || img.SourceRef == "" || img.ProductID == "" || img.Revision == "" || img.Expires.IsZero() {
			return nil, ErrInput
		}
		ids[img.ID] = true
		c.ReplyImages[i].Data = cleanImage(img.Data)
		if len(c.ReplyImages[i].Data) == 0 {
			return nil, ErrInput
		}
	}
	if c.Clock == nil {
		c.Clock = time.Now
	}
	if c.Timeout <= 0 {
		c.Timeout = 2 * time.Minute
	}
	return &Service{cfg: c, instance: uuid.NewString()}, nil
}

type session struct {
	ID                                           string
	TenantID                                     uint64
	Platform, ChannelID, ChatID, UserID, AgentID string
	ActiveSessionID                              string
	SessionEpoch, ClearCutoff, LatestAt, NextSeq int64
	ContextCipher                                string
}

func (session) TableName() string { return "support_session_state" }

type turn struct {
	ID                                           string
	TenantID                                     uint64
	Platform, ChannelID, ChatID, SourceMessageID string
	SourceCreatedAt                              int64
	BotIdentity                                  string
	BindingRevision                              int64
	StateID                                      string
	SessionEpoch, Seq                            int64
	FailureCode                                  string
	Kind, TargetTurnID, Status                   string
	ExecutionEpoch, LeaseUntil                   int64
	InputCipher, ResultCipher                    string
	CreatedMS                                    int64
}

func (turn) TableName() string { return "support_turns" }

type task struct {
	ID, TurnID, Kind, Target, Status string
	AttemptNo, StartedMS             int64
	MessageID                        string
}

func (task) TableName() string { return "support_delivery_tasks" }

type input struct {
	Message ingress.Message
	Codes   []string
	Webhook string
	Expiry  int64
}
type output struct {
	Body     string
	Next     *conversation
	Snapshot string
	Images   []PublishedImage
}

func (s *Service) seal(value any) (string, error) {
	b, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return utils.EncryptAESGCMAlways(string(b), s.cfg.Key)
}
func (s *Service) read(cipher string, dst any) error {
	if !strings.HasPrefix(cipher, utils.EncPrefix) {
		return ErrInput
	}
	raw, err := utils.DecryptAESGCM(cipher, s.cfg.Key)
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(raw), dst)
}

// A rotated credential invalidates only the old Stream receiver. Tasks that
// were already persisted may finish while the immutable binding still matches.
func (s *Service) check(tx *gorm.DB, receiving bool) error {
	b := s.cfg.Binding
	q := tx.Table("im_channels").Select("id").Where(
		"tenant_id=? AND id=? AND platform='dingtalk' AND bot_identity=? AND scenario='after_sales' AND agent_id=? AND binding_revision=? AND enabled=? AND mode='websocket' AND session_mode='user' AND deleted_at IS NULL",
		b.TenantID, b.ChannelID, "dingtalk:"+b.BotID, b.AgentID, b.Revision, true)
	if receiving {
		q = q.Where("connection_epoch=?", b.Connection)
	}
	var row struct{ ID string }
	err := q.Clauses(clause.Locking{Strength: "SHARE"}).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrBinding
	}
	return err
}

func lock(tx *gorm.DB) *gorm.DB {
	return tx.Clauses(clause.Locking{Strength: "UPDATE"})
}

func (s *Service) now() int64 { return s.cfg.Clock().UnixMilli() }

// The pilot binds a tenant's reasoning agent to an explicitly provisioned
// runtime. Never let the native default agent or model fill a missing binding.
func (s *Service) checkAgent(ctx context.Context) error {
	b := s.cfg.Binding
	var agent types.CustomAgent
	err := s.cfg.DB.WithContext(ctx).Select("config").Where("tenant_id=? AND id=? AND is_builtin=?", b.TenantID, b.AgentID, false).Take(&agent).Error
	if err != nil || !agent.IsAgentMode() {
		return ErrAgent
	}
	return nil
}
