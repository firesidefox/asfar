// Package aftersales implements the isolated DingTalk support workflow.
// Ordinary WeKnora QA, title generation and attachment ingestion are not invoked.
package aftersales

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/clientsource"
	"github.com/firesidefox/asfar/internal/aftersales/duty"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/publication"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/aftersales/source"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/firesidefox/asfar/internal/utils"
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

// GuidanceRevision identifies the host's routing and conversation rules.
// Replays and live service snapshots must invalidate old guidance together.
const GuidanceRevision = "guidance-v232"

// PublishedGuidanceTimeout is the shared deadline for the production
// support worker and its live replay, aligned with the online Demo worker.
const PublishedGuidanceTimeout = 10 * time.Minute

type Runtime interface {
	Run(context.Context, codex.Input) (codex.Result, error)
}

// RuntimeBinding keeps image delivery policy and model selection on the
// same agent revision. Never send pixel data as a fallback for failed OCR.
type RuntimeBinding struct {
	Runtime      Runtime
	Revision     string
	Model        string
	DirectImages bool
}

// PublicationModel contains only display metadata. Revision includes
// credentials in its digest and must never be exported to load history.
type PublicationModel struct {
	Name         string
	DirectImages bool
}

type Config struct {
	// A pilot can be restricted to explicitly enabled groups. Otherwise
	// a group without configuration has no default product or verified roster.
	CorpID               string
	ConfiguredGroupsOnly bool
	OnlyChatID           string // Optional single-group pilot, including recovery of queued work.
	ValidateDelivery     func(Delivery) error
	// PrepareImages uploads approved media without posting a reply. The
	// service rechecks delivery eligibility with the actual IDs afterwards.
	PrepareImages func(context.Context, Delivery) ([]string, error)
	MaxMentions   int // Verified channel limit; zero means no limit supplied by the caller.
	DB            *gorm.DB
	Key           []byte
	// ArchiveKey protects business records accessible to the tenant administrator.
	// Isolated replays may omit it to avoid retaining customer transcripts.
	ArchiveKey   []byte
	ArchiveReply func(Delivery) string
	Binding      Binding
	Runtime      Runtime
	// ResolveRuntime reads the agent's current model for live publications.
	// Include its revision in the same snapshot checked before delivery.
	ResolveRuntime func(context.Context) (RuntimeBinding, error)
	// Warmup uses the model verified at startup. Live turns replace that
	// label when resolving the agent, before observing the loaded engine.
	PublicationModel   PublicationModel
	ObservePublication func(context.Context, string, *retrieval.Engine, PublicationModel)
	Knowledge          *retrieval.Engine
	Handbook           *Handbook
	// ComposeGuidance permits a scoped reply based on published excerpts.
	// It does not grant access to unpublished documents or a full handbook.
	ComposeGuidance bool
	Observe         func(Diagnostic)
	// ProductDB uses live tenant publications. Products + Knowledge provide
	// the self-contained alternative for isolated, reproducible replays.
	ProductDB            *gorm.DB
	ReadSource           func(context.Context, catalog.Module, string) ([]source.Location, error)
	ReadSourceContext    func(context.Context, catalog.Module, string) ([]source.ContextLocation, error)
	ProductSourceContext func(context.Context, string, catalog.Resource, catalog.Module, string) (string, []source.ContextLocation, error)
	ProductSource        func(context.Context, string, catalog.Resource, catalog.Module, string) (string, []source.Location, error)
	ReadIssues           func(context.Context, IssueQuery) ([]Issue, error)
	HistoricalIssues     bool
	ClientKnowledge      ClientKnowledge
	Supplements          SupplementRevisions
	ClientSource         func(context.Context, string, string) ([]clientsource.Hit, error)
	ModuleSource         func(context.Context, string, string) ([]clientsource.Hit, error)
	ClientCoverage       func(string) (clientsource.Coverage, error)
	ModuleCoverage       func(string) (clientsource.Coverage, error)
	clientReader         *clientsource.Reader
	moduleReader         *clientsource.Reader
	TrialGroup           string
	Products             []catalog.Product
	ReplyImages          []PublishedImage
	GitReplyImages       func(context.Context, string, *retrieval.Engine) []PublishedImage
	SemanticKnowledge    func(context.Context, string, *retrieval.Engine) *retrieval.Engine
	ReplyLinks           []PublishedLink
	// Snapshot identifies the complete immutable catalog, model and policy.
	// Changing it prevents reuse of queued results and previous SDK threads.
	Snapshot string
	Groups   map[string][]string
	// The pilot only accepts sanitized data. The media resolver must return
	// approved PNG/JPEG bytes, never a path supplied by a user.
	Image func(context.Context, string) ([]byte, error)
	// Optional trusted extraction of explicit product/version labels from
	// approved images. No visual similarity inference is accepted here.
	ImageText func(context.Context, []byte) (string, error)
	// ImageOCR selects text-only input for a runtime. Its untrusted hints
	// cannot establish product releases or authorize any tool action.
	ImageOCR func(context.Context, []byte) (string, error)
	Timeout  time.Duration
	Clock    func() time.Time
}

