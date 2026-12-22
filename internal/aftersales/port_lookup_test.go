package aftersales_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func commandListenerConfig(t *testing.T) (a.Config, retrieval.Item, retrieval.Item, retrieval.Item) {
	t.Helper()
	c := setup(t)
	c.Products, c.ComposeGuidance = pair(t), true
	c.Timeout = time.Minute
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "kb", Scope: catalog.Scope{All: true}}}
	all := retrieval.Scope{All: true}
	part := func(id string, number int, text string) retrieval.Item {
		return retrieval.Item{ID: id, DocumentID: "ports", Title: "端口映射表", GitPath: "ports.md",
			GitPart: number, Content: text, Original: text, Scope: all, Approved: true, Revision: id}
	}
	component := retrieval.Item{ID: "gateway", DocumentID: "gateway", Title: "组件", GitPath: "gateway.md",
		Content: "controlplane 控制组件由版本决定。", Original: "controlplane 控制组件由版本决定。", Scope: all, Approved: true, Revision: "r"}
	local := part("internal", 1, "| 本机端口 54123 | API 网关管理端口 | old/new | admin | | |\n| 本机端口 54124 | API 网关管理端口 | old | admin | | |\n")
	next := part("entry", 2, "| 本机端口 54125 | API 网关本机管理数据面端口 | old/new | svc | | |\n| 通配监听端口 54234 | 管理 Web/API HTTPS 入口 | old/new | svc | | |\n")
	other := part("business", 3, "| 本机端口 54345 | 业务端口 | other | svc | | |\n")
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []retrieval.Binding{
		{KBID: "kb", Scope: all, Items: []retrieval.Item{component, local, next, other}},
	}}})
	require.NoError(t, err)
	return c, local, component, next
}

func TestPublishedNSAGCommandOriginals(t *testing.T) {
	c := publishedPilot(t)(t)
	questions := fixtureQuestions(t, "SYN-20261219-KONG-COMMAND-001")
	require.Len(t, questions, 2)
	var opened, cited []string
	c.Observe = func(d a.Diagnostic) {
		if d.Stage == "read_document" && d.Outcome == "ok" {
			opened = d.Sources
		}
		if d.Stage == "diagnostic_check" && d.Outcome == "accepted" {
			cited = d.Sources
		}
	}
	c.Runtime = runtimeFunc(func(_ context.Context, _ codex.Input) (codex.Result, error) {
		t.Fatal("the published release rule and exact listener pair suffice")
		return codex.Result{}, nil
	})
	s := open(t, c)
	for i, q := range questions {
		opened, cited = nil, nil
		receive(t, s, message(fmt.Sprint(i), "command", q, c.Clock().UnixMilli()+1))
		process(t, s)
		reply := deliver(t, s, "sent")
		require.True(t, reply.Composed, reply.Text)
		require.Empty(t, reply.AtUserIDs)
		require.Contains(t, reply.Text, "〔nsag · ")
		require.Contains(t, strings.ToLower(reply.Text), "kong")
		require.Contains(t, strings.ToLower(reply.Text), "apisix")
		require.Contains(t, reply.Text, "只读核对")
		require.Contains(t, reply.Text, "路由")
		require.Len(t, opened, []int{3, 1}[i])
		require.ElementsMatch(t, opened, cited)
		if i == 0 {
			for _, term := range []string{"7.0.21.27", "7.0.28.0", "7.0.28.1", "本机管理端口", "60000", "HTTPS 入口", "60443", "不能"} {
				require.Contains(t, reply.Text, term)
			}
		} else {
			require.Contains(t, reply.Text, "本次请求")
			require.NotContains(t, reply.Text, "60000")
			require.NotContains(t, reply.Text, "？")
		}
		none(t, s)
	}
}

