package aftersales_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestContinuationAfterDeploymentQuestion(t *testing.T) {
	const original = "两台 NSAG 7.0.29.2 还没接线，首次组建热备，进场前应预留哪些接口？"
	const question = "请确认哪台设备目前承载业务？"
	const active = "主机在跑业务，备机还没接线。"
	const title = "哪台设备承载业务？"
	const passage = "组建前请备份配置并保留诊断日志。"
	c := setup(t)
	c.Products, c.ComposeGuidance = pair(t), true
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "manual", Scope: catalog.Scope{All: true}}}
	all := retrieval.Scope{All: true}
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "网关", Enabled: true,
		Bindings: []retrieval.Binding{{KBID: "manual", Scope: all, Items: []retrieval.Item{{
			ID: "chunk", DocumentID: "wiring", GitPath: "wiring.md", Title: title,
			Content: passage, Original: passage, Scope: all, Approved: true, Revision: "1",
		}}}}}})
	require.NoError(t, err)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	var mode, askText, prompt string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.False(t, in.Repair)
		var p struct{ Message string }
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		if p.Message != original {
			if p.Message == "换个问题，管理台打不开。" {
				return codex.Result{}, codex.ErrTurn
			}
			prompt = in.Prompt
			return ask("fault_time", "发生时间？"), nil
		}
		if mode == "clarify" {
			return ask("affected_object", askText), nil
		}
		r := guide(lookup(t, in).ID)
		r.AnswerItems[0].Text = "**" + passage + "** " + askText
		return r, nil
	})
	s := open(t, c)
	for _, tc := range []struct {
		name, reply, answer, receipt string
		at                           int64
		keep                         bool
	}{
		{"active", question, active, "sent", 1100, true},
		{"load-on-node", question, "业务在主机上。", "sent", 1100, true},
		{"running", question, "备机在跑，主机还没上线。", "sent", 1100, true},
		{"running-conflict", question, "主机在跑，主机还没上线。", "sent", 1100, false},
		{"running-change", question, "主机在跑，备机还没上线，先切换主备。", "sent", 1100, false},
		{"running-planned", "组建后计划由哪台设备承载业务？", "主机在跑，备机还没上线。", "sent", 1100, false},
		{"running-multiple", "哪台设备承载业务？哪台还没接线？", "主机在跑，备机还没上线。", "sent", 1100, false},
		{"load-basis", question, "以备机的为准。", "sent", 1100, false},
		{"load-not-asked", "请核对地址。", "业务在主机上。", "sent", 1100, false},
		{"load-unknown", question, "业务在主机上。", "unknown", 1100, false},
		{"load-late", question, "业务在主机上。", "sent", 602000, false},
		{"node", question, "主机。", "sent", 1100, true},
		{"node-clarify", question, "备节点", "sent", 1100, true},
		{"node-interrupted", question, "主机。", "sent", 1100, false},
		{"node-not-asked", "请核对地址。", "主机。", "sent", 1100, false},
		{"node-title-only", "", "主机。", "sent", 1100, false},
		{"node-basis-only", question, "以主机配置为准。", "sent", 1100, false},
		{"node-unknown", question, "主机。", "unknown", 1100, false},
		{"node-late", question, "主机。", "sent", 602000, false},
		{"node-topic", question, "主机。另一个问题。", "sent", 1100, false},
		{"node-ambiguous", "哪台设备承载业务？最终以哪台设备配置为准？", "主机。", "sent", 1100, false},
		{"node-multiple", "哪台设备承载业务？哪台还没接线？", "主机。", "sent", 1100, false},
		{"node-planned", "组建后计划由哪台设备承载业务？", "主机。", "sent", 1100, false},
		{"node-combined", "组建时以哪台设备的配置为准，目前哪台设备在承载业务？", "主机。", "sent", 1100, false},
		{"node-reversed", "目前哪台设备在承载业务，组建时以哪台设备的配置为准？", "主机。", "sent", 1100, false},
		{"node-offline", "哪台设备没有承载业务？", "主机。", "sent", 1100, false},
		{"node-not-which", "主机目前是否承载业务？", "备机。", "sent", 1100, false},
		{"offline", question, "两台都未上线。", "sent", 1100, true},
		{"not-asked", "请核对地址。", "两台都未上线。", "sent", 1100, false},
		{"new", "两台设备是否已经承载业务？", "两台都是新设备，暂未承载业务。", "sent", 1100, true},
		{"clarify", question, active, "sent", 1100, true},
		{"unasked", "一台承载业务，另一台待命。需要几条链路？", active, "sent", 1100, false},
		{"title-only", "", active, "sent", 1100, false},
		{"expired", question, active, "sent", 602000, false},
		{"unknown", question, active, "unknown", 1100, false},
		{"topic", question, "主机在跑业务，另一个问题是证书。", "sent", 1100, false},
		{"unrelated", question, "备机到后端不通，怎么查？", "sent", 1100, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mode, askText, prompt = tc.name, tc.reply, ""
			if mode == "node-clarify" || mode == "node-interrupted" {
				mode = "clarify"
			}
			receive(t, s, message("q"+tc.name, tc.name, original, 900))
			process(t, s)
			d := deliver(t, s, tc.receipt)
			require.Equal(t, mode != "clarify", d.Composed)
			if tc.name == "title-only" {
				require.Contains(t, d.Text, "〔nsag · "+title+"〕")
			}
			if tc.name == "node-interrupted" {
				receive(t, s, message("gap", tc.name, "换个问题，管理台打不开。", 1000))
				processed, err := s.Process(t.Context())
				require.True(t, processed)
				require.ErrorIs(t, err, codex.ErrTurn)
				require.Contains(t, deliver(t, s, "sent").Text, "稍后重试")
			}
			receive(t, s, message("a"+tc.name, tc.name, tc.answer, tc.at))
			process(t, s)
			response := deliver(t, s, "sent")
			if tc.name == "node" || tc.name == "active" || tc.name == "load-on-node" || tc.name == "running" {
				require.Empty(t, prompt)
				require.Contains(t, response.Text, "以哪台设备的配置为准")
				return
			}
			require.NotEmpty(t, prompt)
			if tc.keep {
				require.Contains(t, prompt, original)
				require.Contains(t, prompt, `"observed_version":"7.0.29.2"`)
				require.Contains(t, prompt, tc.reply)
			} else {
				require.NotContains(t, prompt, `"previous_case"`)
			}
		})
	}
}