type Service struct {
	cfg           Config
	provenance    *ReplyProvenance // private execution view only, never shared between turns
	instance      string
	publicationID string
	publications  *publication.Cache
	active        sync.Map
}

func New(c Config) (*Service, error) {
	b := c.Binding
	if c.DB == nil || b.ChannelID == "" || b.TenantID == 0 || b.BotID == "" || b.AgentID == "" || b.Revision < 1 || b.Connection < 1 || len(c.Key) != 32 || c.Snapshot == "" {
		return nil, errors.New("incomplete support binding, snapshot or encryption key")
	}
	c.Key = append([]byte(nil), c.Key...)
	if len(c.ArchiveKey) != 0 && len(c.ArchiveKey) != 32 {
		return nil, ErrInput
	}
	c.ArchiveKey = append([]byte(nil), c.ArchiveKey...)
	if c.ProductDB != nil && (c.Knowledge != nil || len(c.Products) != 0) {
		return nil, ErrInput
	}
	if c.ProductDB != nil {
		if err := c.DB.AutoMigrate(&KnowledgeGap{}); err != nil {
			return nil, err
		}
	}
	if c.ComposeGuidance {
		if c.Handbook != nil {
			return nil, ErrInput
		}
		c.Snapshot += "/" + GuidanceRevision
	}
	if c.Handbook != nil {
		h := *c.Handbook
		if c.Knowledge == nil || h.Revision == "" || h.Index == nil || h.ProductID == "" || h.KBID == "" {
			return nil, ErrInput
		}
		c.Handbook = &h
		c.Snapshot += fmt.Sprintf("/manual/%x", sha256.Sum256([]byte(h.ProductID+"\x00"+h.KBID+"\x00"+h.Revision)))
	}
	if len(c.Products) > 0 {
		raw, err := json.Marshal(c.Products)
		if err != nil {
			return nil, err
		}
		c.Products = nil
		if err = json.Unmarshal(raw, &c.Products); err != nil {
			return nil, err
		}
		seen := map[string]bool{}
		for i := range c.Products {
			product := &c.Products[i]
			if err = catalog.Normalize(product); err != nil {
				return nil, err
			}
			if seen[product.ID] {
				return nil, ErrInput
			}
			seen[product.ID] = true
		}
		c.Snapshot += fmt.Sprintf("-%x", sha256.Sum256(raw))
	}
	c.Groups = maps.Clone(c.Groups)
	if len(c.ReplyLinks) > 0 {
		if !c.ComposeGuidance || !validLinks(c.ReplyLinks) {
			return nil, ErrInput
		}
		c.ReplyLinks = slices.Clone(c.ReplyLinks)
		raw, _ := json.Marshal(c.ReplyLinks)
		c.Snapshot += fmt.Sprintf("/links/%x", sha256.Sum256(raw))
	}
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
	s := &Service{cfg: c, instance: uuid.NewString(), publications: &publication.Cache{}}
	return s, nil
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
	TicketID, ArchiveInputCipher                 string
	CreatedMS                                    int64
}

func (turn) TableName() string { return "support_turns" }

type task struct {
	ID, TurnID, Kind, Target, Status             string
	AttemptNo, StartedMS                         int64
	MessageID                                    string
	BusinessDate, StaffJSON, Reason, FallbackFor string
	WithReply                                    bool
	DecisionRevision, ResolvedMS                 int64
}

func (task) TableName() string { return "support_delivery_tasks" }