func TestPublishedNSAGManagementPorts(t *testing.T) {
	pilot := publishedPilot(t)
	turns := fixtureQuestions(t, "SYN-20261220-PORT-ROLE-001")
	require.Len(t, turns, 2)
	for _, tc := range []struct {
		name, first, second, owner, other string
	}{
		{"forward", "7.0.28.0", "7.0.28.1", "Kong", "APISIX"},
		{"reverse", "7.0.28.1", "7.0.28.0", "APISIX", "Kong"},
		{"same-owner", "7.0.28.1", "7.0.29.2", "APISIX", "APISIX"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := pilot(t)
			var opened, cited, contexts []string
			c.Observe = func(d a.Diagnostic) {
				switch d.Stage {
				case "read_document":
					if d.Outcome == "ok" {
						opened = append(opened, d.Sources...)
					}
				case "diagnostic_check":
					if d.Outcome == "accepted" {
						cited = d.Sources
					}
				case "reply_context":
					contexts = append(contexts, d.Outcome)
				}
			}
			c.Runtime = runtimeFunc(func(_ context.Context, _ codex.Input) (codex.Result, error) {
				t.Error("the scoped originals already resolve the comparison")
				return ask("purpose", "请说明需要核对的内容。"), nil
			})
			s := open(t, c)
			for i, question := range []string{strings.Replace(turns[0], "7.0.28.0", tc.first, 1), strings.Replace(turns[1], "7.0.28.1", tc.second, 1)} {
				opened, cited = nil, nil
				receive(t, s, message(fmt.Sprint(i), "ports", question, c.Clock().UnixMilli()+int64(i)+1))
				process(t, s)
				reply := deliver(t, s, "sent")
				t.Log(i+1, reply.Text)
				require.Empty(t, reply.AtUserIDs)
				require.True(t, reply.Composed)
				require.Contains(t, reply.Text, "〔nsag · ")
				require.Contains(t, reply.Text, "实际监听")
				require.Len(t, opened, []int{3, 1}[i])
				require.ElementsMatch(t, opened, cited)
				if i == 0 {
					require.Contains(t, reply.Text, tc.first+" 标准部署")
					require.Contains(t, reply.Text, "管理网关使用 "+tc.owner)
					require.Contains(t, reply.Text, "60000 是网关本机管理端口")
					require.Contains(t, reply.Text, "60443 是管理 Web/API HTTPS 入口")
					require.NotContains(t, reply.Text, "60080")
				} else {
					require.Contains(t, reply.Text, tc.second+" 标准部署")
					require.Contains(t, reply.Text, "管理网关使用 "+tc.other)
					require.Equal(t, tc.owner == tc.other, strings.Contains(reply.Text, "组件名称相同"))
					require.NotContains(t, reply.Text, "60443")
				}
				none(t, s)
			}
			require.Equal(t, []string{"independent", "continued"}, contexts)
		})
	}
}

func TestManagementPortComparisonBoundaries(t *testing.T) {
	const start = "NSAG 7.0.29.2 本机管理接口 54123 和管理页面 54234 用途是否正确？管理网关用什么组件？"
	const follow = "另一台 NSAG 7.0.29.3 能按上一台的组件名称查吗？"
	for _, tc := range []struct {
		name          string
		first, second bool
	}{
		{"other-numbers", true, true}, {"swapped", true, true},
		{"unknown-delivery", true, false}, {"expired", true, false}, {"other-sender", true, false},
		{"unrelated", true, false}, {"target", true, false}, {"missing-version", true, false},
		{"incomplete", false, false}, {"mismatch", false, false}, {"wrong-row", false, false},
		{"conflict", false, false}, {"overlap", false, false}, {"other-task", false, false},
		{"no-role", false, false}, {"other-product", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, local, rule, entry := commandListenerConfig(t)
			c.Clock = func() time.Time { return time.UnixMilli(100) }
			rule.DocumentID, rule.GitPath, rule.GitPart = local.DocumentID, local.GitPath, 1
			rule.Original = "适用版本线：7.0.29.3+ 使用 NEW，7.0.29.2 及以前使用 OLD。管理网关组件。"
			local.GitPart, entry.GitPart = 2, 3
			first, second := start, follow
			switch tc.name {
			case "swapped":
				first = strings.NewReplacer("54123", "54234", "54234", "54123").Replace(first)
			case "conflict":
				rule.Original += "7.0.29.2 使用 NEW。"
			case "mismatch":
				entry.Original = strings.ReplaceAll(entry.Original, "old/new", "new")
			case "incomplete":
				entry.Original = ""
			case "wrong-row":
				first = strings.Replace(first, "54123", "54125", 1)
			case "other-task":
				first += "如何安装这个组件？"
			case "other-product":
				first += "也适用于 AISG 吗？"
			case "unrelated":
				second = "另一台 NSAG 7.0.29.3 怎么卸载上一台的组件？"
			case "target":
				second = "另一台 NSAG 目标版本 7.0.29.3 能按上一台的组件名称查吗？"
			case "missing-version":
				second = "另一台 NSAG 能按上一台的组件名称查吗？"
			case "no-role":
				first = "NSAG 7.0.29.2 管理网关组件日志里有 54123 和 54234，什么意思？"
			}
			rule.Content, entry.Content = rule.Original, entry.Original
			if tc.name == "overlap" {
				rule.Original = "系统内部网络"
			}
			var err error
			c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "网关", Enabled: true, Bindings: []retrieval.Binding{
				{KBID: "kb", Scope: retrieval.Scope{All: true}, Items: []retrieval.Item{rule, local, entry}},
			}}})
			require.NoError(t, err)
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				require.Empty(t, in.ThreadID)
				return ask("purpose", "请说明要核对的项目。"), nil
			})
			s := open(t, c)
			receive(t, s, message("first", "me", first, 100))
			process(t, s)
			status := "sent"
			if tc.name == "unknown-delivery" {
				status = "unknown"
			}
			d := deliver(t, s, status)
			require.Equal(t, tc.first, d.Composed, d.Text)
			if !tc.first {
				return
			}
			require.Contains(t, d.Text, "管理网关使用 OLD")
			require.Contains(t, d.Text, "54123 是网关本机管理端口")
			require.Contains(t, d.Text, "54234 是管理 Web/API HTTPS 入口")
			m := message("second", "me", second, 101)
			if tc.name == "other-sender" {
				m = message("second", "colleague", second, 101)
			}
			if tc.name == "expired" {
				m.CreatedAt += (11 * time.Minute).Milliseconds()
			}
			receive(t, s, m)
			process(t, s)
			d = deliver(t, s, "sent")
			require.Equal(t, tc.second, d.Composed, d.Text)
			if tc.second {
				require.Contains(t, d.Text, "管理网关使用 NEW")
			} else {
				require.NotContains(t, d.Text, "OLD")
			}
			none(t, s)
		})
	}
}

