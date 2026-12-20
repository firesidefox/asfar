package aftersales_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	a "github.com/Tencent/WeKnora/internal/aftersales"
	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/duty"
	"github.com/Tencent/WeKnora/internal/aftersales/ingress"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/Tencent/WeKnora/internal/models/rerank"
	"github.com/dlclark/regexp2"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// Only stimuli enter the service. Expected routes, forbidden context and
// answer checks are compared after delivery, never used to pick a product.
type demoStimulus struct {
	Text, Image, Mode, Reply string
	Group                    []string
	Suffix                   string `yaml:"userSuffix"`
}
type demoTurn struct {
	demoStimulus           `yaml:",inline"`
	Routes, Forbidden      []string
	WireText               string `yaml:"wireText"`
	RoutingOnlyPrefix      string `yaml:"routingOnlyPrefix"`
	Clarification, Version string
	PriorFault             string `yaml:"priorFault"`
	ReplyPattern           string `yaml:"replyPattern"`
	List, Cross            bool
	Split                  map[string]string
	WorkerErrors           map[string]string `yaml:"workerErrors"`
}
type demoCase struct {
	ID    string
	Turns []demoTurn
}
type demoTrace struct {
	Runtime         bool     `json:"simulated_runtime"`
	Available       []string `json:"available_products,omitempty"`
	Defaults        []string `json:"defaults,omitempty"`
	Observed        []string `json:"observed,omitempty"`
	Targets         []string `json:"probe_targets"`
	Products        []string `json:"get_product,omitempty"`
	Knowledge       []string `json:"knowledge_marker_hits,omitempty"`
	Unavailable     []string `json:"failed_knowledge_tools,omitempty"`
	Delivered       []string `json:"delivered_markers,omitempty"`
	Images          []string `json:"model_images,omitempty"`
	Previous        bool     `json:"previous_case"`
	Injected        string   `json:"injected,omitempty"`
	ExecutionFailed bool     `json:"execution_failed"`
	Registered      int      `json:"registered"`
	Mentions        int      `json:"simulated_mentions"`
	Clarification   string   `json:"product_clarification,omitempty"`
	Target          string   `json:"handoff_product,omitempty"`
	DutyMatch       bool     `json:"handoff_duty_match,omitempty"`
	Versions        []string `json:"observed_versions,omitempty"`
	body, context   string
}

// Index every product but time out query embeddings. A FAQ-only product
// then has no working route. A document can still match by keyword.
type demoQueryTimeout struct{}

func (demoQueryTimeout) BatchEmbed(_ context.Context, docs []string) ([][]float32, error) {
	out := make([][]float32, len(docs))
	for i := range docs {
		out[i] = []float32{1, 0}
	}
	return out, nil
}

func (demoQueryTimeout) Embed(context.Context, string) ([]float32, error) {
	return nil, context.DeadlineExceeded
}

func (demoQueryTimeout) Rerank(_ context.Context, _ string, docs []string) ([]rerank.RankResult, error) {
	out := make([]rerank.RankResult, len(docs))
	for i := range docs {
		out[i] = rerank.RankResult{Index: i, RelevanceScore: 1}
	}
	return out, nil
}

