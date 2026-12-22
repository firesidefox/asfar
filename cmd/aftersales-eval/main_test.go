package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/center"
	"github.com/firesidefox/asfar/internal/aftersales/publication"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/database"
	"github.com/firesidefox/asfar/internal/types"
)

func snapshot(t *testing.T, path string) {
	t.Helper()
	require.NoError(t, database.RunMigrationsWithOptions("sqlite3://unused", database.MigrationOptions{SQLiteDBPath: path}))
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	defer conn.Close()
	const tenant = uint64(10001)
	ctx := context.WithValue(t.Context(), types.TenantIDContextKey, tenant)
	ctx = context.WithValue(ctx, types.UserIDContextKey, "fixture")
	require.NoError(t, db.Create(&types.KnowledgeBase{ID: "kb", TenantID: tenant, Name: "手册", Type: "document"}).Error)
	resource := catalog.Resource{Kind: "document", Ref: "kb", Purpose: "answer", Scope: catalog.Scope{All: true}}
	p := catalog.Product{Code: "NSAG", Name: "网关", Enabled: true, Resources: []catalog.Resource{resource}}
	require.NoError(t, center.Create(ctx, db, &p))
	for _, id := range []string{"published", "draft"} {
		doc := &types.Knowledge{ID: id, TenantID: tenant, KnowledgeBaseID: "kb", FileName: id + "手册", ParseStatus: "completed", EnableStatus: "enabled"}
		require.NoError(t, db.Create(doc).Error)
		chunk := &types.Chunk{ID: "chunk-" + id, TenantID: tenant, KnowledgeBaseID: "kb", KnowledgeID: id,
			Content: "在维护页面导出诊断日志。", ChunkType: "text", IndexStatus: "ready"}
		require.NoError(t, db.Create(chunk).Error)
		if id == "published" {
			require.NoError(t, publication.PublishReviewedDocuments(ctx, db, "nsag", resource, []string{id}))
		}
	}
}

func TestOfflineEvaluation(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "tmp-20261217-eval.sqlite")
	cases := filepath.Join(dir, "tmp-20261217-cases.jsonl")
	output := filepath.Join(dir, "tmp-20261217-results.jsonl")
	snapshot(t, db)
	before, err := os.ReadFile(db)
	require.NoError(t, err)
	const input = `{"case_id":"a","product_id":"nsag","question":"导出诊断日志","reference_answer":"历史答案不可外传","expected_document_ids":["published"],"review_status":"reviewed"}
{"case_id":"b","product_id":"nsag","question":"xyz123","reference_answer":"在维护页面导出诊断日志。","expected_document_ids":["published"],"expected_action":"clarify"}
{"case_id":"c","product_id":"nsag","question":"导出诊断日志","reference_answer":"其他回复","future_field":true}`
	require.NoError(t, os.WriteFile(cases, []byte(input), 0600))
	args := []string{"-db", db, "-tenant", "10001", "-cases", cases, "-out", output, "-group", "D"}
	var stdout bytes.Buffer
	require.NoError(t, run(t.Context(), args, &stdout))
	var got summary
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &got))
	require.NotEmpty(t, got.SnapshotID)
	require.Equal(t, 3, got.Total)
	require.Equal(t, 2, got.WithEvidence)
	require.Equal(t, 1, got.Empty)
	require.Equal(t, 2.0/3, got.EvidenceCoverage)
	require.Equal(t, 2, got.Labeled)
	require.Equal(t, 2, got.PendingReview)
	require.Equal(t, &metrics{Hit1: .5, Hit3: .5, Hit5: .5, MRR: .5}, got.Metrics)
	data, err := os.ReadFile(output)
	require.NoError(t, err)
	require.NotContains(t, string(data), "历史答案")
	require.NotContains(t, string(data), "xyz123")
	require.NotContains(t, string(data), "draft")
	lines := bytes.Split(bytes.TrimSpace(data), []byte("\n"))
	require.Len(t, lines, 3)
	require.Contains(t, string(lines[0]), `"document_id":"published"`)
	require.Contains(t, string(lines[0]), `"first_hit_rank":1`)
	require.Contains(t, string(lines[1]), `"status":"empty"`)
	require.Contains(t, string(lines[1]), `"first_hit_rank":0`)
	require.NotContains(t, string(lines[2]), "first_hit_rank")
	info, err := os.Stat(output)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0600), info.Mode().Perm())
	stdout.Reset()
	require.Error(t, run(t.Context(), args, &stdout), "existing output must not be replaced")
	unchanged, err := os.ReadFile(output)
	require.NoError(t, err)
	require.Equal(t, data, unchanged)
	after, err := os.ReadFile(db)
	require.NoError(t, err)
	require.True(t, bytes.Equal(before, after))

	output2 := filepath.Join(dir, "tmp-20261217-invalid.jsonl")
	args[7] = output2
	require.NoError(t, os.WriteFile(cases, []byte(input+"\n"+input), 0600))
	require.Error(t, run(t.Context(), args, &stdout))
	require.NoFileExists(t, output2)
	require.Empty(t, stdout.String())
	require.NoError(t, os.WriteFile(db+"-wal", []byte("pending"), 0600))
	require.Error(t, run(t.Context(), args, &stdout))
	require.NoFileExists(t, output2)
}