func TestCommandPreloadRequiresLinkedOriginals(t *testing.T) {
	const question = "NSAG 7.0.29.2 执行 docker exec new 和 54123 端口查管理面路由，提示没有容器，是安装异常吗？"
	for _, scenario := range []string{"adjacent", "matched", "different-error", "other-component", "overlap", "different-entry", "same-release", "two-commands", "other-product"} {
		t.Run(scenario, func(t *testing.T) {
			c, local, component, entry := commandListenerConfig(t)
			component.GitPart = 1
			component.Original = "适用版本线：7.0.30.1+ 使用 NEW，7.0.29.2 及以前使用 OLD。管理端口 54123。"
			component.Content = component.Original
			q := question
			switch scenario {
			case "adjacent", "different-error":
				component.Original = strings.Replace(component.Original, "7.0.30.1", "7.0.29.3", 1)
				component.Content = component.Original
				if scenario == "different-error" {
					q = strings.Replace(q, "提示没有容器", "提示错误，连接超时", 1)
				}
			case "other-component":
				for _, e := range []*retrieval.Item{&local, &entry} {
					e.Original = strings.ReplaceAll(e.Original, "old/new", "alpha/beta")
					e.Content = e.Original
				}
			case "overlap":
				component.Original = "管理端口 54123。"
			case "different-entry":
				entry.DocumentID = "other"
			case "same-release":
				q = strings.Replace(q, "exec new", "exec old", 1)
			case "two-commands":
				q += "docker exec old 也报错。"
			case "other-product":
				q += "和 AISG 有关吗？"
			}
			var err error
			c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []retrieval.Binding{
				{KBID: "kb", Scope: retrieval.Scope{All: true}, Items: []retrieval.Item{component, local, entry}},
			}}})
			require.NoError(t, err)
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				var p struct{ Manual []json.RawMessage }
				require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
				if scenario == "matched" || scenario == "different-error" {
					require.Len(t, p.Manual, 3)
				} else {
					require.Empty(t, p.Manual)
				}
				return codex.Result{}, codex.ErrResult
			})
			s := open(t, c)
			receive(t, s, message("check", "me", q, 100))
			if scenario == "adjacent" {
				process(t, s)
				reply := deliver(t, s, "sent")
				for _, term := range []string{"OLD", "new", "7.0.29.2", "7.0.29.3", "54123", "54234"} {
					require.Contains(t, reply.Text, term)
				}
				return
			}
			ok, err := s.Process(t.Context())
			require.True(t, ok)
			require.ErrorIs(t, err, codex.ErrResult)
		})
	}
}

