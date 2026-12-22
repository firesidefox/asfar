package aftersales_test

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/clientkb"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

type crowdedClientKB struct{ testClientKB }

func (crowdedClientKB) Search(_ context.Context, product, _ string, limit int) ([]clientkb.Hit, error) {
	hits := make([]clientkb.Hit, limit)
	for i := range hits {
		hits[i] = clientkb.Hit{ID: strconv.Itoa(i), Product: product, MatchStart: 1, Kind: "card"}
	}
	switch product {
	case "sslclient", "oneconnect":
		hits[limit-1] = clientkb.Hit{ID: "manual", Product: product, Kind: "support", MatchStart: 3, Answerable: true}
	case "sslproxy":
		hits[1] = clientkb.Hit{ID: "manual", Product: product, Kind: "support", MatchStart: 3, Answerable: true}
	case "scp":
		return hits[:1], nil
	}
	return hits, nil
}

func TestClientComparisonRetainsEachScopedPage(t *testing.T) {
	c := scopedClient(t)
	c.ClientKnowledge = crowdedClientKB{}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		raw := toolResult(t, in, "search_client_knowledge", map[string]any{"product_id": "nsag", "query": "连接 状态"})
		var hits []clientkb.Hit
		require.NoError(t, json.Unmarshal([]byte(raw), &hits))
		var order []string
		for _, h := range hits {
			order = append(order, h.Product+"/"+h.ID)
		}
		require.Equal(t, []string{"oneconnect/0", "sslclient/0", "sslproxy/0", "scp/0", "oneconnect/1", "sslclient/manual", "sslproxy/manual", "oneconnect/manual"}, order)
		for _, client := range []string{"oneconnect", "sslclient", "sslproxy"} {
			args := map[string]any{"product_id": "nsag", "client": client, "id": "manual", "start": 3}
			require.Contains(t, toolResult(t, in, "read_client_document", args), "evidence_id")
		}
		// The hidden card and a manual for a client with only leads
		// must not have received a grant.
		for _, pair := range [][2]string{{"oneconnect", "2"}, {"sslclient", "1"}, {"scp", "manual"}} {
			require.Equal(t, "error", toolResult(t, in, "read_client_document", map[string]any{"product_id": "nsag", "client": pair[0], "id": pair[1]}))
		}
		return ask("purpose", "请提供现场平台。"), nil
	})
	s := open(t, c)
	receive(t, s, message("compare", "one", "NSAG 7.0.29.2，OneConnect、SSLClient、SSLProxy、SCP 连接异常。现场怎么查？", 100))
	process(t, s)
}

func TestPublishedNSAGClientSearchWindow(t *testing.T) {
	path := os.Getenv("WEKNORA_CLIENTKB_TEST_DB")
	if path == "" {
		t.Skip("set WEKNORA_CLIENTKB_TEST_DB to compare client results")
	}
	kb, err := clientkb.Open(path)
	require.NoError(t, err)
	defer kb.Close()
	c := publishedPilot(t)(t)
	c.ClientKnowledge = kb
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		for _, query := range []string{"认证 失败", "连接 失败", "启动 失败"} {
			raw := toolResult(t, in, "search_client_knowledge", map[string]any{"product_id": "nsag", "query": query})
			var hits []clientkb.Hit
			require.NoError(t, json.Unmarshal([]byte(raw), &hits))
			require.LessOrEqual(t, len(hits), 8)
			opened := map[string]bool{}
			for _, h := range hits {
				if !h.Answerable || h.MatchStart == 0 || opened[h.Product] {
					continue
				}
				var page struct {
					ID   string `json:"evidence_id"`
					Page clientkb.Page
				}
				raw := toolResult(t, in, "read_client_document", map[string]any{"product_id": "nsag", "client": h.Product, "id": h.ID, "start": h.MatchStart})
				require.NoError(t, json.Unmarshal([]byte(raw), &page))
				require.Equal(t, h.Product, page.Page.Product)
				require.NotEmpty(t, page.ID)
				require.NotEmpty(t, page.Page.Text)
				opened[h.Product] = true
			}
			require.Equal(t, map[string]bool{"oneconnect": true, "sslclient": true}, opened, query)
		}
		return ask("purpose", "请提供现场平台。"), nil
	})
	s := open(t, c)
	receive(t, s, message("compare", "one", "NSAG 7.0.29.2，OneConnect 和 SSLClient 都连接不上。现场怎么查？", c.Clock().UnixMilli()))
	process(t, s)
}