func TestOfflineFAQAndUnlabeledCases(t *testing.T) {
	scope := retrieval.Scope{Include: []string{"7.0.21.1"}}
	engine, err := retrieval.New([]retrieval.Product{{ID: "nsag", Name: "网关", Enabled: true, Bindings: []retrieval.Binding{
		{KBID: "kb", Scope: scope, Items: []retrieval.Item{{ID: "f1", Kind: "faq", Title: "如何查看授权", Content: "查看授权菜单",
			Negatives: []string{}, Scope: scope, Revision: "r1", Approved: true}}},
	}}})
	require.NoError(t, err)
	var output bytes.Buffer
	input := `{"case_id":"1","product_id":"nsag","question":"如何查看授权","version":"7.0.21.1","version_role":"target"}
{"case_id":"2","product_id":"nsag","question":"如何查看授权"}`
	s, err := evaluate(t.Context(), publication.Snapshot{Engine: engine}, strings.NewReader(input), &output)
	require.NoError(t, err)
	require.Equal(t, 1, s.WithEvidence)
	require.Contains(t, output.String(), "查看授权菜单")
	data, err := json.Marshal(s)
	require.NoError(t, err)
	require.NotContains(t, string(data), "metrics")
}

func TestRankThresholds(t *testing.T) {
	var m metrics
	for _, rank := range []int{0, 1, 3, 5, 6} {
		m.recordRank(rank)
	}
	require.Equal(t, 1.0, m.Hit1)
	require.Equal(t, 2.0, m.Hit3)
	require.Equal(t, 3.0, m.Hit5)
	require.InDelta(t, 1+1.0/3+1.0/5+1.0/6, m.MRR, 1e-12)
}