func TestCommandPortLookupOpensAdjacentManagementListener(t *testing.T) {
	c, local, component, next := commandListenerConfig(t)
	var opened, accepted []string
	c.Observe = func(d a.Diagnostic) {
		switch d.Stage {
		case "management_listener":
			opened = append(opened, d.Sources...)
		case "guidance":
			if d.Outcome == "accepted" {
				accepted = d.Sources
			}
		}
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.False(t, in.Repair)
		var hits struct {
			retrieval.Result
			Listener *retrieval.Evidence `json:"management_listener"`
		}
		query := map[string]any{"product_id": "nsag", "query": "controlplane"}
		raw := toolResult(t, in, "search_product_knowledge", query)
		require.NoError(t, json.Unmarshal([]byte(raw), &hits))
		require.NotContains(t, raw, "source_revision")
		require.Len(t, hits.Evidence, 2)
		require.Equal(t, local.Content, hits.Evidence[0].Excerpt)
		require.Equal(t, component.Content, hits.Evidence[1].Excerpt)
		// Opaque random evidence IDs can coincidentally include these digits.
		// Only returned source text can disclose an unrelated business port.
		for _, hit := range append(hits.Evidence, hits.Leads...) {
			require.NotContains(t, hit.Excerpt, "54345")
		}
		require.NotNil(t, hits.Listener)
		require.NotContains(t, hits.Listener.Excerpt, "54345")
		require.Equal(t, next.Original, hits.Listener.Excerpt)
		require.Equal(t, hits.Evidence[0].DocumentID, hits.Listener.DocumentID)
		require.NotEmpty(t, hits.Listener.ID)
		require.NotEqual(t, hits.Evidence[0].ID, hits.Listener.ID)
		require.NotContains(t, toolResult(t, in, "search_product_knowledge", query), "management_listener")
		r := guide(hits.Evidence[0].ID)
		r.AnswerItems[0].EvidenceIDs = append(r.AnswerItems[0].EvidenceIDs, hits.Listener.ID)
		r.AnswerItems[0].Text = "**本机端口 54123 是 API 网关管理端口。** 管理 Web/API HTTPS 入口为通配监听端口 54234。"
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("check", "check", "NSAG 7.0.29.2 执行 docker exec demo 和 54123 端口查管理面路由，提示没有容器。", 100))
	process(t, s)
	reply := deliver(t, s, "sent")
	require.True(t, reply.Composed, reply.Text)
	require.Contains(t, reply.Text, "54234")
	require.Len(t, opened, 1)
	require.Len(t, accepted, 2)
	require.Contains(t, accepted, opened[0])
}