func comparisonPages(t *testing.T, in codex.Input, query string, titles map[string]string) map[string]string {
	t.Helper()
	raw := toolResult(t, in, "search_client_knowledge", map[string]any{"product_id": "nsag", "query": query})
	var hits []clientkb.Hit
	require.NoError(t, json.Unmarshal([]byte(raw), &hits))
	require.LessOrEqual(t, len(hits), 8)
	ids := map[string]string{}
	for _, h := range hits {
		title, ok := titles[h.Product]
		require.True(t, ok, h.Product)
		if !h.Answerable || h.Title != title || ids[h.Product] != "" {
			continue
		}
		result := toolResult(t, in, "read_client_document", map[string]any{"product_id": "nsag", "client": h.Product, "id": h.ID, "start": max(1, h.MatchStart)})
		var read struct {
			Evidence string `json:"evidence_id"`
			Page     clientkb.Page
		}
		require.NoError(t, json.Unmarshal([]byte(result), &read))
		require.NotEmpty(t, read.Evidence)
		require.Equal(t, h.Product, read.Page.Product)
		require.Contains(t, read.Page.Text, query)
		ids[h.Product] = read.Evidence
	}
	if len(ids) != len(titles) {
		for _, h := range hits {
			t.Log(h.Product, h.Title, h.MatchStart)
		}
		t.Fatalf("opened %d/%d client documents", len(ids), len(titles))
	}
	return ids
}

func TestClientComparisonKeepsEvidenceSeparate(t *testing.T) {
	c := scopedClient(t)
	const first = "**OneConnect** 先检查客户端的实际连接状态。"
	const second = "**SSL Client** 先检查客户端的实际连接状态。"
	var mode string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair {
			return codex.Result{}, codex.ErrResult
		}
		ids := comparisonPages(t, in, "连接", map[string]string{"oneconnect": "", "sslclient": ""})
		r := guide(ids["oneconnect"])
		r.AnswerItems[0].Text = first
		r.AnswerItems = append(r.AnswerItems, codex.AnswerItem{Kind: "guidance", Text: second, EvidenceIDs: []string{ids["sslclient"]}})
		x, y := &r.AnswerItems[0], &r.AnswerItems[1]
		switch mode {
		case "swapped":
			x.EvidenceIDs, y.EvidenceIDs = y.EvidenceIDs, x.EvidenceIDs
		case "single":
			r.AnswerItems = r.AnswerItems[:1]
		case "duplicate":
			*y = *x
		case "mixed":
			x.EvidenceIDs = append(x.EvidenceIDs, y.EvidenceIDs...)
		case "third":
			y.Text += "也适用于 SSLProxy。"
		case "inference":
			y.Text += "连接失败是由于后端拒绝。请重启服务。"
		case "wrong_scope":
			y.Text = "**SSLClient** 先检查客户端的实际连接状态，按前者的步骤操作。"
		case "reverse":
			*x, *y = *y, *x
		case "field":
			x.Text += "按 LogFileName 找主日志。"
		case "borrow":
			y.Text += "按上一段操作。"
		}
		return r, nil
	})
	s := open(t, c)
	for _, m := range []string{"valid", "swapped", "single", "duplicate", "mixed", "third", "inference", "wrong_scope", "reverse", "field", "borrow"} {
		mode = m
		receive(t, s, message(m, m, "NSAG 7.0.29.2，OneConnect 和 SSLClient 分别怎么核对连接状态？", 100))
		process(t, s)
		d := deliver(t, s, "sent")
		require.Empty(t, d.AtUserIDs)
		if m == "valid" || m == "reverse" {
			require.Equal(t, first+"\n\n"+second+"〔nsag · oneconnect · 客户端现场检查、sslclient · 客户端现场检查〕", d.Text)
			require.True(t, d.Composed)
		} else {
			require.NotContains(t, d.Text, first, m)
			require.NotContains(t, d.Text, "实际连接状态", m)
		}
	}
}