func TestDeploymentFollowupRepeatingTheSameRelease(t *testing.T) {
	t.Run("version", func(t *testing.T) { checkDeploymentFollowup(t, nil, "version") })
	t.Run("exact", func(t *testing.T) {
		checkDeploymentFollowup(t, []catalog.Version{{
			ID: "release", Version: "7.0.29.2", Series: "7.x", Status: "active", EvidenceRef: catalog.NSAGIndexRef("7.0.29.2"),
		}}, "exact")
	})
}

func checkDeploymentFollowup(t *testing.T, versions []catalog.Version, granularity string) {
	t.Helper()
	const original = "两台NSAG都是7.0.29.2，准备第一次做双机热备，现在还没开始配置，组建时要怎么连线、怎么安排步骤？"
	const planning = "两台 NSAG 7.0.29.2 还没接线，目标是首次组热备。进场前要留哪些接口和地址？怎样避免组建时影响原有业务？"
	const delivered = "目前哪台设备在承载业务？"
	c := setup(t)
	c.Products, c.ComposeGuidance = pair(t), true
	c.Products[0].Versions = versions
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "manual", Scope: catalog.Scope{All: true}}}
	c.Knowledge = diagnosticDocument(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	var prior, last, current string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.Empty(t, in.ThreadID)
		var p struct {
			Message  string
			Site     catalog.Observations      `json:"observations"`
			Previous struct{ Original string } `json:"previous_case"`
			Last     string                    `json:"last_delivered_reply"`
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		if p.Message == original {
			require.Len(t, p.Site, 1)
			require.Equal(t, granularity, p.Site[0].VersionGranularity)
			r := guide(lookup(t, in).ID)
			r.AnswerItems[0].Text = "**核对诊断日志。** " + delivered
			return r, nil
		}
		prior, last, current = p.Previous.Original, p.Last, p.Message
		return ask("purpose", "请说明用途。"), nil
	})
	s := open(t, c)
	for _, tc := range []struct {
		name, text   string
		quoted, keep bool
	}{
		{"standalone", planning, false, false},
		{"quoted", planning, true, true},
		{"explicit", "接着问刚才的热备，" + planning, false, true},
		{"quoted-version-label", strings.Replace(planning, "NSAG ", "NSAG 当前版本是 ", 1), true, true},
		{"different-version", strings.Replace(planning, "7.0.29.2", "7.0.29.1", 1), true, false},
		{"extra-version", planning + "另一台是 7.0.29.1。", true, false},
		{"different-node", strings.Replace(planning, "两台 NSAG", "NSAG 备机", 1), true, false},
		{"target", strings.Replace(planning, "NSAG ", "NSAG 目标版本 ", 1), true, false},
		{"previous", strings.Replace(planning, "NSAG ", "NSAG 升级前 ", 1), true, false},
		{"patch", strings.Replace(planning, "7.0.29.2", "7.0.29.2 patch005", 1), true, false},
		{"patch-suffix", strings.Replace(planning, "7.0.29.2", "7.0.29.2-patch005", 1), true, false},
		{"short-patch", "NSAG 7.0.29.2-patch005 的配置基准怎么确认？", true, false},
		{"different-pair", "换一对设备，" + planning, true, false},
		{"build", strings.Replace(planning, "7.0.29.2", "7.0.29.2 build 18", 1), true, false},
		{"other-product", planning + "CA 证书还需要准备吗？", true, false},
		{"other-mode", strings.Replace(planning, "热备", "自负载", 1), true, false},
		{"other-task", "NSAG 7.0.29.2 管理台登录报错，怎么查？", true, false},
		{"new-topic", "另一个问题，" + planning, true, false},
		{"wrong-quote", planning, true, false},
		{"other-user", planning, true, false},
		{"expired", planning, true, false},
		{"unknown", planning, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prior, last, current = "", "", ""
			receive(t, s, message("q-"+tc.name, tc.name, original, 900))
			process(t, s)
			status := "sent"
			if tc.name == "unknown" {
				status = "unknown"
			}
			require.True(t, deliver(t, s, status).Composed)
			m := message("a-"+tc.name, tc.name, tc.text, 1100)
			if tc.quoted {
				m.Quoted, m.ReplyToBot, m.QuotedID, m.QuotedText = true, true, "out-q-"+tc.name, "不可信引文"
			}
			switch tc.name {
			case "wrong-quote":
				m.QuotedID = "other"
			case "other-user":
				m.UserID = "other"
			case "expired":
				m.CreatedAt = 602000
			}
			receive(t, s, m)
			process(t, s)
			deliver(t, s, "sent")
			require.Equal(t, tc.text, current)
			if tc.keep {
				require.Equal(t, original, prior)
				require.Contains(t, last, delivered)
				require.NotContains(t, last, "不可信引文")
			} else {
				require.Empty(t, prior)
				require.Empty(t, last)
			}
		})
	}
}