func TestCommandPortBindsClaimsToCitedRowsAndReleaseRanges(t *testing.T) {
	c, local, component, entry := commandListenerConfig(t)
	component.Content = "controlplane 控制组件由版本决定。所有 API 在 `7.0.30.1+`（含 `7.0.31.x`）经 NEW 转发，" +
		"`7.0.29.3 ~ 7.0.29.10`（NEW），`<=7.0.29.2` 含 `7.0.9.x`/`7.0.27.x` 经 OLD，无 NEW 容器。"
	component.Original = component.Content
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []retrieval.Binding{
		{KBID: "kb", Scope: retrieval.Scope{All: true}, Items: []retrieval.Item{component, local, entry}},
	}}})
	require.NoError(t, err)
	var text string
	var rejected []string
	c.Observe = func(d a.Diagnostic) {
		if d.Outcome == "port_inference" {
			rejected = append(rejected, d.Stage)
		}
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		var ids []string
		if in.Repair {
			ids = []string{"ev_1", "ev_2", "ev_3"}
		} else {
			var hits struct {
				retrieval.Result
				Listener *retrieval.Evidence `json:"management_listener"`
			}
			raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "controlplane"})
			require.NoError(t, json.Unmarshal([]byte(raw), &hits))
			require.NotNil(t, hits.Listener)
			ids = []string{hits.Evidence[1].ID, hits.Evidence[0].ID, hits.Listener.ID}
		}
		r := guide(ids[0])
		r.AnswerItems[0].EvidenceIDs = ids
		r.AnswerItems[0].Text = "**控制组件由版本决定。** " + text
		return r, nil
	})
	s := open(t, c)
	const ports = "本机端口 54123 是 API 网关管理端口，54234 是管理 Web/API HTTPS 入口。"
	for _, tc := range []struct {
		name, version, claim string
		accepted             bool
	}{
		{"older", "7.0.9.1", "当前版本使用 Old。" + ports, true},
		{"upper-bound", "7.0.29.2", "7.0.29.2 使用 Old。" + ports, true},
		{"lower-bound", "7.0.29.3", "7.0.29.3 使用 new。" + ports, true},
		{"closed-range", "7.0.29.10", "当前版本使用 new。" + ports, true},
		{"gap", "7.0.30.0", "当前版本使用 new。" + ports, false},
		{"later", "7.0.31.1", "当前版本使用 new。" + ports, true},
		{"wrong-current", "7.0.9.1", "当前版本使用 NEW。" + ports, false},
		{"wrong-version", "7.0.29.2", "7.0.29.2 使用 NEW。" + ports, false},
		{"wrong-later", "7.0.29.3", "7.0.29.3 使用 OLD。" + ports, false},
		{"swapped", "7.0.29.2", "54123 是管理 Web/API HTTPS 入口，54234 是本机 API 网关管理端口。", false},
		{"wrong-entry", "7.0.29.2", "管理 Web/API HTTPS 入口为 54123，本机端口是 54234。", false},
		{"wrong-local", "7.0.29.2", "本机管理接口是 54234，请核对 54123。", false},
		{"single-reversed", "7.0.29.2", "54234 是本机 API 网关管理端口，请核对 54123。", false},
		{"negative", "7.0.29.2", "54123 不是管理 Web/API HTTPS 入口，管理 Web/API HTTPS 入口为 54234。", true},
		{"compare", "7.0.29.2", "请对照本机管理端口 54123 与管理 Web/API HTTPS 入口 54234。", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text, rejected = tc.claim, nil
			receive(t, s, message(tc.name, tc.name, "NSAG "+tc.version+" 执行 docker exec demo 和 54123 端口查管理面路由，提示没有容器。", 100))
			process(t, s)
			reply := deliver(t, s, "sent")
			require.Equal(t, tc.accepted, reply.Composed, reply.Text)
			if !tc.accepted {
				require.Equal(t, []string{"guidance", "repair"}, rejected)
			}
		})
	}
}

