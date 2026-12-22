package aftersales_test

import (
	"bytes"
	"context"
	"crypto/sha256"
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

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/duty"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/firesidefox/asfar/internal/models/rerank"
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

type demoImageReply struct {
	OriginalSHA256  string `json:"demo_sha256"`
	DeliveredSHA256 string `json:"delivered_sha256"`
	ImageCount      int    `json:"image_count"`
	SameBytes       bool   `json:"same_bytes"`
	PixelsMatch     bool   `json:"pixels_match"`
	NormalizedMatch bool   `json:"matches_reencoded_png"`
	SameRequest     bool   `json:"same_request"`
}

type demoTrace struct {
	Runtime                bool            `json:"simulated_runtime"`
	Available              []string        `json:"available_products,omitempty"`
	Listed                 []string        `json:"list_products,omitempty"`
	Defaults               []string        `json:"defaults,omitempty"`
	Observed               []string        `json:"observed,omitempty"`
	Targets                []string        `json:"probe_targets"`
	Products               []string        `json:"get_product,omitempty"`
	Knowledge              []string        `json:"knowledge_marker_hits,omitempty"`
	Unavailable            []string        `json:"failed_knowledge_tools,omitempty"`
	Delivered              []string        `json:"delivered_markers,omitempty"`
	Images                 []string        `json:"model_images,omitempty"`
	ImageInput             *demoImageInput `json:"image_input,omitempty"`
	ImageReply             *demoImageReply `json:"image_reply,omitempty"`
	Previous               bool            `json:"previous_case"`
	Injected               string          `json:"injected,omitempty"`
	ExecutionFailed        bool            `json:"execution_failed"`
	Outcome                string          `json:"execute_outcome,omitempty"`
	FailureReply           string          `json:"failure_reply,omitempty"`
	Registered             int             `json:"registered"`
	Mentions               int             `json:"simulated_mentions"`
	Clarification          string          `json:"product_clarification,omitempty"`
	Rechecked              bool            `json:"checked_after_product_reply,omitempty"`
	Target                 string          `json:"handoff_product,omitempty"`
	DutyMatch              bool            `json:"handoff_duty_match,omitempty"`
	Versions               []string        `json:"observed_versions,omitempty"`
	body, context, message string
	previousOriginal       string
	resumed                bool
	inputTurnID            string
	replyPNG               []byte
}

// The service discards metadata and re-encodes both inbound and outbound PNGs.
// Keep exact byte fidelity to the demo separate from this transport contract.
func demoCleanPNG(t *testing.T, raw []byte) []byte {
	t.Helper()
	fixture, err := png.Decode(bytes.NewReader(raw))
	require.NoError(t, err)
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, fixture))
	return buf.Bytes()
}

func demoSameRequest(m ingress.Message, turnID string, msg a.Delivery) bool {
	return turnID != "" && m.ID != "" && m.ChatID != "" &&
		msg.TurnID == turnID && msg.MessageID == m.ID && msg.ChatID == m.ChatID
}

func inspectDemoImageReply(t *testing.T, original []byte, m ingress.Message, turnID string, msg a.Delivery) *demoImageReply {
	t.Helper()
	out := &demoImageReply{
		ImageCount:  len(msg.Images),
		SameRequest: demoSameRequest(m, turnID, msg),
	}
	if len(original) == 0 || len(msg.Images) != 1 {
		return out
	}
	sent := msg.Images[0]
	out.OriginalSHA256 = fmt.Sprintf("%x", sha256.Sum256(original))
	out.DeliveredSHA256 = fmt.Sprintf("%x", sha256.Sum256(sent))
	out.SameBytes = bytes.Equal(original, sent)
	out.PixelsMatch = demoSamePixels(original, sent)
	out.NormalizedMatch = bytes.Equal(sent, demoCleanPNG(t, original))
	return out
}

// The demo supplies one attachment per image turn. Audit the model boundary
// independently of any product selection, without exporting host identifiers.
type demoImageInput struct {
	OriginalSHA256 string `json:"demo_sha256,omitempty"`
	ModelSHA256    string `json:"model_sha256,omitempty"`
	SameBytes      bool   `json:"same_bytes"`
	PixelsMatch    bool   `json:"pixels_match"`
	MessageLink    string `json:"message_link"`
}

