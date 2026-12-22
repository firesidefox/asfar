// Command aftersales-eval scores retrieval from a frozen, reviewed publication.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"

	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/aftersales/publication"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/logger"
)

type evalCase struct {
	ID              string   `json:"case_id"`
	ProductID       string   `json:"product_id"`
	Question        string   `json:"question"`
	ReferenceAnswer string   `json:"reference_answer"`
	Version         string   `json:"version"`
	VersionRole     string   `json:"version_role"`
	ExpectedDocs    []string `json:"expected_document_ids"`
	ExpectedAction  string   `json:"expected_action"`
	ReviewStatus    string   `json:"review_status"`
	History         []turn   `json:"history"`
	ImageStatus     string   `json:"image_status"`
	ImageText       string   `json:"image_text"`
}

type evidence struct {
	Title      string `json:"title"`
	Excerpt    string `json:"excerpt"`
	SourceType string `json:"source_type"`
	SourceRef  string `json:"source_ref,omitempty"`
	DocumentID string `json:"document_id,omitempty"`
}

type result struct {
	ID                   string     `json:"case_id"`
	Status               string     `json:"status"`
	Evidence             []evidence `json:"evidence"`
	FirstHitRank         *int       `json:"first_hit_rank,omitempty"`
	ExpectedAction       string     `json:"expected_action,omitempty"`
	ReviewStatus         string     `json:"review_status"`
	NeedsReview          bool       `json:"needs_review"`
	HasReference         bool       `json:"has_reference_answer"`
	BaselineStatus       string     `json:"baseline_status"`
	BaselineEvidence     []evidence `json:"baseline_evidence"`
	BaselineFirstHitRank *int       `json:"baseline_first_hit_rank,omitempty"`
	ContextUsed          bool       `json:"context_used"`
	VersionInherited     bool       `json:"version_inherited"`
}

type metrics struct {
	Hit1 float64 `json:"hit_at_1"`
	Hit3 float64 `json:"hit_at_3"`
	Hit5 float64 `json:"hit_at_5"`
	MRR  float64 `json:"mrr"`
}

type summary struct {
	SnapshotID               string   `json:"snapshot_id"`
	Group                    string   `json:"group"`
	Total                    int      `json:"total"`
	WithEvidence             int      `json:"with_evidence"`
	Empty                    int      `json:"empty"`
	EvidenceCoverage         float64  `json:"evidence_coverage"`
	PendingReview            int      `json:"pending_review"`
	Labeled                  int      `json:"labeled"`
	Metrics                  *metrics `json:"metrics,omitempty"`
	BaselineWithEvidence     int      `json:"baseline_with_evidence"`
	BaselineEvidenceCoverage float64  `json:"baseline_evidence_coverage"`
	BaselineMetrics          *metrics `json:"baseline_metrics,omitempty"`
	WithContext              int      `json:"with_context"`
	InheritedVersions        int      `json:"inherited_versions"`
	GainedEvidence           int      `json:"gained_evidence"`
	LostEvidence             int      `json:"lost_evidence"`
}

func main() {
	logger.SetOutput(os.Stderr)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, os.Args[1:], os.Stdout)
	cancel()
	if err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout io.Writer) error {
	flags := flag.NewFlagSet("aftersales-eval", flag.ContinueOnError)
	path := flags.String("db", "", "已冻结的独立 SQLite 副本")
	tenant := flags.Uint64("tenant", 0, "产品中心租户 ID")
	cases := flags.String("cases", "", "脱敏评测 JSONL")
	group := flags.String("group", "D", "检索组 A、B、C、D")
	out := flags.String("out", "", "新建的评测结果 JSONL")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *path == "" || *tenant == 0 || *cases == "" || *out == "" || len(*group) != 1 || !strings.Contains("ABCD", *group) {
		return errors.New("请指定 -db、-tenant、-cases、-out 和有效的 -group")
	}
	db, err := publication.OpenReadOnly(*path)
	if err != nil {
		return errors.New("请指定无 WAL 或恢复日志的独立 SQLite 副本")
	}
	conn, err := db.DB()
	if err != nil {
		return errors.New("产品中心数据库不可用")
	}
	defer conn.Close()
	snap, err := publication.Load(ctx, db, *tenant, *group)
	if err != nil || len(snap.Products) == 0 {
		return errors.New("无法加载该租户的售后知识快照")
	}
	in, err := os.Open(*cases)
	if err != nil {
		return errors.New("无法读取评测文件")
	}
	defer in.Close()
	file, err := os.OpenFile(*out, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return errors.New("无法创建结果文件，请提供尚不存在的路径")
	}
	s, err := evaluate(ctx, snap, in, file)
	if closeErr := file.Close(); err != nil || closeErr != nil {
		_ = os.Remove(*out)
		return errors.Join(err, closeErr)
	}
	s.SnapshotID, s.Group = snap.ID, *group
	return json.NewEncoder(stdout).Encode(s)
}