func TestCommandPortRepairUsesAdjacentListenerOnlyWithItsLocalRow(t *testing.T) {
	for _, mode := range []string{"missing-entry", "already-cited", "component-only", "unsafe-repair", "login-health", "extra-listener", "login-repair"} {
		t.Run(mode, func(t *testing.T) {
			c, local, component, entry := commandListenerConfig(t)
			var draft, selected, opened []string
			withListener := mode == "already-cited" || mode == "login-health" || mode == "extra-listener"
			rejection := "unsafe_operation"
			if mode == "login-health" {
				rejection = "command_inference"
			} else if mode == "extra-listener" {
				rejection = "port_inference"
			}
			c.Observe = func(d a.Diagnostic) {
				switch d.Stage {
				case "management_listener":
					opened = d.Sources
				case "guidance":
					if d.Outcome == rejection {
						draft = d.Sources
					}
				case "repair_passages":
					selected = d.Sources
				}
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				if !in.Repair {
					var hits struct {
						retrieval.Result
						Listener *retrieval.Evidence `json:"management_listener"`
					}
					raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "controlplane"})
					require.NoError(t, json.Unmarshal([]byte(raw), &hits))
					require.NotNil(t, hits.Listener)
					r := guide(hits.Evidence[1].ID)
					item := &r.AnswerItems[0]
					item.Text = "**控制组件由版本决定。** 请重启服务。"
					if mode != "component-only" {
						item.EvidenceIDs = append(item.EvidenceIDs, hits.Evidence[0].ID)
						item.Text += "核对本机端口 54123。"
					}
					if withListener {
						item.EvidenceIDs = append(item.EvidenceIDs, hits.Listener.ID)
						item.Text += "管理 Web/API HTTPS 入口为 54234。"
					}
					if mode == "login-health" || mode == "extra-listener" {
						item.Text = "**控制组件由版本决定。** 本机端口 54123 是 API 网关管理端口，54234 是管理 Web/API HTTPS 入口，54125 是本机管理数据面。"
						if mode == "login-health" {
							item.Text += "管理页面 54234 能正常打开并登录，即说明管理面链路正常。"
						}
					}
					return r, nil
				}
				require.Nil(t, in.MCP)
				require.Empty(t, in.ThreadID)
				require.NotContains(t, in.Prompt, "请重启服务")
				require.NotContains(t, in.Prompt, "54345")
				var p struct {
					Hint   string `json:"repair_hint"`
					Manual []struct {
						Text string `json:"passage"`
					}
				}
				require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
				require.Len(t, opened, 1)
				require.NotEmpty(t, draft)
				require.Equal(t, withListener, slices.Contains(draft, opened[0]))
				r := guide("ev_1")
				r.AnswerItems[0].Text = "**控制组件由版本决定。**"
				if mode == "component-only" {
					require.Len(t, p.Manual, 1)
					require.NotContains(t, selected, opened[0])
					return r, nil
				}
				require.Len(t, p.Manual, 3)
				require.Equal(t, component.Content, p.Manual[0].Text)
				require.Equal(t, local.Content, p.Manual[1].Text)
				require.Equal(t, entry.Original, p.Manual[2].Text)
				require.Contains(t, p.Hint, "ev_2 中的端口 54123")
				require.Contains(t, p.Hint, "ev_3 中的管理 Web/API HTTPS 入口")
				require.Contains(t, p.Hint, "跨版本")
				require.Contains(t, p.Hint, "标准部署")
				require.Contains(t, p.Hint, "优先核对")
				require.Contains(t, p.Hint, "不断言现场版本")
				require.NotContains(t, p.Hint, "排除任一组件")
				require.Contains(t, p.Hint, "省略相邻的数据面端口")
				if mode == "login-health" {
					require.Contains(t, p.Hint, "只验证本次请求")
				}
				require.Contains(t, selected, opened[0])
				r.AnswerItems[0].EvidenceIDs = []string{"ev_1", "ev_2", "ev_3"}
				r.AnswerItems[0].Text += "本机端口 54123 是 API 网关管理端口，管理 Web/API HTTPS 入口为 54234。"
				if mode == "unsafe-repair" {
					r.AnswerItems[0].Text += "请重启服务。"
				} else if mode == "login-repair" {
					r.AnswerItems[0].Text += "管理页面能打开，说明管理面链路正常。"
				}
				return r, nil
			})
			s := open(t, c)
			receive(t, s, message(mode, mode, "NSAG 7.0.29.2 执行 docker exec demo 和 54123 端口查管理面路由，提示没有容器。", 100))
			process(t, s)
			reply := deliver(t, s, "sent")
			require.NotEmpty(t, selected)
			require.NotContains(t, reply.Text, "重启")
			require.NotContains(t, reply.Text, "管理面链路正常")
			require.NotContains(t, reply.Text, "54125", "adjacent data-plane row must not be appended to the repair")
			wantReply := mode != "unsafe-repair" && mode != "login-repair"
			require.Equal(t, wantReply, reply.Composed, reply.Text)
			require.Equal(t, wantReply && mode != "component-only", strings.Contains(reply.Text, "54234"), reply.Text)
		})
	}
}