func demoFixture(t *testing.T, mode string, failures map[string]string) a.Config {
	var c a.Config
	if mode == "escalate" {
		// The fixture supplies a duty schedule, never the selected product.
		p := newPilot(t)
		p.roster(t, map[string][]string{"nsag": {"a"}, "aisg": {"b"}})
		p.call(t, "PUT", "/roster", map[string]any{"channel_id": "channel", "revision": p.rev,
			"shifts": []any{map[string]any{"product_id": "nsag", "date": "2026-12-17", "staff_id": "a"}, map[string]any{"product_id": "aisg", "date": "2026-12-17", "staff_id": "b"}},
			"groups": []any{map[string]any{"chat_id": "room", "name": "试点", "enabled": true, "default_products": []string{}, "staff_ids": []string{"a", "b"}}}}, 200)
		c = p.c
		c.ProductDB = nil
	} else {
		c = setup(t)
	}
	c.ComposeGuidance = true
	c.Products = []catalog.Product{
		{Code: "NSAG", Name: "下一代安全认证网关", Enabled: true},
		{Code: "AISG", Name: "应用综合安全网关", Aliases: []string{"AISG706"}, Enabled: mode != "disabled"},
		{Code: "SSL-CLIENT", Name: "网关客户端", Aliases: []string{"客户端", "OneConnect", "TBSG 客户端"}, Enabled: true},
		{Code: "SSL-6", Name: "W 系列", Aliases: []string{"SAG-W"}, Enabled: true},
		{Code: "SSL-V", Name: "V 系列", Aliases: []string{"SAG-V", "SSLV"}, Enabled: true},
		{Code: "SSL-5", Name: "5 系列", Aliases: []string{"SSL-5.2"}, Enabled: true},
		{Code: "SSL-GA", Name: "GA 网关", Aliases: []string{"TBSG 网关", "MAPS", "WSG"}, Enabled: true},
	}
	// Unique synthetic markers exercise real retrieval and detect a wrong KB.
	var products []retrieval.Product
	var timeout bool
	all := retrieval.Scope{All: true}
	for i := range c.Products {
		p := &c.Products[i]
		require.NoError(t, catalog.Normalize(p))
		if p.Enabled {
			p.Resources = []catalog.Resource{{Kind: "document", Ref: "fixture-" + p.ID, Scope: all, Purpose: "answer"}}
			marker := retrieval.Item{ID: "marker-" + p.ID, Title: "隔离测试标记", Content: "隔离测试标记 " + p.ID, Revision: "1", Approved: true, Scope: all}
			if failures[p.ID] == "unavailable-error" {
				p.Resources[0].Kind = "faq"
				marker.Kind, marker.Negatives = "faq", []string{}
				timeout = true
			}
			products = append(products, retrieval.Product{ID: p.ID, Name: p.Name, Enabled: true, Bindings: []retrieval.Binding{{
				KBID: "fixture-" + p.ID, Scope: all, Items: []retrieval.Item{marker},
			}}})
		}
	}
	var err error
	if timeout {
		c.Knowledge, err = retrieval.NewWithModels(t.Context(), products, demoQueryTimeout{}, demoQueryTimeout{})
	} else {
		c.Knowledge, err = retrieval.New(products)
	}
	require.NoError(t, err)
	c.ReadIssues = func(context.Context, a.IssueQuery) ([]a.Issue, error) { return nil, nil }
	return c
}

