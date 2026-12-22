package aftersales_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

// The same short publication question produced both a premature promise
// and a generic fallback. A later observation cannot confirm a TLS event.
func TestManagementConsultationBeforeConfiguration(t *testing.T) {
	const route = "远程运维优先受控管理通道，限定来源的内网国密访问再评估反代，见[管理页面作为 L3VPN 资源](vpn.md)。"
	c := setup(t)
	c.ComposeGuidance, c.Timeout = true, time.Minute
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	c.Products = []catalog.Product{{Code: "NSAG", Name: "网关", Enabled: true, Resources: []catalog.Resource{{Kind: "document", Ref: "docs", Purpose: "answer", Scope: catalog.Scope{All: true}}}}}
	c.Groups = map[string][]string{"room": {"nsag"}}
	all := retrieval.Scope{All: true}
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "网关", Enabled: true, Bindings: []retrieval.Binding{{KBID: "docs", Scope: all, Items: []retrieval.Item{{
		ID: "a", Title: "运维", DocumentID: "index", GitPath: "index.md", GitPart: 1, Scope: all, Content: route, Original: route, Revision: "1", Approved: true,
	}}}}}})
	require.NoError(t, err)
	var turn int
	var stages []string
	c.Observe = func(d a.Diagnostic) {
		if turn >= 3 {
			stages = append(stages, d.Stage+"/"+d.Outcome)
		}
	}
	const peer = "从内网访问对端 NSAG 的管理台，管理员使用密码登录。反代前要核对什么？"
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if turn >= 3 && in.Repair {
			require.Contains(t, in.Prompt, "按原认证方式登录")
			r := guide("ev_1")
			r.AnswerItems[0].Text = "**请重复确认。** 管理员用 UKey 还是用口令？"
			return r, nil
		}
		require.False(t, in.Repair)
		var got struct {
			Direction *retrieval.Evidence `json:"management_direction"`
		}
		data := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "远程运维"})
		require.NoError(t, json.Unmarshal([]byte(data), &got))
		require.NotNil(t, got.Direction)
		r := guide(got.Direction.ID)
		if turn >= 3 {
			require.Contains(t, in.Prompt, "管理员用口令。")
			r.AnswerItems[0].Text = "**请先检查。** 口令=Demo123"
			return r, nil
		}
		r.AnswerItems[0].Text = []string{
			"**可以代理发布。** 远程运维优先受控管理通道。做法是新增一个反向代理入口。",
			"**远程运维本机管理台优先评估 L3VPN。** 不要把 60443 管理入口暴露到公网。请观察 UKey 是在登录页出现前要求选择证书，还是进入登录页后才使用？",
			"**打开页面前就弹出证书选择，只说明选证书发生在 TLS 握手阶段。** 远程运维优先受控管理通道。",
		}[turn]
		return r, nil
	})
	s := open(t, c)
	for i, text := range []string{"NSAG 管理端页面能否作为反向代理资源发布出去？", "外地临时维护本机管理台，用 UKey 登录。", "打开页面前就要选证书。"} {
		turn = i
		receive(t, s, message(fmt.Sprint(i), "consult", text, 1001+int64(i)))
		process(t, s)
		d := deliver(t, s, "sent")
		require.Contains(t, d.Text, "L3VPN")
		require.Contains(t, d.Text, "〔nsag · 运维〕")
		switch i {
		case 0:
			for _, term := range []string{"访问来源", "本机", "另一台", "UKey", "公网", "内网"} {
				require.Contains(t, d.Text, term)
			}
			require.NotContains(t, d.Text, "可以代理发布")
			require.NotContains(t, d.Text, "新增")
		case 1:
			require.NotContains(t, d.Text, "60443")
			require.Contains(t, d.Text, "管理员登录")
			require.Contains(t, d.Text, "登录页出现前")
			require.NotContains(t, d.Text, "版本号", "ask for the login observation first")
		case 2:
			require.Contains(t, d.Text, "本机管理台")
			require.Contains(t, d.Text, "是否")
			require.NotContains(t, d.Text, "发生在 TLS")
			require.Contains(t, d.Text, "管理员登录")
			require.NotContains(t, d.Text, "收回临时权限", "the prior delivery already gave the maintenance checklist")
			require.Contains(t, d.Text, "版本号")
		}
	}
	for i, update := range []string{
		"这些终端用原地址都能登录并查看状态，没有国密需求。还得一律走反代吗？换成外地同事临时维护同一台，接入方式怎么选？",
		"原管理入口还没测试登录。改为异地临时维护同一台，怎么选接入方式？",
	} {
		user := fmt.Sprint("intranet", i)
		for j, msg := range []string{peer, update} {
			turn, stages = 3+j, nil
			receive(t, s, message(fmt.Sprint(user, "-", j), user, msg, 1010+int64(j)))
			process(t, s)
			d := deliver(t, s, "sent")
			require.Contains(t, stages, "access_verification/accepted", d.Text)
			require.True(t, d.Composed, d.Text)
			require.Contains(t, d.Text, "〔nsag · 运维〕")
			for _, term := range []string{"UKey", "Demo123", "口令", "本机还是"} {
				require.NotContains(t, d.Text, term)
			}
			if j == 0 {
				for _, term := range []string{"原管理地址", "允许", "只读", "反代"} {
					require.Contains(t, d.Text, term)
				}
				require.NotContains(t, d.Text, "L3VPN")
				continue
			}
			require.Contains(t, stages, "reply_context/continued")
			for _, term := range []string{"内网", "反代", "L3VPN", "时段", "管理员登录", "收回"} {
				require.Contains(t, d.Text, term)
			}
			require.NotContains(t, d.Text, "版本号")
			if i == 0 {
				require.Contains(t, d.Text, "无须统一")
			} else {
				require.Contains(t, d.Text, "先验证")
				require.NotContains(t, d.Text, "已验证")
			}
		}
	}
}