func TestContextComparisonExcludesAnswersAndUnavailableImages(t *testing.T) {
	scope := retrieval.Scope{All: true}
	limited := retrieval.Scope{Include: []string{"7.0.21.1"}}
	engine, err := retrieval.New([]retrieval.Product{{ID: "nsag", Name: "网关", Enabled: true, Bindings: []retrieval.Binding{
		{KBID: "kb", Scope: scope, Items: []retrieval.Item{
			{ID: "d1", Title: "维护", Content: "NSAG 7.0.21.1 导出诊断日志", Scope: limited, Revision: "r1", Approved: true},
			{ID: "d2", Title: "授权", Content: "查看授权菜单", Scope: scope, Revision: "r1", Approved: true},
		}},
	}}})
	require.NoError(t, err)
	snap := publication.Snapshot{Engine: engine, Products: []catalog.Product{{ID: "nsag", Name: "网关", Enabled: true}}}
	input := `{"case_id":"a","product_id":"nsag","question":"怎么办","history":[{"role":"user","text":"NSAG 7.0.21.1 导出诊断日志"},{"role":"assistant","text":"隐藏答复 NSAG 7.0.21.2"}],"expected_document_ids":["d1"]}
{"case_id":"b","product_id":"nsag","question":"怎么办","image_status":"ocr","image_text":"截图标识 查看授权菜单","expected_document_ids":["d2"]}
{"case_id":"c","product_id":"nsag","question":"怎么办","reference_answer":"查看授权菜单","history":[{"role":"assistant","text":"查看授权菜单"}],"image_status":"unavailable","image_text":"查看授权菜单"}
{"case_id":"d","product_id":"nsag","question":"查看授权菜单","image_status":"unavailable"}`
	var out bytes.Buffer
	s, err := evaluate(t.Context(), snap, strings.NewReader(input), &out)
	require.NoError(t, err)
	require.Equal(t, 2, s.WithContext)
	require.Equal(t, 1, s.InheritedVersions)
	require.Equal(t, 1, s.BaselineWithEvidence)
	require.Equal(t, 3, s.WithEvidence)
	require.Equal(t, 2, s.GainedEvidence)
	require.Equal(t, 1.0, s.Metrics.Hit1)
	require.Zero(t, s.BaselineMetrics.Hit1)
	for _, secret := range []string{"怎么办", "隐藏答复", "截图标识", "unavailable", "image_status"} {
		require.NotContains(t, out.String(), secret)
	}
	for i, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var row result
		require.NoError(t, json.Unmarshal([]byte(line), &row))
		require.NotNil(t, row.BaselineEvidence)
		if i >= 2 {
			require.False(t, row.ContextUsed)
			require.Equal(t, row.BaselineEvidence, row.Evidence)
		}
	}
}

func TestContextOnlyInheritsUnambiguousUserVersion(t *testing.T) {
	products := []catalog.Product{{ID: "nsag", Name: "网关", Enabled: true}, {ID: "aisg", Name: "其他", Enabled: true}}
	for _, tc := range []struct {
		history                        []string
		question, explicit, role, want string
	}{
		{[]string{"网关 当前 7.0.21.1"}, "怎么办", "", "", "7.0.21.1"},
		{[]string{"NSAG 7.0.21.1", "NSAG 现场版本改为 7.0.21.2"}, "怎么办", "", "", "7.0.21.2"},
		{[]string{"NSAG 7.0.21.1", "NSAG 7.0.21.2"}, "怎么办", "", "", ""},
		{[]string{"NSAG 主机 7.0.21.1 备机 7.0.21.2"}, "怎么办", "", "", ""},
		{[]string{"NSAG 主机 7.0.21.1"}, "NSAG 备机 7.0.21.2 怎么办", "", "", ""},
		{[]string{"NSAG 7.0.21.1"}, "怎么办", "7.0.21.3", "", "7.0.21.3"},
		{[]string{"NSAG 7.0.21.1"}, "怎么办", "", "target", ""},
		{[]string{"NSAG 目标 7.0.21.1"}, "怎么办", "", "", ""},
		{[]string{"NSAG 升级前 7.0.21.1"}, "怎么办", "", "", ""},
		{[]string{"NSAG 7.x"}, "怎么办", "", "", ""},
		{[]string{"AISG 7.0.21.1"}, "怎么办", "", "", ""},
	} {
		c := evalCase{ImageStatus: "ocr", ImageText: "NSAG 7.0.21.8", ReferenceAnswer: "NSAG 7.0.21.7"}
		for _, text := range tc.history {
			c.History = append(c.History, turn{"user", text}, turn{"assistant", "NSAG 7.0.21.9"})
		}
		q, err := c.contextualQuery(products, retrieval.Query{
			ProductID: "nsag", Query: tc.question, OriginalQuestion: tc.question, Version: tc.explicit, VersionRole: tc.role,
		})
		require.NoError(t, err)
		require.Equal(t, tc.want, q.Version, "history: %v", tc.history)
		require.Equal(t, tc.question, q.OriginalQuestion)
		require.NotContains(t, q.Query, "7.0.21.9")
		require.NotContains(t, q.Query, "7.0.21.7")
	}
}