func (d *demoTrace) run(t *testing.T, in codex.Input, input demoStimulus, images nsagImages) (codex.Result, error) {
	d.Runtime = true
	var p struct {
		Site     catalog.Observations    `json:"observations"`
		Products []retrieval.ProductInfo `json:"available_products"`
		Defaults []string                `json:"group_default_products"`
		Previous *struct {
			Original string            `json:"original"`
			Answers  []string          `json:"answers"`
			Question *codex.AnswerItem `json:"pending_question"`
			Selected *codex.Option     `json:"selected"`
		} `json:"previous_case"`
		Last string `json:"last_delivered_reply"`
	}
	require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
	d.Defaults, d.Previous = p.Defaults, p.Previous != nil
	// UUIDs may contain literal status codes such as 502. Inspect only
	// user-facing context, never opaque references or the full product catalog.
	parts := []string{p.Last}
	if prev := p.Previous; prev != nil {
		parts = append(parts, prev.Original)
		parts = append(parts, prev.Answers...)
		if prev.Question != nil {
			parts = append(parts, prev.Question.Question)
		}
		if prev.Selected != nil {
			parts = append(parts, prev.Selected.Label)
		}
	}
	for _, site := range p.Site {
		parts = append(parts, site.ProductID, site.Version, site.Model, site.Branch, site.Build, site.ReleaseVersion)
	}
	d.context = strings.Join(parts, "\n")
	for _, p := range p.Products {
		d.Available = append(d.Available, p.ID)
	}
	for _, o := range p.Site {
		if o.Version != "" {
			d.Versions = append(d.Versions, o.Version)
		}
		if !slices.Contains(d.Observed, o.ProductID) {
			d.Observed = append(d.Observed, o.ProductID)
		}
	}
	for _, path := range in.Images {
		content, err := os.ReadFile(path)
		require.NoError(t, err)
		label := "unknown"
		for k, b := range images {
			fixture, err := png.Decode(bytes.NewReader(b))
			require.NoError(t, err)
			var buf bytes.Buffer
			require.NoError(t, png.Encode(&buf, fixture))
			if bytes.Equal(buf.Bytes(), content) {
				label = k
			}
		}
		d.Images = append(d.Images, label)
	}
	d.Targets = slices.Clone(d.Observed)
	if len(d.Targets) == 0 && len(p.Defaults) == 1 {
		d.Targets = slices.Clone(p.Defaults)
	}
	fault := map[string]error{"auth-error": codex.ErrProviderAuth, "forbidden-error": codex.ErrProviderAuth, "http-error": codex.ErrProviderRateLimit, "unavailable-error": codex.ErrProviderHTTP503, "timeout": context.DeadlineExceeded}
	if err := fault[input.Mode]; err != nil {
		d.Injected = input.Mode
		return codex.Result{}, err
	}
	var answers []codex.AnswerItem
	for _, id := range d.Targets {
		if toolResult(t, in, "get_product", map[string]any{"product_id": id}) != "error" {
			d.Products = append(d.Products, id)
		}
		raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": id, "query": "隔离测试标记"})
		if raw == "error" {
			d.Unavailable = append(d.Unavailable, id)
			continue
		}
		var hits retrieval.Result
		require.NoError(t, json.Unmarshal([]byte(raw), &hits))
		if hits.Status == "error" {
			require.Equal(t, "timeout", hits.Routes["faq"])
			d.Unavailable = append(d.Unavailable, id)
			continue
		}
		for _, hit := range hits.Evidence {
			if strings.Contains(hit.Excerpt, "隔离测试标记 "+id) {
				d.Knowledge = append(d.Knowledge, id)
				answers = append(answers, codex.AnswerItem{Kind: "guidance", Text: hit.Excerpt, EvidenceIDs: []string{hit.ID}})
			} else {
				d.Knowledge = append(d.Knowledge, "unexpected")
			}
		}
	}
	// Produce separate cited items using only results the probe actually
	// received. Do not turn a missing product into a compatibility claim.
	if len(d.Targets) > 1 && len(answers) > 0 {
		if len(d.Unavailable) > 0 {
			name := strings.ToUpper(strings.Join(d.Unavailable, "、"))
			answers = append(answers, ask("time", name+" 资料暂不可用，请补充发生时间。").AnswerItems...)
		}
		return codex.Result{ThreadID: "thread", AnswerItems: answers, Escalations: []json.RawMessage{}}, nil
	}
	if input.Mode == "escalate" && len(d.Targets) == 1 {
		d.Injected = "escalate"
		reason := "需核查异常原因"
		raw := toolResult(t, in, "escalate", map[string]any{"product_id": d.Targets[0], "summary": input.Text, "reason": reason, "pending": []string{reason}})
		var reg duty.Registration
		if raw != "error" {
			require.NoError(t, json.Unmarshal([]byte(raw), &reg))
			item := decision(reg)
			item.Details[reg.MatterRef] = duty.Detail{Summary: input.Text, Pending: []string{reason}, VerificationRefs: []string{}}
			return final(t, item), nil
		}
	}
	if input.Reply != "" {
		field := "time"
		if strings.Contains(input.Reply, "截图") {
			field = "screenshot"
		}
		return ask(field, input.Reply), nil
	}
	if len(d.Targets) == 0 {
		d.Clarification = "simulated_runtime"
		return ask("product", "请确认产品名称或型号。"), nil
	}
	return ask("time", "请提供发生时间。"), nil
}