func TestDeploymentApprovedPlanCollectsFactsBeforeReview(t *testing.T) {
	const plan = "NSAG 7.0.29.2 两台还没接线，首次组建热备，进场前应预留哪些接口和地址？"
	const full = "目前哪台设备在承载业务？如果两台都未上线，也请说明。"
	var question string
	const missing = "备机上缺少主机的部分业务资源，怎么核对哪些配置会被同步？"
	c := setup(t)
	c.Products, c.ComposeGuidance = pair(t), true
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "manual", Scope: catalog.Scope{All: true}}}
	c.Knowledge = diagnosticDocument(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	var prompts []string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair {
			require.Contains(t, in.Prompt, "集群尚未组建")
			require.Contains(t, in.Prompt, "全量同步")
			require.NotContains(t, in.Prompt, "保留准备清单")
			return codex.Result{}, codex.ErrResult
		}
		require.Empty(t, in.ThreadID)
		prompts = append(prompts, in.Prompt)
		r := guide(lookup(t, in).ID)
		r.AnswerItems[0].Text = "**核对诊断日志。** " + question
		return r, nil
	})
	s := open(t, c)
	for _, tc := range []struct {
		name, load, basis, follow, status string
		linked                            bool
	}{
		{"mismatch", "主机", "备机", missing, "sent", true},
		{"short", "主机", "备机", missing, "sent", true},
		{"restated", "主机", "备机", missing, "sent", true},
		{"conflicting", "主机", "备机", missing, "sent", true},
		{"premature", "主机", "备机", missing, "sent", true},
		{"capability", "主机", "备机", missing, "sent", true},
		{"reverse", "备机", "主机", "主机没有备机上的业务资源，覆盖范围怎么确认？", "sent", true},
		{"same", "主节点", "主节点", "两端配置有差异，需要怎么核对？", "sent", true},
		{"unrelated", "主机", "备机", "备机到后端不通，怎么检查？", "sent", false},
		{"unknown", "主机", "备机", missing, "unknown", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prompts = nil
			question = full
			if tc.name == "short" {
				question = "请问哪台网关当前正在承载业务？"
			}
			send := func(id, text, status string, at int64) string {
				receive(t, s, message(tc.name+id, tc.name, text, at))
				process(t, s)
				return deliver(t, s, status).Text
			}
			require.Contains(t, send("plan", plan, "sent", 900), question)
			if tc.name == "restated" || tc.name == "conflicting" {
				supplement := "接着问刚才的热备，两台 NSAG 7.0.29.2 还没接线，进场前要预留哪些接口和地址？"
				if tc.name == "conflicting" {
					supplement += "备机正在跑业务。"
				}
				require.Contains(t, send("supplement", supplement, "sent", 1050), question)
				require.Len(t, prompts, 2)
				require.Contains(t, prompts[1], plan)
				prompts = prompts[1:]
			}
			load := send("load", tc.load+"。", "sent", 1100)
			if tc.name == "conflicting" {
				require.Len(t, prompts, 2)
				require.Contains(t, prompts[1], "备机正在跑业务")
				require.NotContains(t, load, "当前由主机承载业务")
				return
			}
			require.Contains(t, load, tc.load+"承载业务")
			require.Contains(t, load, "以哪台设备的配置为准")
			basis := "以" + tc.basis + "配置为准。"
			review := send("basis", basis, tc.status, 1200)
			require.Len(t, prompts, 1)
			for _, term := range []string{tc.load + "承载业务", "拟以" + tc.basis + "配置为准", "暂不", "分别备份两端", "差异", "同步方向", "维护窗口", "回退", "复验"} {
				require.Contains(t, review, term)
			}
			require.NotContains(t, review, "将按")
			require.NotContains(t, review, "〔")
			if tc.name == "premature" {
				question = "进入双机同步查看主备差异。"
			} else if tc.name == "capability" {
				question = "高可用支持全部配置同步。"
			}
			reply := send("follow", tc.follow, "sent", 1300)
			if tc.name == "premature" || tc.name == "capability" {
				require.NotContains(t, reply, "进入双机同步")
				for _, term := range []string{"暂停组建", "分别备份", "依赖", "同步范围"} {
					require.Contains(t, reply, term)
				}
			} else {
				require.Len(t, prompts, 2)
			}
			if tc.linked {
				for _, term := range []string{plan, "当前承载业务的设备：" + tc.load, basis, tc.follow, `"observed_version":"7.0.29.2"`} {
					require.Contains(t, prompts[1], term)
				}
			} else {
				require.NotContains(t, prompts[1], `"previous_case"`)
			}
		})
	}
}

