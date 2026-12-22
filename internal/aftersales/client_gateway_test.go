package aftersales_test

import (
	"context"
	"encoding/json"
	"testing"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

// The runtime must not have to guess a gateway query or reuse a citation
// from a previous answer. Only accept the original read during this turn.
func TestPublishedNSAGClientGatewayOriginal(t *testing.T) {
	c := publishedPilot(t)(t)
	turns := fixtureQuestions(t, "SYN-20261220-CLIENT-DNS-001")
	var turn int
	var opened, accepted []string
	c.Observe = func(d a.Diagnostic) {
		switch d.Stage + "/" + d.Outcome {
		case "read_document/ok":
			opened = append(opened, d.Sources...)
		case "guidance/accepted":
			accepted = append(accepted, d.Sources...)
		}
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.False(t, in.Repair)
		var p struct {
			Message  string
			Previous *struct{ Original string } `json:"previous_case"`
			Manual   []struct {
				ID       string `json:"evidence_id"`
				Document string `json:"document_id"`
				Passage  string
			}
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		require.Equal(t, turns[turn], p.Message)
		if turn > 0 {
			require.NotNil(t, p.Previous)
			require.Equal(t, turns[0], p.Previous.Original)
		}
		require.Len(t, p.Manual, 2)
		require.Len(t, opened, 2)
		page := p.Manual[0]
		require.Equal(t, page.Document, p.Manual[1].Document)
		require.Contains(t, page.Passage+p.Manual[1].Passage, "GW_DNS")
		require.Contains(t, p.Manual[1].Passage, "不等于网关自己的 CoreDNS")
		require.NotContains(t, p.Manual[1].Passage, "双机专用地址方案")
		require.NotContains(t, p.Manual[1].Passage, "发布网关自身 DNS 地址的边界")
		require.NotEmpty(t, page.ID)
		require.NotEmpty(t, page.Document)
		for _, term := range []string{"OneConnect", "L3VPN", "CIDR", "下发自定义地址", "实际 DNS", "日常查询失败"} {
			require.Contains(t, page.Passage, term)
		}
		answer := guide(page.ID)
		answer.AnswerItems[0].Text = []string{
			"**只发布 CIDR 资源还不够。** 核对网关 DNS 绑定（需 UDP/TCP 53 服务可用）和授权，检查终端是否收到并应用了同一地址的 DNS 策略，接入后再实际查询。",
			"**先检查终端实际 DNS 和策略应用情况。** 对照同域名的默认查询和指定查询，先不要改本地记录。",
		}[turn]
		return answer, nil
	})
	s := open(t, c)
	for i, text := range turns {
		turn, opened, accepted = i, nil, nil
		receive(t, s, message([]string{"first", "follow"}[i], "one", text, c.Clock().UnixMilli()+int64(i)))
		process(t, s)
		d := deliver(t, s, "sent")
		require.Contains(t, d.Text, "网关DNS使用指南")
		require.Empty(t, d.AtUserIDs)
		require.Len(t, accepted, 1)
		require.Equal(t, opened[0], accepted[0])
		none(t, s)
	}
}

func TestPublishedNSAGClientRejectedDraft(t *testing.T) {
	pilot := publishedPilot(t)
	for _, tc := range []struct {
		scenario string
		drafts   []string
		checks   [][]string
	}{
		{"DNS", []string{
			"**网关 DNS 配置需绑定上游 DNS IP。** 下发同一个上游地址。",
			"**请重新配置网关 DNS。** 绑定上游 DNS IP。",
		}, [][]string{{"CIDR", "策略", "53", "下发自定义地址"}, {"实际 DNS", "默认", "指定", "本地记录"}}},
		{"RESOURCE", []string{"**门户可见，说明策略未下发至客户端。** 请检查客户端资源列表。"},
			[][]string{{"发布给客户端", "策略", "接管", "重装"}}},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			c := pilot(t)
			var turn int
			c.Observe = func(d a.Diagnostic) {
				if d.Stage == "diagnostic_check" || d.Stage == "guidance" {
					t.Logf("review %s %d %s %s", tc.scenario, turn, d.Stage, d.Outcome)
				}
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				require.False(t, in.Repair)
				var p struct {
					Manual []struct {
						ID string `json:"evidence_id"`
					}
				}
				require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
				require.Len(t, p.Manual, 2)
				r := guide(p.Manual[0].ID)
				r.AnswerItems[0].Text = tc.drafts[turn]
				return r, nil
			})
			s := open(t, c)
			for i, text := range fixtureQuestions(t, "SYN-20261220-CLIENT-"+tc.scenario+"-001") {
				turn = i
				receive(t, s, message([]string{"first", "follow"}[i], "one", text, c.Clock().UnixMilli()+int64(i)))
				process(t, s)
				d := deliver(t, s, "sent")
				for _, term := range tc.checks[i] {
					require.Contains(t, d.Text, term)
				}
				require.NotContains(t, d.Text, "绑定上游")
				require.NotContains(t, d.Text, "说明策略未下发")
				require.Empty(t, d.AtUserIDs)
				none(t, s)
			}
		})
	}
}

func TestPublishedNSAGClientResourcePolicy(t *testing.T) {
	c := publishedPilot(t)(t)
	question := fixtureQuestions(t, "SYN-20261220-CLIENT-RESOURCE-001")[0]
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.False(t, in.Repair)
		var p struct {
			Manual []struct {
				ID       string `json:"evidence_id"`
				Document string `json:"document_id"`
				Passage  string
			}
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		require.Len(t, p.Manual, 2)
		first, next := p.Manual[0], p.Manual[1]
		require.NotEmpty(t, first.Document)
		require.Equal(t, first.Document, next.Document)
		require.NotEqual(t, first.ID, next.ID)
		require.Contains(t, first.Passage, "门户和客户端策略")
		require.Contains(t, first.Passage, "发布给客户端")
		require.Contains(t, next.Passage, "PPS 实际返回")
		require.Contains(t, next.Passage, "实际接管")
		answer := guide(first.ID)
		answer.AnswerItems[0].EvidenceIDs = []string{first.ID, next.ID}
		answer.AnswerItems[0].Text = "**先核对客户端发布和策略，不急着重装。** 确认需要 OneConnect 接管后，在目标反向资源编辑页查看“门户和客户端策略 → 发布给客户端”。若已开启但个人策略里没有目标，核对同一用户的授权、PPS 实际返回和命中节点。策略已有时检查客户端实际接管的地址和端口。"
		return answer, nil
	})
	s := open(t, c)
	receive(t, s, message("resource", "one", question, c.Clock().UnixMilli()))
	process(t, s)
	d := deliver(t, s, "sent")
	require.Contains(t, d.Text, "不急着重装")
	require.Contains(t, d.Text, "客户端策略下载失败")
	require.Empty(t, d.AtUserIDs)
	none(t, s)
}