func (d *demoTrace) replay(t *testing.T, c a.Config, s *a.Service, n int, in demoStimulus) {
	now := c.Clock()
	m := message(fmt.Sprint(n+1), "tester", in.Text+in.Suffix, now.UnixMilli())
	if in.Image != "" {
		m.Images = []ingress.Image{{Number: 1, Code: in.Image}}
	}
	receipt := receive(t, s, m)
	require.Equal(t, "queued", receipt.Status)
	ok, err := s.Process(t.Context())
	require.True(t, ok)
	d.ExecutionFailed = err != nil
	for _, v := range nsagHandoffs(t, c.DB, receipt.TurnID) {
		if v.State == "registered" {
			d.Registered++
		}
	}
	msg := deliver(t, s, "sent")
	d.Mentions = len(msg.AtUserIDs)
	if d.Mentions > 0 {
		d.Target = msg.ProductID
		who := map[string]string{"nsag": "a", "aisg": "b"}[d.Target]
		d.DutyMatch = who != "" && slices.Equal(msg.AtUserIDs, []string{who})
	}
	d.body = msg.Text
	for _, id := range d.Targets {
		if strings.Count(d.body, "隔离测试标记 "+id+"〔"+id+" · 隔离测试标记〕") == 1 {
			d.Delivered = append(d.Delivered, id)
		}
	}
	none(t, s)
}

type demoRow struct {
	Case     string   `json:"case"`
	Suite    string   `json:"suite"`
	Turn     int      `json:"turn"`
	Expected []string `json:"demo_routes"`
	demoTrace
	Mismatches []string `json:"mismatches"`
	Unverified []string `json:"unverified"`
}