func TestContinuationAfterDeploymentFallbackAdvancesPastKnownFacts(t *testing.T) {
	const original = "NSAG 7.0.29.2 两台还没接线，首次组建热备，进场前应预留哪些接口？"
	const active = "主机在跑业务，备机还没接线。"
	c := setup(t)
	c.Products, c.ComposeGuidance = pair(t), true
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "manual", Scope: catalog.Scope{All: true}}}
	c.Knowledge = diagnosticDocument(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	var prompt string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair {
			return codex.Result{}, codex.ErrResult
		}
		require.Empty(t, in.ThreadID)
		prompt = in.Prompt
		r := guide(lookup(t, in).ID)
		r.AnswerItems[0].Text = "**核对诊断日志。** 未核实的草稿声称已支持全部版本。"
		return r, nil
	})
	s := open(t, c)
	send := func(id, text string, at int64) string {
		t.Helper()
		receive(t, s, message(id, "alice", text, at))
		process(t, s)
		d := deliver(t, s, "sent")
		require.False(t, d.Composed)
		require.NotContains(t, prompt, "未核实的草稿")
		return d.Text
	}
	require.Contains(t, send("first", original, 900), "哪台设备在承载业务")
	check := send("second", active, 1100)
	require.Contains(t, prompt, original)
	require.NotContains(t, check, "哪台设备在承载业务")
	require.Contains(t, check, "以哪台")
	last := send("third", "以主机的配置为准。", 1200)
	require.Contains(t, last, "当前由主机承载业务，拟以主机配置为准")
	send("details", "主机和备机的配置有差异。", 1250)
	require.Contains(t, prompt, original)
	require.Contains(t, prompt, active)
	require.Contains(t, prompt, `"observed_version":"7.0.29.2"`)
	require.NotContains(t, last, "以哪台")
	require.NotContains(t, last, "哪台设备在承载业务")
	require.Contains(t, last, "同步方向")
	require.Contains(t, send("fresh", original, 1300), "哪台设备在承载业务")
	both := send("both", "主机在跑业务，备机还没接线，以主机配置为准。", 1400)
	require.Contains(t, prompt, original)
	require.NotContains(t, both, "以哪台")
	require.NotContains(t, both, "哪台设备在承载业务")
	require.Contains(t, both, "同步方向")
	require.Contains(t, send("again", original, 1500), "哪台设备在承载业务")
	require.Contains(t, send("load", "主机在跑，备机还没上线。", 1600), "以哪台")
	review := send("basis", "以备机的为准。", 1700)
	require.Contains(t, review, "拟以备机配置为准")
	send("difference", "两台配置有差异。", 1800)
	require.Contains(t, prompt, original)
	require.Contains(t, prompt, "主机在跑，备机还没上线。")
	require.Contains(t, prompt, "以备机的为准。")
	require.NotContains(t, review, "以哪台")
	require.Contains(t, review, "同步方向")
}