type input struct {
	Message             ingress.Message
	ReplyStaffID        string   `json:",omitempty"` // Original asker, encrypted with the inbox.
	CollaborationTarget string   `json:",omitempty"`
	CollaborationUsers  []string `json:",omitempty"`
	IssueIndexID        string   `json:",omitempty"` // extracted before URL redaction, never a live lookup grant
	Codes               []string
	Webhook             string
	Expiry              int64
	archiveImages       map[int][]byte
}
type output struct {
	gapReason      string           // maintenance observation, never sent to the model or user
	Provenance     *ReplyProvenance `json:",omitempty"`
	passages       []string         // verbatim excerpts or a repeat of a delivered answer
	imageNotice    string           // host-generated attachment status, also valid on runtime failure
	proofs         map[string]fact
	handoffSummary string
	verifiedCheck  string // worker-only, independently checked originals after runtime failure
	verifiedStage  string // host validator which produced verifiedCheck
	issueReceipt   string // scoped status from this turn, never replayable guidance
	Events         []duty.Event
	Decisions      []json.RawMessage `json:"-"`
	Joint          bool
	Body           string
	Composed       bool
	Next           *conversation
	Snapshot       string
	Images         []PublishedImage
	LinkIndex      int    `json:",omitempty"`
	TicketCaseID   string `json:"-"`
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

// WarmPublications primes only the SQLite engine. Never resolve a model or
// retain a product snapshot on behalf of a future question.
func (s *Service) WarmPublications(ctx context.Context) error {
	if s.cfg.ProductDB == nil || s.cfg.ProductDB.Dialector.Name() != "sqlite" {
		return nil
	}
	bundle, err := s.loadPublications(ctx)
	if err == nil && s.cfg.GitReplyImages != nil {
		s.cfg.GitReplyImages(ctx, bundle.ID, bundle.Engine)
	}
	if err == nil && s.cfg.ObservePublication != nil {
		s.cfg.ObservePublication(ctx, bundle.ID, bundle.Engine, s.cfg.PublicationModel)
	}
	return err
}

func (s *Service) loadPublications(ctx context.Context) (publication.Snapshot, error) {
	return s.publications.Load(ctx, s.cfg.ProductDB, s.cfg.Binding.TenantID, s.cfg.TrialGroup)
}

func (s *Service) executionView(ctx context.Context) (*Service, error) {
	if s.cfg.ProductDB == nil {
		return s, nil
	}
	bundle, err := s.loadPublications(ctx)
	if err != nil {
		return nil, err
	}
	c, err := s.runtimeConfig(ctx)
	if err != nil {
		return nil, err
	}
	c.Products, c.Knowledge = bundle.Products, bundle.Engine
	if c.SemanticKnowledge != nil {
		c.Knowledge = c.SemanticKnowledge(ctx, bundle.ID, bundle.Engine)
	}
	if c.GitReplyImages != nil {
		c.ReplyImages = append(append([]PublishedImage(nil), c.ReplyImages...), c.GitReplyImages(ctx, bundle.ID, bundle.Engine)...)
	}
	c.Snapshot += "/" + bundle.ID
	return &Service{cfg: c, instance: s.instance, publicationID: bundle.ID, publications: s.publications}, nil
}

func (s *Service) runtimeConfig(ctx context.Context) (Config, error) {
	c := s.cfg
	if c.ResolveRuntime != nil {
		binding, err := c.ResolveRuntime(ctx)
		if err != nil {
			return Config{}, err
		}
		if binding.Runtime == nil || binding.Revision == "" {
			return Config{}, ErrRuntime
		}
		c.Runtime = binding.Runtime
		c.PublicationModel = PublicationModel{Name: binding.Model, DirectImages: binding.DirectImages}
		c.Snapshot += fmt.Sprintf("/%s/direct_images=%t", binding.Revision, binding.DirectImages)
		if binding.DirectImages {
			c.ImageOCR = nil
		} else if c.ImageOCR == nil {
			c.Image = nil
		}
	}
	return c, nil
}

func (s *Service) publicationCurrent(ctx context.Context) bool {
	return s.cfg.ProductDB == nil || s.publicationMatches(ctx, s.cfg.ProductDB, s.publicationID)
}

func (s *Service) publicationMatches(ctx context.Context, db *gorm.DB, id string) bool {
	bundle, err := s.publications.Load(ctx, db, s.cfg.Binding.TenantID, s.cfg.TrialGroup)
	return err == nil && id != "" && bundle.ID == id
}

func (s *Service) accepts(ctx context.Context, snapshot string) bool {
	if snapshot == "" {
		return true
	}
	view, err := s.executionView(ctx)
	return err == nil && view.cfg.Snapshot == snapshot
}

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