func evaluate(ctx context.Context, snap publication.Snapshot, in io.Reader, out io.Writer) (summary, error) {
	var s summary
	seen := map[string]bool{}
	scanner := bufio.NewScanner(in)
	scanner.Buffer(nil, 1<<20)
	encoder := json.NewEncoder(out)
	for line := 1; scanner.Scan(); line++ {
		if len(bytes.TrimSpace(scanner.Bytes())) == 0 {
			continue
		}
		var c evalCase
		if json.Unmarshal(scanner.Bytes(), &c) != nil || strings.TrimSpace(c.ID) == "" || seen[c.ID] ||
			c.ProductID == "" || strings.TrimSpace(c.Question) == "" || len(c.Question) > 4096 {
			return summary{}, fmt.Errorf("第 %d 行案例格式无效或编号重复", line)
		}
		seen[c.ID] = true
		for _, id := range c.ExpectedDocs {
			if strings.TrimSpace(id) == "" {
				return summary{}, fmt.Errorf("第 %d 行标注文档 ID 为空", line)
			}
		}
		// Keep the historical answer and labels out of both the query and FAQ matching.
		question := privacy.Text(c.Question)
		base := retrieval.Query{
			ProductID: c.ProductID, Query: question, OriginalQuestion: question, Purpose: "answer",
			Version: c.Version, VersionRole: c.VersionRole,
		}
		baseline, err := snap.Engine.Search(ctx, base)
		if err != nil {
			return summary{}, fmt.Errorf("第 %d 行检索失败，请检查产品与版本角色: %w", line, err)
		}
		query, err := c.contextualQuery(snap.Products, base)
		if err != nil {
			return summary{}, fmt.Errorf("第 %d 行上下文格式无效", line)
		}
		if c.ReviewStatus == "" {
			c.ReviewStatus = "pending"
		}
		row := result{
			ID: c.ID, BaselineStatus: baseline.Status, BaselineEvidence: approved(baseline), ExpectedAction: c.ExpectedAction,
			ReviewStatus: c.ReviewStatus, NeedsReview: c.ReviewStatus != "approved" && c.ReviewStatus != "reviewed",
			HasReference: strings.TrimSpace(c.ReferenceAnswer) != "",
			ContextUsed:  query.Query != base.Query, VersionInherited: query.Version != base.Version,
		}
		row.Status, row.Evidence = row.BaselineStatus, row.BaselineEvidence
		if row.ContextUsed {
			got, err := snap.Engine.Search(ctx, query)
			if err != nil {
				return summary{}, fmt.Errorf("第 %d 行上下文检索失败: %w", line, err)
			}
			row.Status, row.Evidence = got.Status, approved(got)
			s.WithContext++
		}
		if row.VersionInherited {
			s.InheritedVersions++
		}
		if len(row.BaselineEvidence) > 0 {
			s.BaselineWithEvidence++
			if len(row.Evidence) == 0 {
				s.LostEvidence++
			}
		} else if len(row.Evidence) > 0 {
			s.GainedEvidence++
		}
		s.Total++
		if len(row.Evidence) > 0 {
			s.WithEvidence++
		}
		if row.NeedsReview {
			s.PendingReview++
		}
		if len(c.ExpectedDocs) > 0 {
			s.Labeled++
			if s.Metrics == nil {
				s.Metrics, s.BaselineMetrics = &metrics{}, &metrics{}
			}
			match := func(e evidence) bool { return slices.Contains(c.ExpectedDocs, e.DocumentID) }
			rank, baselineRank := slices.IndexFunc(row.Evidence, match)+1, slices.IndexFunc(row.BaselineEvidence, match)+1
			row.FirstHitRank, row.BaselineFirstHitRank = &rank, &baselineRank
			s.Metrics.recordRank(rank)
			s.BaselineMetrics.recordRank(baselineRank)
		}
		if err := encoder.Encode(row); err != nil {
			return summary{}, errors.New("无法写入评测结果")
		}
	}
	if err := scanner.Err(); err != nil {
		return summary{}, errors.New("读取评测案例失败，请检查文件及单行长度")
	}
	if s.Total == 0 {
		return summary{}, errors.New("评测文件没有案例")
	}
	s.Empty = s.Total - s.WithEvidence
	s.EvidenceCoverage = float64(s.WithEvidence) / float64(s.Total)
	s.BaselineEvidenceCoverage = float64(s.BaselineWithEvidence) / float64(s.Total)
	for _, m := range []*metrics{s.Metrics, s.BaselineMetrics} {
		if m == nil {
			continue
		}
		n := float64(s.Labeled)
		m.Hit1, m.Hit3, m.Hit5, m.MRR = m.Hit1/n, m.Hit3/n, m.Hit5/n, m.MRR/n
	}
	return s, nil
}

func approved(got retrieval.Result) []evidence {
	rows := []evidence{}
	for _, e := range got.Evidence {
		if e.ReviewStatus == "approved" && e.Excerpt != "" {
			rows = append(rows, evidence{e.Title, e.Excerpt, e.SourceType, e.SourceRef, e.DocumentID})
		}
	}
	return rows
}

func (m *metrics) recordRank(rank int) {
	if rank == 0 {
		return
	}
	if rank <= 1 {
		m.Hit1++
	}
	if rank <= 3 {
		m.Hit3++
	}
	if rank <= 5 {
		m.Hit5++
	}
	m.MRR += 1 / float64(rank)
}