func TestPublishedNSAGClientComparisons(t *testing.T) {
	path := os.Getenv("WEKNORA_CLIENTKB_TEST_DB")
	if path == "" {
		t.Skip("set WEKNORA_CLIENTKB_TEST_DB to inspect client pages")
	}
	pilot := publishedPilot(t)
	kb, err := clientkb.Open(path)
	require.NoError(t, err)
	defer kb.Close()
	for _, name := range []string{"COMPARE", "IDENTITY", "COMPARE-CHECK", "COMPARE-ASK"} {
		t.Run(name, func(t *testing.T) {
			c := pilot(t)
			c.ClientKnowledge = kb
			var opened, accepted []string
			c.Observe = func(d a.Diagnostic) {
				if d.Stage == "guidance" || d.Stage == "claim_check" {
					t.Log(d.Stage, d.Outcome, len(d.Sources))
				}
				switch d.Stage + "/" + d.Outcome {
				case "client_read/ok":
					opened = append(opened, d.Sources...)
				case "guidance/accepted", "client_identity/accepted", "client_checklist/accepted":
					require.Equal(t, name == "COMPARE-CHECK", d.Stage == "client_checklist")
					accepted = append(accepted, d.Sources...)
				}
			}
			const one = "**OneConnect** 若是 Windows 或 Linux 桌面包，记录平台、客户端实际版本、连接目标、时间和准确提示，对照同一时段运行日志。若已连接但个别资源不可用，另查原应用目标、访问错误及已有策略或转发记录。"
			const ssl = "**SSLClient** 单独记录客户端平台、版本、连接时间及状态。若是 Windows 包，对照主日志和配置中的目标、端口。已连上仍应验证原应用的实际访问结果。网关版本 7.0.29.2 另记。"
			const matrix = "产品发行平台与对接服务端矩阵"
			const relation = "仅有 GCH 字样时结合上下文；TBSG GCH 保留 TBSG 身份，不能自动变成标准 SSLProxy。"
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				require.False(t, in.Repair)
				if name == "IDENTITY" {
					t.Error("verified identity must come from the delivered client's matrix")
					ids := comparisonPages(t, in, "GCH 与产品身份", map[string]string{"tbsg": matrix, "sslproxy": matrix})
					r := guide(ids["sslproxy"])
					r.AnswerItems[0].Text = "**请直接按标准 SSLProxy 记录。** " + relation
					return r, nil
				}
				var prompt struct {
					Manual []struct {
						ID             string `json:"evidence_id"`
						Title, Passage string
					}
				}
				require.NoError(t, json.Unmarshal([]byte(in.Prompt), &prompt))
				require.Len(t, prompt.Manual, 2)
				for _, page := range prompt.Manual {
					t.Log(page.Title)
					require.Contains(t, page.Passage, "连接状态")
					require.NotEmpty(t, page.ID)
				}
				r := guide(prompt.Manual[0].ID)
				if name == "COMPARE-ASK" {
					r.AnswerItems[0].Text = one
					r.AnswerItems = append(r.AnswerItems, ask("purpose", "现场两台终端各自使用什么操作系统？").AnswerItems[0])
					return r, nil
				}
				if name == "COMPARE-CHECK" {
					r.AnswerItems[0].Text = "**两端通用同一流程。** 已验证业务全部恢复。"
					return r, nil
				}
				r.AnswerItems[0].Text = one
				r.AnswerItems = append(r.AnswerItems, codex.AnswerItem{Kind: "guidance", Text: ssl, EvidenceIDs: []string{prompt.Manual[1].ID}})
				return r, nil
			})
			s := open(t, c)
			topic, _, _ := strings.Cut(name, "-")
			q := fixtureQuestions(t, "SYN-20261220-CLIENT-"+topic+"-001")[0]
			receive(t, s, message("q", "one", q, c.Clock().UnixMilli()))
			process(t, s)
			d := deliver(t, s, "sent")
			if name == "COMPARE-ASK" {
				require.Contains(t, d.Text, "现场两台终端各自使用什么操作系统")
				require.False(t, d.Composed)
				require.Empty(t, d.AtUserIDs)
				require.Empty(t, accepted)
				return
			}
			require.True(t, d.Composed, d.Text)
			require.Empty(t, d.AtUserIDs)
			require.Equal(t, 1, strings.Count(d.Text, "〔"))
			for _, ref := range accepted {
				require.True(t, slices.Contains(opened, ref))
			}
			if name == "IDENTITY" {
				require.Len(t, opened, 1)
				require.Len(t, accepted, 1)
				require.Contains(t, d.Text, relation)
				require.NotContains(t, d.Text, "请直接按")
				require.Contains(t, d.Text, "实际交付包")
				require.Contains(t, d.Text, "〔nsag · tbsg · "+matrix+"〕")
			} else if name == "COMPARE-CHECK" {
				require.Len(t, opened, 2)
				require.Equal(t, opened, accepted)
				require.NotContains(t, d.Text, "已验证业务")
				text, source, _ := strings.Cut(d.Text, "〔")
				require.Equal(t, "nsag · oneconnect · Windows与Linux运行日志、sslclient · Windows日志与组件证据〕", source)
				parts := strings.Split(text, "**SSLClient")
				require.Len(t, parts, 2)
				for _, term := range []string{"**OneConnect", "Windows", "Linux", "准确提示", "原应用目标", "转发记录"} {
					require.Contains(t, parts[0], term)
				}
				for _, term := range []string{"Windows", "主日志", "实际目标和端口", "连接动作时间", "原应用目标", "访问时间", "网关版本", "客户端版本"} {
					require.Contains(t, parts[1], term)
				}
				require.NotContains(t, parts[1], "Linux")
			} else {
				require.Len(t, opened, 2)
				require.Equal(t, opened, accepted)
				require.Equal(t, one+"\n\n"+ssl+"〔nsag · oneconnect · Windows与Linux运行日志、sslclient · Windows日志与组件证据〕", d.Text)
			}
		})
	}
}