func TestManagementVerificationOpensScopedProcedureAfterVersion(t *testing.T) {
	const first = "外地实施人员临时维护 NSAG 本机管理台，用 UKey 登录，还没发布资源。我去现场先选哪种接入方式，开通后怎样确认能用？内网人员访问另一台管理台也照这个方案吗？"
	const version = "这台 NSAG 当前安装的完整版本号是 7.0.29.2。"
	const route = "远程运维优先受控管理通道，限定来源的内网国密访问再评估反代，见[管理页面作为 L3VPN 资源](vpn.md#管理页面作为-l3vpn-资源)。"
	const tunnel = "远程运维接入（推荐优先）：在登录 OneConnect、建立 L3VPN 后使用原管理地址，把目标 NSAG 的实际管理 IP 和 HTTPS 管理端口作为 **VPN 资源**，按运维用户或组最小范围授权。"
	const verify = "同一台网关回访自身管理地址时，需要核对实际策略、路由、回包、管理监听和来源访问限制。\n\n配置前保留可用的独立管理通道，按最小范围授权，记录本次资源和授权原值。用授权测试账号连接 VPN，打开实际管理地址并验证管理员登录。验证未通过且既有业务未受影响时，按原值恢复本次新增资源或授权。"
	c := setup(t)
	c.ComposeGuidance, c.Timeout = true, time.Minute
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	c.Products = []catalog.Product{{Code: "NSAG", Name: "网关", Enabled: true, Resources: []catalog.Resource{{Kind: "document", Ref: "docs", Purpose: "answer", Scope: catalog.Scope{All: true}}}}}
	c.Groups = map[string][]string{"room": {"nsag"}}
	all := retrieval.Scope{All: true}
	items := []retrieval.Item{{ID: "ref", Title: "运维", DocumentID: "index", GitPath: "index.md", GitPart: 1, Scope: all, Content: route, Original: route, Revision: "1", Approved: true}}
	const auth = "后端 HTTPS 管理端口要求浏览器提交硬件 UKey 证书，而 HTTP 反向代理不能取得 UKey 私钥时，可用普通 TCP 反向代理透传整段 TLS，让浏览器与后端直接完成证书握手。"
	items = append(items, retrieval.Item{ID: "auth", Title: "代理认证边界", DocumentID: "auth", GitPath: "auth.md", GitPart: 1, Scope: all, Content: "检索重叠。" + auth, Original: auth, Revision: "1", Approved: true})
	for i, text := range []string{"## 管理页面作为 L3VPN 资源\n", tunnel, "保留独立管理通道。", verify, "## 无关章节\n"} {
		items = append(items, retrieval.Item{ID: fmt.Sprint(i), Title: "接入手册", DocumentID: "vpn", GitPath: "vpn.md", GitPart: i + 1,
			Original: text, Content: "相邻段落尾行。\n" + text, Revision: "1", Approved: true, Scope: retrieval.Scope{Include: []string{"7.0.29.2"}}})
	}
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "网关", Enabled: true, Bindings: []retrieval.Binding{{KBID: "docs", Scope: all, Items: items}}}})
	require.NoError(t, err)
	var mode string
	const choose = "接着问 NSAG 管理页面反代。假如是外地实施人员临时维护本机管理台，用 UKey 登录，还没发布资源。应该优先用什么接入方式？与给内网访问另一台管理台有何区别？"
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair {
			require.Contains(t, []string{"rejected", "dropped", "assumed"}, mode)
			require.Contains(t, in.Prompt, "管理台只读查询")
			require.NotContains(t, in.Prompt, "实测业务访问")
			r := guide("ev_1")
			if mode == "assumed" {
				r.AnswerItems[0].EvidenceIDs = append(r.AnswerItems[0].EvidenceIDs, "ev_2")
				r.AnswerItems[0].Text = "**通过 OneConnect 建立 L3VPN 后访问原管理地址。** 验证管理员登录。UKey 登录优先评估 TCP 反代。"
				return r, nil
			}
			if mode == "rejected" {
				r.AnswerItems[0].EvidenceIDs = append(r.AnswerItems[0].EvidenceIDs, "ev_2", "ev_3")
			}
			r.AnswerItems[0].Text = "**当前安装版本号是 7.0.29.2。**"
			return r, nil
		}
		var p struct {
			Message  string
			Previous *struct{ Original string } `json:"previous_case"`
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		var got struct {
			retrieval.Result
			Direction      *retrieval.Evidence  `json:"management_direction"`
			Authentication *retrieval.Evidence  `json:"management_authentication"`
			Steps          []retrieval.Evidence `json:"management_procedure"`
		}
		data := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "远程运维 管理页面"})
		require.NoError(t, json.Unmarshal([]byte(data), &got))
		require.NotContains(t, data, "source_revision")
		if p.Message == choose {
			require.NotNil(t, got.Authentication)
			require.Equal(t, auth, got.Authentication.Excerpt)
			require.Equal(t, "all", got.Authentication.ApplicableTo)
			require.Regexp(t, "^ev_[0-9]{15}$", got.Authentication.ID)
			require.NotEqual(t, got.Direction.ID, got.Authentication.ID)
			if mode == "choose-route-only" {
				r := ask("version", "请补充这台 NSAG 当前安装的完整版本号。")
				r.AnswerItems = append(r.AnswerItems, codex.AnswerItem{Kind: "guidance", Text: "请直接发布。", EvidenceIDs: []string{got.Direction.ID}})
				return r, nil
			}
		} else {
			require.Nil(t, got.Authentication)
		}
		if p.Message == first || p.Message == choose {
			require.NotContains(t, data, "接入手册")
			require.Empty(t, got.Steps)
			require.NotEmpty(t, got.Evidence)
			require.NotNil(t, got.Direction)
			require.Equal(t, got.Evidence[0].ID, got.Direction.ID)
			require.Equal(t, "all", got.Direction.ApplicableTo)
			require.Contains(t, got.Direction.Excerpt, "远程运维优先受控管理通道")
			if mode != "guidance" {
				if mode == "mixed" || mode == "reversed" {
					r := ask("version", "请补充这台 NSAG 当前安装的完整版本号。")
					part := codex.AnswerItem{Kind: "guidance", Text: "请打开远程维护菜单，直接发布到公网。", EvidenceIDs: []string{got.Direction.ID}}
					if mode == "mixed" {
						r.AnswerItems = append(r.AnswerItems, part)
					} else {
						r.AnswerItems = append([]codex.AnswerItem{part}, r.AnswerItems...)
					}
					return r, nil
				}
				if mode == "opened" {
					raw := toolResult(t, in, "read_document", map[string]any{"product_id": "nsag", "document_id": got.Evidence[0].DocumentID, "start": got.Evidence[0].MatchStart})
					require.Contains(t, raw, "远程运维优先受控管理通道")
				}
				return ask("version", "请补充这台 NSAG 当前安装的完整版本号，用于确认远程维护菜单的准确路径。"), nil
			}
			r := guide(got.Evidence[0].ID)
			r.AnswerItems[0].Text = "**远程运维优先受控管理通道。**\n\n版本未确认，请勿照搬配置。UKey 在打开页面前就要选证书，还是进入登录页后才使用？"
			return r, nil
		}
		require.NotNil(t, p.Previous)
		require.Nil(t, got.Direction)
		require.Equal(t, first, p.Previous.Original)
		require.Equal(t, "7.0.29.2", got.Version)
		require.Len(t, got.Steps, 2)
		for i, want := range []string{tunnel, verify} {
			section := got.Steps[i]
			require.Equal(t, want, section.Excerpt)
			require.Equal(t, "7.0.29.2", section.ApplicableTo)
			require.Equal(t, "vpn", section.DocumentID)
			require.Regexp(t, "^ev_[0-9]{15}$", section.ID)
		}
		r := guide(got.Steps[0].ID)
		if mode == "overlap" {
			var again retrieval.Result
			data := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "验证管理员登录 按原值恢复本次新增资源或授权"})
			require.NoError(t, json.Unmarshal([]byte(data), &again))
			var found bool
			for _, e := range again.Evidence {
				if e.DocumentID == got.Steps[1].DocumentID && e.MatchStart == got.Steps[1].MatchStart {
					found = true
					require.Equal(t, got.Steps[1].Excerpt, e.Excerpt)
					require.Equal(t, got.Steps[1].ID, e.ID)
				}
			}
			require.True(t, found)
		}
		r.AnswerItems[0].EvidenceIDs = append(r.AnswerItems[0].EvidenceIDs, got.Steps[1].ID)
		r.AnswerItems[0].Text = "**通过 OneConnect 建立 L3VPN 后访问原管理地址。**\n\n核对策略、路由和回程，验证管理员登录。验证未通过且既有业务未受影响时，按原值恢复本次新增资源或授权。"
		if mode == "omitted" || mode == "route-only" {
			r.AnswerItems[0].Text = "**通过 OneConnect 建立 L3VPN 后访问原管理地址。**\n\n核对管理员登录结果，按运维用户或组最小范围授权。"
			if mode == "route-only" {
				r.AnswerItems[0].EvidenceIDs = r.AnswerItems[0].EvidenceIDs[:1]
			}
		}
		if mode == "rejected" || mode == "dropped" {
			// The group trace also included the intervening passage.
			var page struct {
				Passages []struct {
					ID string `json:"evidence_id"`
				}
			}
			raw := toolResult(t, in, "read_document", map[string]any{"product_id": "nsag", "document_id": got.Steps[0].DocumentID, "start": 2})
			require.NoError(t, json.Unmarshal([]byte(raw), &page))
			require.GreaterOrEqual(t, len(page.Passages), 3)
			r.AnswerItems[0].EvidenceIDs = []string{got.Steps[0].ID, page.Passages[1].ID, got.Steps[1].ID}
			r.AnswerItems[0].Text = "**请核对口令=sample-value。**"
		}
		if mode == "assumed" {
			r.AnswerItems[0].Text += "请同时实测业务访问。"
		}
		return r, nil
	})
	s := open(t, c)
	for _, mode = range []string{"guidance", "opened", "clarify", "mixed", "reversed", "dropped", "rejected", "omitted", "route-only", "overlap", "assumed", "choose", "choose-route-only"} {
		initial := first
		if strings.HasPrefix(mode, "choose") {
			initial = choose
		}
		for i, text := range []string{initial, version} {
			receive(t, s, message(mode+fmt.Sprint(i), mode, text, 1001+int64(i)))
			process(t, s)
			d := deliver(t, s, "sent")
			if i == 0 {
				if initial == choose {
					require.Contains(t, d.Text, "L3VPN")
					require.Contains(t, d.Text, "UKey")
					require.Contains(t, d.Text, "登录页出现前")
					require.NotContains(t, d.Text, "版本号")
					local, peer, ok := strings.Cut(d.Text, "内网访问另一台管理台")
					require.True(t, ok, d.Text)
					require.Contains(t, local, "用原 UKey 实测管理员登录")
					require.Contains(t, peer, "限定来源")
					require.Contains(t, peer, "国密")
					require.NotContains(t, peer, "需用原 UKey")
					if mode == "choose" {
						require.Contains(t, d.Text, "客户端证书")
						require.Contains(t, d.Text, "代理认证边界")
					} else {
						require.NotContains(t, d.Text, "代理认证边界")
						require.NotContains(t, d.Text, "透传")
					}
					break
				}
				require.Contains(t, d.Text, "请补充这台 NSAG 当前安装的完整版本号。")
				require.NotContains(t, d.Text, "远程维护菜单")
				if mode != "guidance" {
					for _, term := range []string{"受控管理通道", "L3VPN", "管理员登录", "内网", "独立管理通道", "运维"} {
						require.Contains(t, d.Text, term)
					}
					require.NotContains(t, d.Text, "原管理地址")
				}
			} else if mode == "route-only" || mode == "omitted" {
				require.Contains(t, d.Text, "原管理地址")
				if mode == "omitted" {
					require.Contains(t, d.Text, "回程")
					require.Contains(t, d.Text, "管理监听")
				} else {
					require.NotContains(t, d.Text, "回程")
				}
			} else if mode == "dropped" {
				require.NotContains(t, d.Text, "按原值恢复")
			} else {
				if mode == "rejected" || mode == "assumed" {
					require.NotContains(t, d.Text, "TCP 反代")
					require.NotContains(t, d.Text, "实测业务访问")
					for _, term := range []string{"独立管理通道", "原值", "OneConnect", "原管理地址", "UKey", "管理员登录", "回程", "监听", "既有业务未受影响", "收回临时权限"} {
						require.Contains(t, d.Text, term)
					}
					require.NotContains(t, d.Text, "sample-value")
					require.NotContains(t, d.Text, "当前安装版本号是")
				}
				require.Contains(t, d.Text, "按原值恢复本次新增资源或授权")
				require.Contains(t, d.Text, "接入手册")
				require.Equal(t, 1, strings.Count(d.Text, "回程"))
				require.NotContains(t, d.Text, "请补充")
			}
		}
	}
}