func TestCommandPortUnissuedCitationUsesBothListenerOriginals(t *testing.T) {
	const question = "NSAG 7.0.29.2 执行 docker exec demo 和 54123 端口查管理面路由，提示没有容器。"
	c, local, component, entry := commandListenerConfig(t)
	// Search overlap is not part of the local port's original.
	local.Content = "相邻段落的搜索上下文。\n" + local.Original
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []retrieval.Binding{
		{KBID: "kb", Scope: retrieval.Scope{All: true}, Items: []retrieval.Item{component, local, entry}},
	}}})
	require.NoError(t, err)
	var mode string
	var calls int
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls++
		if !in.Repair {
			raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "controlplane"})
			require.Contains(t, raw, "management_listener")
			r := guide("ev_000000000000000")
			r.AnswerItems[0].Text = "**未验证草稿。**"
			return r, nil
		}
		require.Nil(t, in.MCP)
		require.NotContains(t, in.Prompt, "未验证草稿")
		require.NotContains(t, in.Prompt, "相邻段落的搜索上下文")
		require.NotContains(t, in.Prompt, "controlplane", "the component manual was only searched")
		var p struct {
			Hint   string `json:"repair_hint"`
			Manual []struct {
				Text string `json:"passage"`
			}
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		require.Len(t, p.Manual, 2)
		require.Equal(t, local.Original, p.Manual[0].Text)
		require.Equal(t, entry.Original, p.Manual[1].Text)
		require.Contains(t, p.Hint, "ev_1 中的端口 54123")
		require.Contains(t, p.Hint, "ev_2 中的管理 Web/API HTTPS 入口")
		require.Contains(t, p.Hint, "仅凭端口表无法确定")
		require.NotContains(t, strings.ToLower(p.Hint), "kong", "no component release evidence was selected")
		r := guide("ev_1")
		item := &r.AnswerItems[0]
		item.EvidenceIDs = []string{"ev_1", "ev_2"}
		item.Text = "**本机端口 54123 是 API 网关管理端口。** 管理 Web/API HTTPS 入口为 54234。"
		if mode == "wrong-owner" {
			item.Text += "54123 为 NEW 的 Admin API，属 NEW 版本线。"
		} else if mode == "entry-only" {
			item.EvidenceIDs = []string{"ev_2"}
		}
		return r, nil
	})
	s := open(t, c)
	for _, mode = range []string{"both", "wrong-owner", "entry-only"} {
		calls = 0
		receive(t, s, message(mode, mode, question, 100))
		process(t, s)
		reply := deliver(t, s, "sent")
		require.Equal(t, 2, calls)
		require.Equal(t, mode == "both", reply.Composed, reply.Text)
		require.NotContains(t, reply.Text, "属 NEW 版本线")
	}
}

func TestCommandPortLookupKeepsComponentAndOnlyBoundRow(t *testing.T) {
	c := setup(t)
	c.Products, c.ComposeGuidance = pair(t), true
	all := catalog.Scope{All: true}
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "kb", Scope: all}}
	doc := func(id, txt string) retrieval.Item {
		return retrieval.Item{ID: id, DocumentID: id, Title: id + ".md", Content: txt, GitPath: id + ".md", Original: txt, Scope: all, Approved: true, Revision: "r"}
	}
	component := doc("component", "controlplane 控制组件由版本决定。")
	mapping := doc("mapping", "| 本机端口 54123 | 管理接口 | 组件 | 服务 | 路由 | 说明 |")
	old := doc("old", mapping.Content)
	old.Scope = catalog.Scope{Include: []string{"7.1.0"}}
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []retrieval.Binding{
		{KBID: "kb", Scope: all, Items: []retrieval.Item{component, mapping, old, doc("incidental", "编号 54123。")}},
		{KBID: "unbound", Scope: all, Items: []retrieval.Item{doc("unbound", mapping.Content)}},
	}}})
	require.NoError(t, err)
	c.Timeout = time.Minute
	var malformed bool
	const replyText = "**控制组件由版本决定。**\n\n核对管理接口的本机端口 54123。"
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair {
			require.True(t, malformed)
			require.Nil(t, in.MCP)
			var p struct {
				Hint   string `json:"repair_hint"`
				Manual []struct {
					ID   string `json:"evidence_id"`
					Text string `json:"passage"`
				}
			}
			require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
			require.Len(t, p.Manual, 2)
			var mappingID string
			for _, part := range p.Manual {
				if strings.Contains(part.Text, "本机端口") {
					mappingID = part.ID
				}
			}
			require.NotEmpty(t, mappingID)
			require.Contains(t, p.Hint, mappingID+" 中的端口 54123")
			r := guide(p.Manual[0].ID)
			r.AnswerItems[0].EvidenceIDs = append(r.AnswerItems[0].EvidenceIDs, p.Manual[1].ID)
			r.AnswerItems[0].Text = replyText
			return r, nil
		}
		search := func() map[string]string {
			var hits retrieval.Result
			raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "controlplane"})
			require.NoError(t, json.Unmarshal([]byte(raw), &hits), raw)
			require.Equal(t, "7.0.29.2", hits.Version)
			ids := map[string]string{}
			for _, hit := range hits.Evidence {
				ids[hit.DocumentID] = hit.ID
			}
			return ids
		}
		ids := search()
		require.Contains(t, ids, "component")
		require.Contains(t, ids, "mapping", "include the requested port even when the model searched only for the component")
		require.Len(t, ids, 2)
		require.Equal(t, map[string]string{"component": ids["component"]}, search(), "only one supplemental lookup per turn")
		if malformed {
			return codex.Result{}, codex.ErrResult
		}
		r := guide(ids["component"])
		r.AnswerItems[0].EvidenceIDs = append(r.AnswerItems[0].EvidenceIDs, ids["mapping"])
		r.AnswerItems[0].Text = replyText
		return r, nil
	})
	s := open(t, c)
	for _, name := range []string{"first", "malformed"} {
		malformed = name == "malformed"
		receive(t, s, message(name, name, "NSAG 7.0.29.2 执行 docker exec demo 和 54123 端口查控制组件路由，提示没有容器。", 100))
		process(t, s)
		reply := deliver(t, s, "sent")
		require.True(t, reply.Composed, reply.Text)
		require.Contains(t, reply.Text, "mapping.md")
	}
}