func inspectDemoImage(original, model []byte, prompt, turnID string) *demoImageInput {
	out := &demoImageInput{MessageLink: "missing"}
	if len(original) > 0 {
		out.OriginalSHA256 = fmt.Sprintf("%x", sha256.Sum256(original))
	}
	if len(model) > 0 {
		out.ModelSHA256 = fmt.Sprintf("%x", sha256.Sum256(model))
		out.SameBytes = bytes.Equal(original, model)
		out.PixelsMatch = demoSamePixels(original, model)
	}
	var p struct {
		MessageRef string `json:"message_ref"`
		Images     []struct {
			MessageRef string `json:"message_ref"`
			ObjectRef  string `json:"object_ref"`
			Number     int    `json:"image_no"`
		} `json:"images"`
		Missing []int `json:"missing_images"`
	}
	if json.Unmarshal([]byte(prompt), &p) != nil || turnID == "" || p.MessageRef == "" || len(p.Images) == 0 {
		return out
	}
	ref := p.Images[0]
	if ref.MessageRef == "" || ref.ObjectRef == "" || ref.Number == 0 {
		return out
	}
	out.MessageLink = "mismatch"
	if p.MessageRef == turnID && ref.MessageRef == turnID && ref.Number == 1 && len(p.Images) == 1 && len(p.Missing) == 0 {
		out.MessageLink = "matched"
	}
	return out
}