func demoEqual(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

func (r *demoRow) check(t demoTurn) {
	bad := func(k string) { r.Mismatches = append(r.Mismatches, k) }
	missing := func(k string) { r.Unverified = append(r.Unverified, k) }
	if t.Mode == "disabled" || t.Mode == "unboarded" {
		for _, id := range t.Routes {
			if slices.Contains(r.Available, id) {
				bad("disabled_exposed")
			}
		}
		if len(r.Targets) > 0 || len(r.Products) > 0 || len(r.Knowledge) > 0 || r.Mentions > 0 {
			bad("unavailable_product")
		}
	} else if !demoEqual(r.Targets, t.Routes) {
		bad("selection")
	}
	if r.Injected != "" && r.Injected != "escalate" {
		missing("worker_error_mapping")
	} else if len(r.Targets) > 0 {
		if !demoEqual(r.Products, r.Targets) {
			bad("get_product")
		}
		available := slices.DeleteFunc(slices.Clone(r.Targets), func(id string) bool {
			return t.WorkerErrors[id] == "unavailable-error"
		})
		if !demoEqual(r.Knowledge, available) {
			bad("knowledge_marker")
		}
		if len(t.Split) > 0 && !demoEqual(r.Delivered, available) {
			bad("delivered_markers")
		}
		var failed []string
		for id, reason := range t.WorkerErrors {
			if reason == "unavailable-error" {
				failed = append(failed, id)
			}
		}
		if !demoEqual(r.Unavailable, failed) {
			bad("knowledge_tool_failure")
		}
	}
	if t.Group != nil && r.Runtime && !demoEqual(r.Defaults, t.Group) {
		bad("defaults")
	}
	if t.WireText != "" || t.RoutingOnlyPrefix != "" {
		missing("worker_wire_text")
	}
	if t.Cross && !r.Runtime {
		missing("cross_turn_prompt")
	}
	// Receive converts the single trusted link into a precise ticket reference.
	prior := t.PriorFault
	if id := regexp.MustCompile(`^https://dev[.]koal[.]com/issues/([0-9]+)$`).FindStringSubmatch(prior); id != nil {
		prior = "工单 #" + id[1]
	}
	if prior != "" && (!r.Previous || !regexp.MustCompile(regexp.QuoteMeta(prior)+`(?:[^0-9]|$)`).MatchString(r.context)) {
		bad("prior_fault")
	}
	if t.Version != "" && !slices.Contains(r.Versions, t.Version) {
		bad("prior_version")
	}
	for _, term := range t.Forbidden {
		if strings.Contains(strings.ToLower(r.context+" "+r.body), strings.ToLower(term)) {
			bad("cross_case")
			break
		}
	}
	if t.Clarification != "" {
		if !r.Runtime {
			r.Clarification = "host"
		} else {
			missing("model_clarification")
		}
		if !regexp.MustCompile(t.Clarification).MatchString(r.body) {
			bad("clarification")
		}
	}
	if t.List && (!strings.Contains(r.body, "NSAG") || !strings.Contains(r.body, "AISG")) {
		bad("product_list")
	}
	if t.ReplyPattern != "" {
		// The demo uses positive lookaheads, absent from Go's regexp package.
		re := regexp2.MustCompile(t.ReplyPattern, regexp2.IgnoreCase|regexp2.Singleline)
		re.MatchTimeout = 100 * time.Millisecond
		if match, err := re.MatchString(r.body); err != nil {
			bad("pattern_timeout")
		} else if !match {
			bad("reply_pattern")
		}
	}
	if t.Image != "" {
		if !slices.Equal(r.Images, []string{t.Image}) {
			bad("image_delivery")
		}
		missing("visual_reasoning")
	}
	if t.Mode == "escalate" {
		missing("model_escalation_decision")
		if r.Registered != 1 || r.Mentions != 1 || !r.DutyMatch || !slices.Equal(t.Routes, []string{r.Target}) {
			bad("handoff")
		}
	} else if r.Mentions+r.Registered > 0 {
		bad("unexpected_handoff")
	}
	if len(t.Split) > 0 {
		missing("model_independent_answers")
	}
	if len(t.WorkerErrors) > 0 {
		missing("worker_error_mapping")
	}
	if t.Mode == "image-result" {
		missing("image_reply")
	}
	if r.ExecutionFailed && (r.Injected == "" || r.Injected == "escalate") {
		bad("execution")
	}
	if strings.TrimSpace(r.body) == "" {
		bad("empty_reply")
	}
}

func TestIndependentProductDelivery(t *testing.T) {
	for _, failed := range []string{"", "aisg", "nsag"} {
		t.Run(map[string]string{"": "both", "aisg": "aisg-unavailable", "nsag": "nsag-unavailable"}[failed], func(t *testing.T) {
			const request = "请分别看看：AISG 出现配置错误。NSAG 管理页打不开。"
			cfg := demoFixture(t, "", map[string]string{failed: "unavailable-error"})
			cfg.Clock = func() time.Time { return time.UnixMilli(1000) }
			var d demoTrace
			input := demoStimulus{Text: request}
			cfg.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				return d.run(t, in, input, nil)
			})
			d.replay(t, cfg, open(t, cfg), 0, input)
			require.False(t, d.ExecutionFailed)
			require.ElementsMatch(t, []string{"aisg", "nsag"}, d.Products)
			for _, id := range d.Products {
				if id == failed {
					require.Equal(t, []string{id}, d.Unavailable)
					require.NotContains(t, d.body, "隔离测试标记 "+id)
					require.Equal(t, 1, strings.Count(d.body, strings.ToUpper(id)+" 资料暂不可用"), d.body)
					continue
				}
				require.Contains(t, d.Knowledge, id)
				require.Equal(t, 1, strings.Count(d.body, "隔离测试标记 "+id+"〔"+id+" · 隔离测试标记〕"), d.body)
			}
			require.NotContains(t, d.body, "版本或兼容性")
			require.NotContains(t, d.body, "请补充发生时间")
			if failed == "" {
				require.NotContains(t, d.body, "不可用")
			}
			require.Zero(t, d.Mentions+d.Registered)
		})
	}
}

func TestIndependentProductGitDelivery(t *testing.T) {
	for _, tc := range []struct{ name, question, suffix, wrongProduct string }{
		{"rejected", "AISG 资料暂不可用，请补充发生时间。", "", ""},
		{"clarify", "请补充 AISG 的完整错误提示。", "\n\n请补充 AISG 的完整错误提示。", ""},
		{"only-guidance", "", "", ""},
		{"wrong-product", "", "", "AISG"},
		{"wrong-alias", "", "", "AISG706"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkProductGitDelivery(t, tc.question, tc.suffix, tc.wrongProduct)
		})
	}
}