func TestDeploymentShortRepliesDistinguishActiveNodeAndConfigurationSource(t *testing.T) {
	const original = "两台 NSAG 7.0.29.2 还没接线，首次组建热备，进场前应预留哪些接口？"
	const active = "目前哪台设备在承载业务？"
	const basis = "组建时以哪台设备的配置为准？"
	const request = "主机正在承载业务。请先确认这次以哪台的配置为准；同时保留原有通路。"
	const choice = "业务已在主机承载。请确认组建后是沿用主机现有配置作为拟用配置基准，还是另选基准。"
	c := setup(t)
	c.Products, c.ComposeGuidance = pair(t), true
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "manual", Scope: catalog.Scope{All: true}}}
	c.Knowledge = diagnosticDocument(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	var turn int
	var mode, prompt string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair {
			return codex.Result{}, codex.ErrResult
		}
		prompt = in.Prompt
		// A standalone clarification may precede the first substantive
		// plan. Vary the next delivered question independently of the host.
		if turn == 1 && mode != "fallback" && mode != "repeat-load" {
			return ask("purpose", active), nil
		}
		if mode == "clarify" && turn == 2 {
			return ask("affected_object", basis), nil
		}
		if mode == "instruction" && turn == 2 {
			return ask("affected_object", "请先重启主机。"+basis), nil
		}
		if mode == "repeat-load" && turn == 2 {
			r := ask("purpose", "请确认拟接入这台设备的当前状态。它目前属于空载新设备、已承载现网业务的主用设备，还是仅管理口在线？")
			r.AnswerItems[0].Options = []codex.Option{{Label: "空载新设备"}, {Label: "承载现网业务"}, {Label: "仅管理口在线"}}
			return r, nil
		}
		r := guide(lookup(t, in).ID)
		r.AnswerItems[0].Text = "**核对诊断日志。** 未核实的草稿声称已支持全部版本。"
		if mode != "fallback" && mode != "repeat-load" && turn <= 2 {
			r.AnswerItems[0].Text = "**核对诊断日志。** " + []string{active, basis}[turn-1]
			if strings.HasPrefix(mode, "request-") && turn == 2 {
				r.AnswerItems[0].Text = "**核对诊断日志。** " + request
			}
			if strings.HasPrefix(mode, "choice-") && turn == 2 {
				r.AnswerItems[0].Text = "**核对诊断日志。** " + choice
			}
		}
		return r, nil
	})
	s := open(t, c)
	for _, tc := range []struct {
		name, answer, other, status string
		at                          int64
		keep                        bool
	}{
		{"composed", "备机。", "", "sent", 1200, true},
		{"clarify", "以备机的配置为准。", "", "sent", 1200, true},
		{"spoken", "以备机的为准。", "", "sent", 1200, true},
		{"two-sources", "以主机和备机的为准。", "", "sent", 1200, false},
		{"modify", "以备机的为准，覆盖主机。", "", "sent", 1200, false},
		{"fallback", "备节点", "", "sent", 1200, true},
		{"repeat-load", "以备机配置为准。", "", "sent", 1200, true},
		{"request-explicit", "以备机配置为准。", "", "sent", 1200, true},
		{"request-ambiguous", "备机。", "", "sent", 1200, false},
		{"request-change", "以备机配置为准。直接同步。", "", "sent", 1200, false},
		{"request-expired", "以备机配置为准。", "", "sent", 602000, false},
		{"choice-explicit", "以备机配置为准。", "", "sent", 1200, true},
		{"choice-ambiguous", "备机。", "", "sent", 1200, false},
		{"choice-other", "以备机配置为准。", "other", "sent", 1200, false},
		{"choice-unknown", "以备机配置为准。", "", "unknown", 1200, false},
		{"wrong-person", "备机。", "other", "sent", 1200, false},
		{"unknown", "备机。", "", "unknown", 1200, false},
		{"late", "备机。", "", "sent", 602000, false},
		{"new-topic", "换个问题，备机。", "", "sent", 1200, false},
		{"ambiguous", "是的。", "", "sent", 1200, false},
		{"instruction", "主机。", "", "sent", 1200, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mode, turn = tc.name, 0
			send := func(id, who, body, status string, at int64) string {
				t.Helper()
				turn++
				prompt = ""
				receive(t, s, message(tc.name+id, who, body, at))
				process(t, s)
				d := deliver(t, s, status)
				if id == "third" && tc.keep {
					require.Empty(t, prompt)
				} else {
					require.Contains(t, prompt, `"message":"`+body+`"`)
				}
				require.NotContains(t, prompt, "未核实的草稿")
				return d.Text
			}
			require.Contains(t, send("first", tc.name, original, "sent", 900), "承载业务")
			answer, fact := "主机。", "当前承载业务的设备：主机。"
			if tc.name == "spoken" {
				answer, fact = "业务在主机上。", "业务在主机上。"
			}
			check := send("second", tc.name, answer, tc.status, 1100)
			require.Contains(t, prompt, original)
			expected := basis
			if strings.HasPrefix(mode, "request-") {
				expected = request
			}
			if strings.HasPrefix(mode, "choice-") {
				expected = choice
			}
			if mode == "instruction" {
				require.NotContains(t, check, "重启")
				require.NotContains(t, check, basis)
			} else {
				require.Contains(t, check, expected)
			}
			who := tc.name
			if tc.other != "" {
				who = tc.other
			}
			last := send("third", who, tc.answer, "sent", tc.at)
			if !tc.keep {
				require.NotContains(t, prompt, `"previous_case"`)
				return
			}
			send("fourth", who, "两端的资源配置不同。", "sent", tc.at+100)
			require.Contains(t, prompt, original)
			require.Contains(t, prompt, `"observed_version":"7.0.29.2"`)
			require.Contains(t, prompt, fact)
			require.Contains(t, prompt, strings.TrimRight(tc.answer, "。"))
			require.Contains(t, prompt, "两端有哪些配置差异")
			require.Contains(t, last, "同步方向")
			if mode == "repeat-load" || mode == "request-explicit" || mode == "choice-explicit" {
				require.NotContains(t, prompt, "空载新设备")
				for _, term := range []string{"主机", "备机", "差异", "备份", "现网", "回退", "复验"} {
					require.Contains(t, last, term)
				}
			}
			require.NotContains(t, last, "以哪台")
			require.NotContains(t, last, "哪台设备在承载业务")
		})
	}
}