func demoSamePixels(original, model []byte) bool {
	a, err := png.Decode(bytes.NewReader(original))
	if err != nil {
		return false
	}
	b, err := png.Decode(bytes.NewReader(model))
	if err != nil || a.Bounds() != b.Bounds() {
		return false
	}
	bounds := a.Bounds()
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			r, g, blue, alpha := a.At(x, y).RGBA()
			r2, g2, blue2, alpha2 := b.At(x, y).RGBA()
			if r != r2 || g != g2 || blue != blue2 || alpha != alpha2 {
				return false
			}
		}
	}
	return true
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
	require.False(t, d.Runtime, "unexpected repeat dispatch in a single probe turn")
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
		Last    string `json:"last_delivered_reply"`
		Message string `json:"message"`
	}
	require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
	d.message = p.Message
	d.resumed = in.ThreadID != ""
	d.Defaults, d.Previous = p.Defaults, p.Previous != nil
	// UUIDs may contain literal status codes such as 502. Inspect only
	// user-facing context, never opaque references or the full product catalog.
	parts := []string{p.Last}
	if prev := p.Previous; prev != nil {
		d.previousOriginal = prev.Original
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
	var modelImage []byte
	for _, path := range in.Images {
		content, err := os.ReadFile(path)
		require.NoError(t, err)
		if len(in.Images) == 1 {
			modelImage = content
		}
		label := "unknown"
		for k, b := range images {
			if bytes.Equal(demoCleanPNG(t, b), content) {
				label = k
			}
		}
		d.Images = append(d.Images, label)
	}
	if input.Image != "" {
		d.ImageInput = inspectDemoImage(images[input.Image], modelImage, in.Prompt, d.inputTurnID)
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
		var hits struct {
			retrieval.Result
			Images map[string][]string `json:"images_by_evidence"`
		}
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
				if input.Mode == "image-result" {
					require.Len(t, d.Targets, 1)
					require.Len(t, hits.Evidence, 1)
					require.Equal(t, []string{"diagram-" + id}, hits.Images[hit.ID])
					d.replyPNG = images["true"]
					return codex.Result{ThreadID: "thread", AnswerItems: answers, Images: hits.Images[hit.ID], Escalations: []json.RawMessage{}}, nil
				}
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
		if len(p.Defaults) == 0 {
			// Exercise the directory over MCP. This tests what the runtime
			// can see, not whether a real model would ask for clarification.
			raw := toolResult(t, in, "list_products", map[string]any{})
			var listed []retrieval.ProductInfo
			require.NoError(t, json.Unmarshal([]byte(raw), &listed))
			require.Equal(t, p.Products, listed)
			for _, product := range listed {
				d.Listed = append(d.Listed, product.ID)
			}
		}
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
	d.inputTurnID = receipt.TurnID
	require.Equal(t, "queued", receipt.Status)
	ok, err := s.Process(t.Context())
	require.True(t, ok)
	d.ExecutionFailed = err != nil
	matters := nsagHandoffs(t, c.DB, receipt.TurnID)
	if d.ExecutionFailed || len(d.Unavailable) > 0 {
		require.Empty(t, matters, "a failed lookup or provider must not create a handoff")
	}
	for _, v := range matters {
		if v.State == "registered" {
			d.Registered++
		}
	}
	msg := deliver(t, s, "sent")
	if in.Mode == "image-result" {
		require.NotEmpty(t, d.replyPNG)
		d.ImageReply = inspectDemoImageReply(t, d.replyPNG, m, receipt.TurnID, msg)
		require.Equal(t, 1, d.ImageReply.ImageCount, "image-result requires a reply image for this request")
		require.True(t, d.ImageReply.SameRequest)
		require.True(t, d.ImageReply.PixelsMatch)
		require.True(t, d.ImageReply.NormalizedMatch)
	} else {
		require.True(t, demoSameRequest(m, receipt.TurnID, msg))
		require.Empty(t, msg.Images, "unexpected reply image")
	}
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
	// The original suite injects Worker errors. Here four HTTP codes and
	// one timeout occur at the model boundary; one failure is at retrieval.
	wantCode := map[string]string{"auth-error": "provider_auth", "forbidden-error": "provider_auth",
		"http-error": "provider_rate_limit", "unavailable-error": "provider_unavailable", "timeout": "timeout"}[t.Mode]
	if wantCode != "" {
		reply := "provider"
		if t.Mode == "timeout" {
			reply = "retry"
		}
		if r.Injected != t.Mode || !r.ExecutionFailed || r.Outcome != wantCode || r.FailureReply != reply ||
			len(r.Listed)+len(r.Products)+len(r.Knowledge) > 0 {
			bad("worker_failure_status")
		}
		if t.Mode == "timeout" && !regexp.MustCompile("未确认|尚未确定|结果未知|无法确认|不确定|未收到").MatchString(r.body) {
			bad("timeout_unknown_result")
		}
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
		// Check the current message independently of the previous case.
		// User-provided sample markup remains user data in this runtime.
		if strings.TrimSpace(r.message) != strings.TrimSpace(t.Text+t.Suffix) {
			bad("current_message")
		}
		if t.WireText != "" && strings.TrimSpace(catalog.WithoutConfigExamples(r.message)) != t.WireText {
			bad("routing_text")
		}
		missing("worker_wire_text")
	}
	if t.Cross && !r.Runtime && !r.Rechecked {
		missing("cross_turn_prompt")
	}
	// Receive converts the single trusted link into a precise ticket reference.
	prior := t.PriorFault
	if id := regexp.MustCompile(`^https://dev[.]koal[.]com/issues/([0-9]+)$`).FindStringSubmatch(prior); id != nil {
		prior = "工单 #" + id[1]
	}
	if prior != "" && (!r.Previous || !regexp.MustCompile(regexp.QuoteMeta(prior)+`(?:[^0-9]|$)`).MatchString(r.previousOriginal)) {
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
		if r.Clarification == "host_scope" {
			if r.Runtime || !strings.Contains(r.body, "产品列表") || strings.Contains(r.body, "版本") {
				bad("clarification_directory")
			}
			var offered []string
			for _, label := range regexp.MustCompile(`([A-Z0-9-]+) · `).FindAllStringSubmatch(r.body, -1) {
				offered = append(offered, strings.ToLower(label[1]))
			}
			if !demoEqual(offered, t.Group) {
				bad("clarification_candidates")
			}
		} else if !r.Runtime {
			r.Clarification = "host"
		} else {
			missing("model_clarification")
			if len(t.Group) == 0 {
				if len(r.Listed) == 0 || !demoEqual(r.Listed, r.Available) {
					bad("clarification_directory")
				}
			} else {
				var offered []string
				for _, id := range r.Available {
					if strings.Contains(r.body, strings.ToUpper(id)+" · ") {
						offered = append(offered, id)
					}
				}
				if len(r.Listed) > 0 || !demoEqual(offered, t.Group) || strings.Contains(r.body, "版本") {
					bad("clarification_candidates")
				}
			}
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
		if image := r.ImageInput; image == nil || image.MessageLink == "missing" {
			missing("image_input_metadata")
		} else if image.MessageLink != "matched" {
			bad("image_input_message")
		}
		if r.ImageInput != nil && !r.ImageInput.PixelsMatch {
			bad("image_input_pixels")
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
		for id := range t.WorkerErrors {
			if strings.Count(r.body, strings.ToUpper(id)+" 资料暂不可用") != 1 || strings.Contains(r.body, "请补充发生时间") {
				bad("failure_reply")
			}
		}
		missing("worker_error_mapping")
	}
	if (wantCode != "" || len(t.WorkerErrors) > 0) &&
		regexp.MustCompile(`(?i)(?:^|[。！；：，\n])\s*(?:专家|Worker|请求|本轮请求|该请求).{0,8}(?:已经|已)(?:成功)?(?:受理|完成)`).MatchString(r.body) {
		bad("false_acceptance")
	}
	if t.Mode == "image-result" {
		if image := r.ImageReply; image == nil || image.ImageCount != 1 || !image.SameRequest ||
			!image.PixelsMatch || !image.NormalizedMatch || !demoEqual(r.Delivered, t.Routes) {
			bad("image_reply")
		} else if !image.SameBytes || image.DeliveredSHA256 != image.OriginalSHA256 {
			bad("image_reply_encoding")
		}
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
		{"clarify-multiline", "请补充 AISG 的完整错误提示。\n\n发生时间是什么？", "\n\n请补充 AISG 的完整错误提示。 发生时间是什么？", ""},
		{"only-guidance", "", "", ""},
		{"wrong-product", "", "", "AISG"},
		{"wrong-alias", "", "", "AISG706"},
		{"other-status", "", "", "502"},
		{"unopened", "", "", "unopened"},
		{"unsafe-question", "NSAG 的 HTTP 403 说明是后端接口拒绝。请补充发生时间。", "", ""},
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
			require.NotContains(t, in.Prompt, "转发 502")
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
		if wrongProduct == "unopened" {
			r := guide(hits.Evidence[0].ID)
			r.AnswerItems[0].Text = draft
			return r, nil
		}
		var page struct {
			Passages []struct {
				ID string `json:"evidence_id"`
			}
		}
		require.NoError(t, json.Unmarshal([]byte(toolResult(t, in, "read_document", map[string]any{
			"product_id": "nsag", "document_id": hits.Evidence[0].DocumentID, "start": 1,
		})), &page))
		require.Len(t, page.Passages, 1)
		r := guide(page.Passages[0].ID)
		r.AnswerItems[0].Text = draft
		if wrongProduct == "502" {
			r.AnswerItems[0].Text += "请核对报错 502。"
		} else if wrongProduct != "" {
			r.AnswerItems[0].Text = "**" + wrongProduct + "：" + passage + "**"
		}
		if question != "" {
			r.AnswerItems = append(r.AnswerItems, ask("error", question).AnswerItems...)
		}
		return r, nil
	})
	var d demoTrace
	text := "请分别看看：AISG 出现配置错误。NSAG 管理页打不开。"
	if wrongProduct == "502" {
		text = "请分别看看 AISG 转发 502 和 NSAG 管理页打不开。"
	}
	d.replay(t, cfg, open(t, cfg), 0, demoStimulus{Text: text})
	require.False(t, d.ExecutionFailed)
	if wrongProduct == "unopened" {
		require.False(t, repaired)
		require.NotEmpty(t, d.body)
		require.NotContains(t, d.body, "〔")
		require.NotContains(t, d.body, passage)
		return
	}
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
				now := time.Date(2026, 12, 17, 5, 0, 0, 0, time.UTC)
				cfg.Clock = func() time.Time { return now }
				cfg.Groups = map[string][]string{"room": c.Turns[0].Group}
				cfg.Image = images.read
				cfg.Observe = func(event a.Diagnostic) {
					switch event.Stage {
					case "product_scope":
						if event.Outcome == "clarify" {
							d.Clarification = "host_scope"
						}
					case "execute":
						d.Outcome = event.Outcome
					case "failure_reply":
						d.FailureReply = event.Outcome
					}
				}
				// Every product has its own image grant. As in runner.mjs,
				// the first demo PNG is the reply, independent of routing.
				if c.Turns[0].Mode == "image-result" {
					for _, p := range cfg.Products {
						if p.Enabled {
							cfg.ReplyImages = append(cfg.ReplyImages, a.PublishedImage{
								ID: "diagram-" + p.ID, ProductID: p.ID, SourceRef: "fixture-" + p.ID + "/marker-" + p.ID,
								Revision: "1", Data: images["true"], Expires: now.Add(time.Hour),
							})
						}
					}
				}
				cfg.Runtime = runtimeFunc(func(_ context.Context, req codex.Input) (codex.Result, error) { return d.run(t, req, in, images) })
				s := open(t, cfg)
				for n, turn := range c.Turns {
					require.True(t, demoEqual(turn.Group, c.Turns[0].Group))
					now = time.Date(2026, 12, 17, 5, 0, n, 0, time.UTC)
					in, d = turn.demoStimulus, demoTrace{}
					d.replay(t, cfg, s, n, in)
					row := demoRow{Case: c.ID, Suite: suite, Turn: n + 1, Expected: turn.Routes, demoTrace: d}
					// A host clarification has no model prompt. Inspect the next
					// actual prompt after answering it in the same conversation.
					// Keep this extra check outside the original turn count.
					if turn.Cross && d.Clarification == "host_scope" && n+1 == len(c.Turns) {
						now = now.Add(time.Second)
						in, d = demoStimulus{Text: "SSL-5"}, demoTrace{}
						d.replay(t, cfg, s, n+1, in)
						require.True(t, d.Runtime && d.Previous && !d.resumed && !d.ExecutionFailed)
						require.Equal(t, turn.Text, d.previousOriginal)
						require.Equal(t, []string{"ssl-5"}, d.Observed)
						require.Equal(t, d.Observed, d.Knowledge)
						require.Empty(t, d.Versions)
						require.Zero(t, d.Registered+d.Mentions)
						for _, term := range turn.Forbidden {
							require.NotContains(t, strings.ToLower(d.context+" "+d.body), strings.ToLower(term))
						}
						row.Rechecked = true
					}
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