func checkProductGitDelivery(t *testing.T, question, suffix, wrongProduct string) {
	t.Helper()
	const passage = "请核对管理页面的访问时间和浏览器响应状态，确认实际请求是否到达网关。"
	const draft = "**" + passage + "**"
	cfg := demoFixture(t, "", nil)
	cfg.Clock = func() time.Time { return time.UnixMilli(1000) }
	all := retrieval.Scope{All: true}
	var err error
	cfg.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true,
		Bindings: []retrieval.Binding{{KBID: "fixture-nsag", Scope: all, Items: []retrieval.Item{{
			ID: "doc-1", DocumentID: "check", Title: "访问核对", Content: passage, Original: passage,
			GitPath: "guide.md", GitPart: 1, Approved: true, Scope: all, Revision: "1",
		}}}}}})
	require.NoError(t, err)
	var repaired bool
	cfg.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair {
			require.NotEmpty(t, wrongProduct)
			require.Nil(t, in.MCP)
			repaired = true
			r := guide("ev_1")
			r.AnswerItems[0].Text = draft
			return r, nil
		}
		require.Equal(t, "error", toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "aisg", "query": "配置错误"}))
		var hits retrieval.Result
		raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "浏览器响应状态"})
		require.NoError(t, json.Unmarshal([]byte(raw), &hits))
		require.Len(t, hits.Evidence, 1)
		require.True(t, hits.Evidence[0].Readable)
		r := guide(hits.Evidence[0].ID)
		r.AnswerItems[0].Text = draft
		if wrongProduct != "" {
			r.AnswerItems[0].Text = "**" + wrongProduct + "：" + passage + "**"
		}
		if question != "" {
			r.AnswerItems = append(r.AnswerItems, ask("error", question).AnswerItems...)
		}
		return r, nil
	})
	var d demoTrace
	d.replay(t, cfg, open(t, cfg), 0, demoStimulus{Text: "请分别看看：AISG 出现配置错误。NSAG 管理页打不开。"})
	require.False(t, d.ExecutionFailed)
	require.Equal(t, wrongProduct != "", repaired, d.body)
	require.Equal(t, draft+"〔nsag · 访问核对〕\n\nAISG 资料暂不可用，尚未核实对应问题。请稍后单独重试。"+suffix, d.body)
	require.Zero(t, d.Mentions+d.Registered)
}

func demoInputs(t *testing.T) (string, nsagImages) {
	t.Helper()
	root := os.Getenv("WEKNORA_DEMO_ROUTER_CASES")
	if root == "" {
		t.Skip("set WEKNORA_DEMO_ROUTER_CASES to the demo evals/cases directory")
	}
	// Read the two solid-color PNG fixtures, never execute JavaScript.
	runner, err := os.ReadFile(filepath.Join(root, "..", "runner.mjs"))
	require.NoError(t, err)
	encoded := regexp.MustCompile("dataBase64: '([A-Za-z0-9+/=]+)'").FindAllSubmatch(runner, -1)
	require.Len(t, encoded, 2)
	images := nsagImages{}
	for i, key := range []string{"true", "second"} {
		images[key], err = base64.StdEncoding.DecodeString(string(encoded[i][1]))
		require.NoError(t, err)
	}
	return root, images
}