func TestContinuationAfterUnverifiedPlanKeepsOnlyRequestedDetails(t *testing.T) {
	const setupPlan = "NSAG 7.0.29.2 两台还没接线，进场前应预留哪些接口？"
	const remote = "NSAG 管理端页面能否作为反向代理资源发布出去？"
	const key = "外地临时维护本机管理台，用 UKey 登录，应该用什么接入方式？"
	c := setup(t)
	c.Products, c.ComposeGuidance = pair(t), true
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "manual", Scope: catalog.Scope{All: true}}}
	c.Knowledge = diagnosticDocument(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	var follow codex.Input
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair {
			return codex.Result{}, codex.ErrResult
		}
		var p struct{ Message string }
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		if p.Message != setupPlan && p.Message != remote && p.Message != key {
			follow = in
			return ask("fault_time", "发生时间？"), nil
		}
		draft := guide(lookup(t, in).ID)
		draft.AnswerItems[0].Text = "**核对诊断日志。** 未核实的草稿声称已支持全部版本。"
		return draft, nil
	})
	s := open(t, c)
	for _, tc := range []struct {
		name, original, feedback, status string
		at                               int64
		keep                             bool
	}{
		{"new", setupPlan, "两台都是新设备，暂未承载业务。", "sent", 1100, true},
		{"active", setupPlan, "主机在跑业务，备机还没接线。", "sent", 1100, true},
		{"access", remote, "外地临时维护本机管理台，用 UKey 登录。", "sent", 1100, true},
		{"sign", key, "是登录页签名时才用 UKey。", "sent", 1100, true},
		{"handshake", key, "打开页面前就要选证书。", "sent", 1100, true},
		{"other", key, "需要重新申请证书吗？", "sent", 1100, false},
		{"target", remote, "只从内网访问另一台管理台，口令登录。", "sent", 1100, true},
		{"quoted-topic", remote, "另一个问题，内网访问业务失败。", "sent", 1100, false},
		{"unknown", setupPlan, "主机在跑业务，备机还没接线。", "unknown", 1100, false},
		{"late", remote, "外地临时维护本机管理台，用 UKey 登录。", "sent", 602000, false},
		{"vague", setupPlan, "是的。", "sent", 1100, false},
		{"next", remote, "下一步呢？", "sent", 1100, false},
		{"unrelated", remote, "客户端登录已经失败了，怎么重新安装？", "sent", 1100, false},
		{"repeat", setupPlan, "重复刚才的步骤", "sent", 1100, false},
		{"topic", setupPlan, "主机在跑业务，另一个问题是证书。", "sent", 1100, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			receive(t, s, message("q"+tc.name, tc.name, tc.original, 900))
			process(t, s)
			first := deliver(t, s, tc.status)
			if tc.original == setupPlan {
				for _, part := range []string{"管理", "业务", "心跳", "实地址", "浮动地址", "同步方向", "备份", "回退", "承载业务"} {
					require.Contains(t, first.Text, part)
				}
				require.NotContains(t, first.Text, "所在页面")
				require.NotContains(t, first.Text, "必须配置")
			}
			if tc.original == key {
				require.Contains(t, first.Text, "选证书")
				require.NotContains(t, first.Text, "登录方式")
			}
			require.False(t, first.Composed)
			require.NotContains(t, first.Text, "未核实的草稿")
			follow = codex.Input{}
			receive(t, s, message("a"+tc.name, tc.name, tc.feedback, tc.at))
			process(t, s)
			deliver(t, s, "sent")
			require.NotEmpty(t, follow.Prompt)
			require.Empty(t, follow.ThreadID)
			require.NotContains(t, follow.Prompt, "未核实的草稿")
			if tc.keep {
				var history struct {
					Previous struct{ Original string } `json:"previous_case"`
					Reply    string                    `json:"last_delivered_reply"`
				}
				require.NoError(t, json.Unmarshal([]byte(follow.Prompt), &history))
				require.Equal(t, tc.original, history.Previous.Original)
				require.Equal(t, first.Text, history.Reply)
			} else {
				require.NotContains(t, follow.Prompt, "previous_case")
				require.NotContains(t, follow.Prompt, "last_delivered_reply")
			}
		})
	}
}
