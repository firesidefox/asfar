package aftersales_test

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPublishedNSAGProbeTargetSwitch(t *testing.T) {
	turns := fixtureQuestions(t, "SYN-20261220-HA-TARGET-001")
	require.Len(t, turns, 2)
	c := publishedPilot(t)(t)
	now := c.Clock()
	c.Clock = func() time.Time { return now }
	var calls int
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.False(t, in.Repair)
		require.Empty(t, in.ThreadID)
		var p struct {
			Message  string
			Site     catalog.Observations       `json:"observations"`
			Target   string                     `json:"probe_target"`
			Probe    map[string]any             `json:"probe_observations"`
			Previous *struct{ Original string } `json:"previous_case"`
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		require.Less(t, calls, len(turns))
		require.Equal(t, turns[calls], p.Message)
		version, query := "7.0.29.1", "主备心跳 IP 互通"
		if calls == 1 {
			version, query = "7.0.29.2", "数据包捕获 网络接口 抓取时间 过滤表达式"
		}
		calls++
		var hits retrieval.Result
		require.NoError(t, json.Unmarshal([]byte(toolResult(t, in, "search_product_knowledge",
			map[string]any{"product_id": "nsag", "query": query})), &hits))
		t.Logf("turn=%d version=%q previous=%t probe=%v target=%s", calls, hits.Version, p.Previous != nil, p.Probe, p.Target)
		assert.Equal(t, version, hits.Version)
		o, err := p.Site.Resolve(catalog.Selection{ProductID: "nsag"})
		assert.NoError(t, err)
		assert.Equal(t, version, o.Version)
		assert.Equal(t, "current", o.Role)
		if calls == 2 {
			if assert.NotNil(t, p.Previous) {
				assert.Equal(t, turns[0], p.Previous.Original)
			}
			assert.Contains(t, p.Target, "目标链路是到业务后端")
			assert.Contains(t, p.Target, "是否发出响应")
			assert.Equal(t, "主机", p.Probe["probe_origin"])
			assert.Equal(t, true, p.Probe["backend_received_request"])
			assert.Equal(t, "主机入口", p.Probe["response_not_seen_at"])
			assert.NotContains(t, p.Probe, "backend_sent_response")
			// A model query about an already named device must not erase
			// the two observations or turn a missing packet into a verdict.
			return ask("affected_object", "请确认是主机还是备机的请求？"), nil
		}
		assert.Contains(t, p.Target, "目标链路是设备间通信")
		require.Nil(t, p.Previous)
		for _, hit := range hits.Evidence {
			if !hit.Readable || hit.Title != "双机切换异常.md" {
				continue
			}
			var page struct {
				Passages []struct {
					ID   string `json:"evidence_id"`
					Text string
				}
			}
			require.NoError(t, json.Unmarshal([]byte(toolResult(t, in, "read_document",
				map[string]any{"product_id": "nsag", "document_id": hit.DocumentID, "start": hit.MatchStart})), &page))
			for _, part := range page.Passages {
				if strings.Contains(part.Text, "心跳 IP 互通") && strings.Contains(part.Text, "对端心跳IP") {
					r := guide(part.ID)
					r.AnswerItems[0].Text = "**先保留两端角色和配置。** 对齐同一时段的心跳告警和主备角色，核对是否两端同时为主。分别核对心跳接口和心跳 IP 互通情况，对照两端的收发记录。"
					return r, nil
				}
			}
		}
		t.Fatal("missing published heartbeat original")
		return codex.Result{}, nil
	})
	s := open(t, c)
	for i, text := range turns {
		now = now.Add(time.Second)
		receive(t, s, message(strconv.Itoa(i), "operator", text, now.UnixMilli()))
		process(t, s)
		reply := deliver(t, s, "sent")
		require.Empty(t, reply.AtUserIDs)
		require.Equal(t, i+1, calls)
		if i == 0 {
			require.True(t, reply.Composed)
			require.Contains(t, reply.Text, "心跳接口")
			require.NotContains(t, reply.Text, "后端")
			continue
		}
		for _, term := range []string{"后端已收到主机的请求", "主机入口未见回包", "后端出口是否发出响应", "只有确认发出"} {
			assert.Contains(t, reply.Text, term)
		}
		for _, term := range []string{"心跳", "7.0.29.1", "升级", "补丁", "主机还是备机", "后端已确认发出响应"} {
			assert.NotContains(t, reply.Text, term)
		}
	}
}