func TestManagementVersionAfterDeliveredGuidance(t *testing.T) {
	const original = "NSAG 管理台反代，异地临时维护本机管理台，用 UKey 登录。"
	const stage = "打开页面前就要选证书。"
	const route = "远程运维优先受控管理通道。"
	const versioned = "建立 L3VPN 后使用原管理地址，再用管理员 UKey 实测登录。"
	const request = "请补充这台 NSAG 当前安装的完整版本号。"
	c := setup(t)
	c.ComposeGuidance = true
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	c.Timeout = time.Minute
	c.Products = []catalog.Product{{Code: "NSAG", Name: "网关", Enabled: true, Resources: []catalog.Resource{{Kind: "document", Ref: "docs", Purpose: "answer", Scope: catalog.Scope{All: true}}}}}
	c.Groups = map[string][]string{"room": {"nsag"}}
	all := retrieval.Scope{All: true}
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "网关", Enabled: true, Bindings: []retrieval.Binding{{KBID: "docs", Scope: all, Items: []retrieval.Item{
		{ID: "a", Title: "运维。" + request, Content: route, Original: route, DocumentID: "generic", GitPath: "ops.md", Revision: "1", Approved: true, Scope: all},
		{ID: "b", Title: "接入", Content: versioned, Original: versioned, DocumentID: "specific", GitPath: "access.md", Revision: "1", Approved: true, Scope: retrieval.Scope{Include: []string{"7.0.29.2"}}},
	}}}}})
	require.NoError(t, err)
	var prompt string
	var keep bool
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.False(t, in.Repair)
		require.Empty(t, in.ThreadID)
		var p struct {
			Message      string
			Ref          string `json:"message_ref"`
			Observations catalog.Observations
			Previous     *struct {
				Original string
				Answers  []string
			} `json:"previous_case"`
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		search := func(q string) retrieval.Result {
			var found retrieval.Result
			raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": q})
			require.NoError(t, json.Unmarshal([]byte(raw), &found))
			return found
		}
		if p.Message == original || p.Message == stage {
			require.Len(t, p.Observations, 1)
			require.Empty(t, p.Observations[0].Version)
			for _, e := range search(versioned).Evidence {
				require.NotEqual(t, "specific", e.DocumentID)
			}
			hits := search(route).Evidence
			require.NotEmpty(t, hits)
			r := guide(hits[0].ID)
			r.AnswerItems[0].Text = "**" + route + "** 请确认 UKey 是打开页面前选证书，还是在登录页签名？"
			if p.Message == stage {
				require.NotNil(t, p.Previous)
				require.Equal(t, original, p.Previous.Original)
				r.AnswerItems[0].Text = "**" + route + "** " + prompt
			}
			return r, nil
		}
		if !keep {
			require.Nil(t, p.Previous, prompt+" / "+p.Message)
			if p.Message == "7.0.29.2" {
				require.Empty(t, p.Observations)
			}
			return ask("purpose", "请确认本次需要排查的问题。"), nil
		}
		require.NotNil(t, p.Previous, "the version is a reply to the delivered management question")
		require.Equal(t, original, p.Previous.Original)
		require.Equal(t, []string{stage}, p.Previous.Answers)
		require.Len(t, p.Observations, 1)
		o := p.Observations[0]
		require.Equal(t, "7.0.29.2", o.Version)
		require.Equal(t, "current", o.Role)
		require.Equal(t, p.Ref, o.Source)
		require.Equal(t, "nsag-1", o.ObjectRef)
		for _, e := range search(versioned).Evidence {
			if e.DocumentID == "specific" {
				require.Equal(t, "7.0.29.2", e.ApplicableTo)
				r := guide(e.ID)
				r.AnswerItems[0].Text = "**" + versioned + "**"
				return r, nil
			}
		}
		t.Fatal("version-specific passage unavailable after replying with installed version")
		return codex.Result{}, nil
	})
	s := open(t, c)
	for _, tc := range []struct {
		id, question, reply, status string
		keep                        bool
	}{
		{"bare", request, "7.0.29.2", "sent", true},
		{"named", request, "NSAG 7.0.29.2", "sent", true},
		{"installed", request, "这台 NSAG 当前安装的完整版本号是 7.0.29.2。", "sent", true},
		{"installedOther", request, "另一台 NSAG 当前安装的完整版本号是 7.0.29.2。", "sent", false},
		{"installedTarget", request, "这台 NSAG 计划安装的完整版本号是 7.0.29.2。", "sent", false},
		{"installedQuestion", request, "这台 NSAG 当前安装的完整版本号是 7.0.29.2 吗？", "sent", false},
		{"unconfirmed", request, "7.0.29.2", "unknown", false},
		{"citation", "请确认登录时间。", "7.0.29.2", "sent", false},
		{"statement", "运维人员已确认当前安装的完整版本号。", "7.0.29.2", "sent", false},
		{"target", request, "NSAG 目标版本 7.0.29.2", "sent", false},
		{"primary", request, "NSAG 主机 7.0.29.2", "sent", false},
		{"standby", request, "NSAG 备机 7.0.29.2", "sent", false},
		{"series", request, "7.0", "sent", false},
		{"address", request, "10.0.1.2", "sent", false},
		{"two", request, "7.0.29.2 和 7.0.21.27", "sent", false},
		{"multipleRequests", request + "请同时提供另一台网关的版本号。", "7.0.29.2", "sent", false},
	} {
		prompt, keep = tc.question, tc.keep
		for i, text := range []string{original, stage, tc.reply} {
			receive(t, s, message(tc.id+text, tc.id, text, 1001+int64(i)))
			process(t, s)
			status := "sent"
			if i == 1 {
				status = tc.status
			}
			d := deliver(t, s, status)
			require.Equal(t, i != 2 || tc.keep, d.Composed, tc.id)
			if d.Composed {
				require.Contains(t, d.Text, []string{"选证书", tc.question, versioned}[i])
			}
		}
	}
}