func TestCommandWithoutPortKeepsApplicableBoundaryBeforeCompaction(t *testing.T) {
	c, _, _, _ := commandListenerConfig(t)
	const boundary = "适用版本线：7.0.30.1+（NextGW），<=7.0.29.2 使用 OldGW 容器，无 NextGW 容器。"
	const msg = "NSAG 7.0.29.2 上 docker exec nextgw 报错，提示不存在，怎么检查？"
	part := func(id string, n int, raw string) retrieval.Item {
		return retrieval.Item{ID: id, DocumentID: "manual", Title: "运行说明", GitPath: "guide.md", GitPart: n, Content: raw, Original: raw, Scope: retrieval.Scope{All: true}, Revision: id, Approved: true}
	}
	// A more relevant-looking command and an overlapping excerpt are not
	// the applicable release row. The exact row must survive deduplication.
	wrong := part("b", 2, "该段只有测试部署的命令。")
	wrong.Content = boundary + "\n" + wrong.Original
	other := part("c", 3, strings.ReplaceAll(boundary, "NextGW", "NextGW2"))
	other.Content += "\nNextGW 故障现象。"
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []retrieval.Binding{
		{KBID: "kb", Scope: retrieval.Scope{All: true}, Items: []retrieval.Item{part("a", 1, "nextgw 容器诊断 "+msg), wrong, other, part("d", 4, boundary)}},
	}}})
	require.NoError(t, err)
	var want, wrongOwner bool
	claim := func(id string) codex.Result {
		r := guide(id)
		r.AnswerItems[0].Text = "**7.0.29.2 使用 OldGW。** 请核对容器状态。"
		if wrongOwner {
			r.AnswerItems[0].Text = strings.ReplaceAll(r.AnswerItems[0].Text, "OldGW", "NextGW")
		}
		return r
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair {
			return claim("ev_1"), nil
		}
		var hits retrieval.Result
		raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "nextgw 容器诊断"})
		require.NoError(t, json.Unmarshal([]byte(raw), &hits))
		require.Len(t, hits.Evidence, 1)
		h := hits.Evidence[0]
		if want {
			require.Equal(t, 4, h.MatchStart)
			require.Contains(t, h.Excerpt, boundary)
			page := toolResult(t, in, "read_document", map[string]any{"product_id": "nsag", "document_id": h.DocumentID, "start": h.MatchStart})
			require.Contains(t, page, "OldGW")
			return claim(h.ID), nil
		} else {
			require.Equal(t, 1, h.MatchStart)
		}
		return ask("time", "请提供报错时间。"), nil
	})
	s := open(t, c)
	for _, tc := range []struct {
		name, message string
		boundary      bool
	}{
		{"release", msg, true},
		{"wrong-owner", msg, true},
		{"other-runtime", strings.Replace(msg, "docker", "podman", 1), true},
		{"unconfirmed", strings.Replace(msg, "7.0.29.2", "", 1), false},
		{"unknown-version", strings.Replace(msg, "7.0.29.2", "7.0.29.8", 1), false},
		{"other-component", strings.Replace(msg, "nextgw", "proxy", 1), false},
		{"other-command", "NSAG 7.0.29.2 执行 docker logs nextgw 报错。", false},
		{"multiple", msg + " kubectl exec proxy 报错。", false},
		{"independent-error", "NSAG 7.0.29.2 docker exec nextgw 正常。另一个命令报错。", false},
	} {
		want, wrongOwner = tc.boundary, tc.name == "wrong-owner"
		receive(t, s, message(tc.name, tc.name, tc.message, 100))
		process(t, s)
		reply := deliver(t, s, "sent")
		require.Equal(t, want && !wrongOwner, reply.Composed, tc.name)
	}
}
