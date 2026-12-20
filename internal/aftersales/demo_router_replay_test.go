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

func demoFixture(t *testing.T, mode string) a.Config {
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
	all := retrieval.Scope{All: true}
	for i := range c.Products {
		p := &c.Products[i]
		require.NoError(t, catalog.Normalize(p))
		if p.Enabled {
			p.Resources = []catalog.Resource{{Kind: "document", Ref: "fixture-" + p.ID, Scope: all, Purpose: "answer"}}
			products = append(products, retrieval.Product{ID: p.ID, Name: p.Name, Enabled: true, Bindings: []retrieval.Binding{{
				KBID: "fixture-" + p.ID, Scope: all, Items: []retrieval.Item{{ID: "marker-" + p.ID, Title: "隔离测试标记", Content: "隔离测试标记 " + p.ID, Revision: "1", Approved: true, Scope: all}},
			}}})
		}
	}
	var err error
	c.Knowledge, err = retrieval.New(products)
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
	for _, id := range d.Targets {
		if toolResult(t, in, "get_product", map[string]any{"product_id": id}) != "error" {
			d.Products = append(d.Products, id)
		}
		raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": id, "query": "隔离测试标记"})
		if raw == "error" {
			continue
		}
		var hits retrieval.Result
		require.NoError(t, json.Unmarshal([]byte(raw), &hits))
		for _, hit := range hits.Evidence {
			if strings.Contains(hit.Excerpt, "隔离测试标记 "+id) {
				d.Knowledge = append(d.Knowledge, id)
			} else {
				d.Knowledge = append(d.Knowledge, "unexpected")
			}
		}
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
		if !demoEqual(r.Knowledge, r.Targets) {
			bad("knowledge_marker")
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
	if t.ReplyPattern != "" && len(t.WorkerErrors) == 0 {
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
		missing("independent_answers")
	}
	if len(t.WorkerErrors) > 0 {
		missing("partial_failure")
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

// TestDemoRouterReplay runs the complete external corpus. Test success covers
// harness integrity. Business mismatches and unexercised checks are reported
// separately. The synthetic runtime cannot measure live answer quality.
func TestDemoRouterReplay(t *testing.T) {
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
				cfg := demoFixture(t, c.Turns[0].Mode)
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