// Keep the real demo's two-turn mismatch visible in the regular report.
// This extra turn verifies the V1.7 alternative with the same PNG and text.
func TestDemoRouterImageOwner(t *testing.T) {
	root, images := demoInputs(t)
	raw, err := os.ReadFile(filepath.Join(root, "multi-turn.yaml"))
	require.NoError(t, err)
	var cases []demoCase
	require.NoError(t, yaml.Unmarshal(raw, &cases))
	i := slices.IndexFunc(cases, func(c demoCase) bool { return c.ID == "continue-image" })
	require.NotEqual(t, -1, i)
	turns := cases[i].Turns
	require.Len(t, turns, 2)
	cfg := demoFixture(t, "", nil)
	now := time.UnixMilli(1000)
	var d demoTrace
	var input demoStimulus
	cfg.Clock = func() time.Time { return now }
	cfg.Image = images.read
	cfg.Runtime = runtimeFunc(func(_ context.Context, req codex.Input) (codex.Result, error) {
		require.Empty(t, req.ThreadID)
		return d.run(t, req, input, images)
	})
	s := open(t, cfg)
	for n, step := range []demoStimulus{turns[0].demoStimulus, turns[1].demoStimulus, {Text: "同一台设备"}} {
		now = now.Add(time.Second)
		d, input = demoTrace{}, step
		d.replay(t, cfg, s, n, input)
		require.False(t, d.ExecutionFailed)
		require.Zero(t, d.Mentions+d.Registered)
		if n == 1 {
			require.False(t, d.Previous)
			require.Empty(t, d.Targets)
			require.Equal(t, []string{turns[1].Image}, d.Images)
			require.Contains(t, d.body, "同一台设备")
		}
		t.Logf("supplement turn=%d images=%v previous=%v versions=%v knowledge=%v", n+1, d.Images, d.Previous, d.Versions, d.Knowledge)
	}
	require.True(t, d.Previous)
	require.Contains(t, d.context, turns[0].Text)
	require.Equal(t, []string{turns[1].Image}, d.Images)
	require.Equal(t, []string{turns[1].Version}, d.Versions)
	require.Equal(t, turns[1].Routes, d.Knowledge)
}

// TestDemoRouterReplay runs the complete external corpus. Test success covers
// harness integrity. Business mismatches and unexercised checks are reported
// separately. The synthetic runtime cannot measure live answer quality.
func TestDemoRouterReplay(t *testing.T) {
	root, images := demoInputs(t)
	var rows []demoRow
	seen := map[string]bool{}
	for _, suite := range []string{"direct", "clarification", "multi-turn", "edge-cases", "escalation", "product-groups"} {
		raw, err := os.ReadFile(filepath.Join(root, suite+".yaml"))
		require.NoError(t, err)
		var cases []demoCase
		require.NoError(t, yaml.Unmarshal(raw, &cases))
		for _, c := range cases {
			require.NotEmpty(t, c.ID)
			require.False(t, seen[c.ID])
			seen[c.ID] = true
			require.NotEmpty(t, c.Turns)
			t.Run(c.ID, func(t *testing.T) {
				cfg := demoFixture(t, c.Turns[0].Mode, c.Turns[0].WorkerErrors)
				var d demoTrace
				var in demoStimulus
				var now time.Time
				cfg.Clock = func() time.Time { return now }
				cfg.Groups = map[string][]string{"room": c.Turns[0].Group}
				cfg.Image = images.read
				cfg.Runtime = runtimeFunc(func(_ context.Context, req codex.Input) (codex.Result, error) { return d.run(t, req, in, images) })
				s := open(t, cfg)
				for n, turn := range c.Turns {
					require.True(t, demoEqual(turn.Group, c.Turns[0].Group))
					now = time.Date(2026, 12, 17, 5, 0, n, 0, time.UTC)
					in, d = turn.demoStimulus, demoTrace{}
					d.replay(t, cfg, s, n, in)
					row := demoRow{Case: c.ID, Suite: suite, Turn: n + 1, Expected: turn.Routes, demoTrace: d}
					row.check(turn)
					rows = append(rows, row)
				}
			})
		}
	}
	require.Len(t, seen, 65)
	require.Len(t, rows, 83)
	if path := os.Getenv("WEKNORA_DEMO_ROUTER_REPORT"); path != "" {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
		require.NoError(t, err)
		defer f.Close()
		enc := json.NewEncoder(f)
		for _, r := range rows {
			require.NoError(t, enc.Encode(r))
		}
	}
	counts := map[string]int{}
	unverified := 0
	for _, r := range rows {
		if len(r.Unverified) > 0 {
			unverified++
		}
		if len(r.Mismatches) > 0 {
			t.Logf("demo difference: %s/%s turn %d %v", r.Suite, r.Case, r.Turn, r.Mismatches)
		}
		for _, k := range r.Mismatches {
			counts[k]++
		}
	}
	t.Logf("isolated probes: %d cases %d turns, mismatches %v, %d turns with unverified checks. No model or group evaluation.", len(seen), len(rows), counts, unverified)
}
