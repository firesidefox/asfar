package aftersales

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/aftersales/publication"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// KnowledgeGap is a maintenance candidate. It is never a published answer.
type KnowledgeGap struct {
	ID                                                  string `gorm:"primaryKey" json:"id"`
	TenantID                                            uint64 `gorm:"index" json:"tenant_id"`
	ProductID, Version, ChannelID                       string
	Question, Reason, CheckedSources, RequiredEvidence  string
	Publication, LastTurnID, Status                     string
	Occurrences                                         int
	ResolutionRef, ResolutionPublication, EvaluationRef string
	CreatedAt, UpdatedAt                                time.Time
}

func (KnowledgeGap) TableName() string { return "support_knowledge_gaps" }

func recordKnowledgeGap(db *gorm.DB, row KnowledgeGap) error {
	row.Question = strings.Join(strings.Fields(privacy.ProblemText(row.Question)), " ")
	if runes := []rune(row.Question); len(runes) > 1500 {
		row.Question = string(runes[:1500])
	}
	if row.Question == "" || row.ProductID == "" || row.LastTurnID == "" || row.Publication == "" {
		return nil
	}
	row.ID = fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d\x00%s\x00%s\x00%s\x00%s", row.TenantID, row.ProductID, row.Version, row.Question, row.Reason))))
	row.Status, row.Occurrences = "open", 1
	return db.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "id"}}, DoUpdates: clause.Assignments(map[string]any{
		"occurrences": gorm.Expr("support_knowledge_gaps.occurrences + 1"), "last_turn_id": row.LastTurnID,
		"checked_sources": row.CheckedSources, "publication": row.Publication, "status": "open", "updated_at": time.Now(),
		"resolution_ref": "", "resolution_publication": "", "evaluation_ref": "",
	}), Where: clause.Where{Exprs: []clause.Expression{clause.Neq{Column: "last_turn_id", Value: row.LastTurnID}}}}).Create(&row).Error
}

func (s *Service) recordGap(tx *gorm.DB, t turn, out output, view *Service, checked map[string]string) error {
	if s.cfg.ProductDB == nil || view == nil || out.gapReason == "" || out.Next == nil || out.Next.Original == "" {
		return nil
	}
	var product, version string
	for _, o := range out.Next.Site {
		if o.Role != "current" || o.ProductID == "" {
			continue
		}
		if product != "" && (product != o.ProductID || version != o.Version) {
			return nil
		}
		product, version = o.ProductID, o.Version
	}
	if product == "" {
		return nil
	}
	for _, stage := range []string{"history_search", "history_read", "source_verify", "retrieval"} {
		// Optional history may fail while the requested product knowledge is
		// independently unverified. Keep the candidate's reason and the trace.
		if out.gapReason == "knowledge_gap" && strings.HasPrefix(stage, "history_") &&
			!strings.Contains(out.Next.Original, "工单") && !strings.Contains(out.Next.Original, "历史") {
			continue
		}
		switch checked[stage] {
		case "unavailable", "login_required", "error":
			out.gapReason = "source_unavailable"
		}
	}
	// An untrusted model reply cannot create a source or mark a gap resolved.
	need := map[string]string{"knowledge_gap": "核实适用版本下原问题所需的事实、操作和验证依据；经审核发布后重跑原问题。", "source_unavailable": "恢复对应来源查证权限或服务，重新查证并重跑原问题。", "answer_quality": "核对已发布原文是否可召回、原文读取和答案校验是否正确，重跑原问题。"}[out.gapReason]
	if need == "" {
		return nil
	}
	raw, _ := json.Marshal(checked)
	return recordKnowledgeGap(tx, KnowledgeGap{TenantID: t.TenantID, ChannelID: t.ChannelID, ProductID: product, Version: version,
		Question: out.Next.Original, Reason: out.gapReason, CheckedSources: string(raw), RequiredEvidence: need, Publication: view.publicationID, LastTurnID: t.ID})
}

// ResolveKnowledgeGap closes a reviewed candidate only with a currently
// readable original and an explicit independent evaluation reference.
func ResolveKnowledgeGap(ctx context.Context, db *gorm.DB, tenant uint64, id, path, evaluation string) error {
	if id == "" || path == "" || strings.TrimSpace(evaluation) == "" {
		return errors.New("需要缺口 ID、已发布原文路径和通过的评测编号")
	}
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row KnowledgeGap
		if err := tx.Where("id=? AND tenant_id=? AND status='open'", id, tenant).Take(&row).Error; err != nil {
			return err
		}
		snap, err := publication.Load(ctx, tx, tenant, "D")
		if err != nil {
			return err
		}
		q := retrieval.Query{ProductID: row.ProductID, Version: row.Version, VersionRole: "current", Purpose: "answer"}
		page, err := snap.Engine.ReadGitDocumentByPath(ctx, q, path, 1)
		if err != nil || len(page.Passages) == 0 {
			return errors.New("对应版本未找到已发布原文")
		}
		return tx.Model(&row).Updates(map[string]any{"status": "resolved", "resolution_ref": path, "resolution_publication": snap.ID, "evaluation_ref": evaluation}).Error
	})
}
