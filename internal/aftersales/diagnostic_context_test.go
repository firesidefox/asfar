package aftersales_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestDiagnosticFallbackContext(t *testing.T) {
	c := probePublication(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	c.Groups = map[string][]string{"room": {"nsag"}}
	all := catalog.Scope{All: true}
	doc := func(id, body string) retrieval.Item {
		return retrieval.Item{ID: id, Kind: "document", DocumentID: id, GitPath: id + ".md", GitPart: 1,
			Title: id, Content: body, Original: body, Approved: true, Scope: all, Revision: "1"}
	}
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []retrieval.Binding{
		{KBID: "kb", Scope: all, Items: []retrieval.Item{
			doc("spa", "SPA telnet TCP 真实业务访问 放行名单 在线终端"),
			doc("cert", "SM2 站点证书 RSA 国密 浏览器 国密模式 前端 SSL 签名/加密"),
			doc("load", "集群自负载 负载状态 转发地址 连接数 包数 计数 同一请求"),
		}},
	}}})
	require.NoError(t, err)
	type prompt struct {
		Message string
		Manual  []struct {
			ID string `json:"evidence_id"`
		}
		Previous *struct{ Original string } `json:"previous_case"`
		Last     string                     `json:"last_delivered_reply"`
		Site     catalog.Observations       `json:"observations"`
		Ref      string                     `json:"message_ref"`
	}
	var first bool
	var id string
	var follow codex.Input
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair {
			return codex.Result{}, codex.ErrResult
		}
		if first {
			var p prompt
			require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
			require.Len(t, p.Manual, 1)
			id = p.Manual[0].ID
			require.NotEmpty(t, id)
			r := guide(id)
			r.AnswerItems[0].Text = "**未核实的草稿。** 建议切换主备。"
			return r, nil
		}
		follow = in
		return ask("fault_time", "请问发生时间？"), nil
	})
	s := open(t, c)
	spa := fixtureQuestions(t, "SYN-20261218-SPA-ACCEPTANCE-001")
	cert := fixtureQuestions(t, "SYN-20261218-SM2-HANDSHAKE-001")
	load := fixtureQuestions(t, "SYN-20261218-SELFLOAD-STATUS-001")
	for _, tc := range []struct {
		name, original, reply string
		continued             bool
	}{
		{"spa", spa[0], spa[1], true},
		{"cert", cert[0], cert[1], true},
		{"load", load[0], load[1], true},
		{"same_release", "NSAG 7.0.29.2 " + spa[0], "NSAG 7.0.29.2 " + spa[1], true},
		{"new_topic", spa[0], "新问题，" + spa[1], false},
		{"other_topic", spa[0], cert[1], false},
		{"other_product", spa[0], "AISG " + spa[1], false},
		{"other_device", spa[0], "另一台设备，" + spa[1], false},
		{"different_node", spa[0], "备机，" + spa[1], false},
		{"other_release", "NSAG 7.0.29.2 " + spa[0], "NSAG 7.0.28.2 " + spa[1], false},
		{"mixed_release", "NSAG 7.0.29.2 " + spa[0], "NSAG 7.0.29.2 和 7.0.28.2，" + spa[1], false},
		{"missing_release", "NSAG 7.0.29.2 " + spa[0], "NSAG " + spa[1], false},
		{"unbound_release", spa[0], "7.0.28.2 " + spa[1], false},
		{"handoff", spa[0], spa[1] + "请转研发。", false},
		{"repeat_request", spa[0], "重复刚才的步骤", false},
		{"repeated", spa[0], spa[0], false},
		{"incomplete", spa[0], "接着问，还没有效果，下一步呢？", false},
		{"reset", spa[0], spa[1], false},
		{"unknown", spa[0], spa[1], false},
		{"failed", spa[0], spa[1], false},
		{"expired", spa[0], spa[1], false},
		{"other_user", spa[0], spa[1], false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first, follow = true, codex.Input{}
			receive(t, s, message(tc.name+"-q", tc.name, tc.original, 900))
			process(t, s)
			status := "sent"
			if tc.name == "unknown" || tc.name == "failed" {
				status = tc.name
			}
			d := deliver(t, s, status)
			require.False(t, d.Composed)
			require.Contains(t, d.Text, "保留当前配置")
			first = false
			m := message(tc.name+"-a", tc.name, tc.reply, 1100)
			switch tc.name {
			case "reset":
				receive(t, s, message("reset", tc.name, "/new", 1050))
				deliver(t, s, "sent")
			case "expired":
				m.CreatedAt += 600000
			case "other_user":
				m.UserID = "another"
			}
			receive(t, s, m)
			process(t, s)
			require.Empty(t, deliver(t, s, "sent").AtUserIDs)
			require.Empty(t, follow.ThreadID)
			require.NotContains(t, follow.Prompt, "未核实的草稿")
			require.NotContains(t, follow.Prompt, id)
			var p prompt
			require.NoError(t, json.Unmarshal([]byte(follow.Prompt), &p))
			require.Equal(t, tc.reply, p.Message)
			require.Empty(t, p.Last)
			for _, o := range p.Site {
				require.Equal(t, p.Ref, o.Source)
				require.Equal(t, m.CreatedAt, o.At)
			}
			if tc.continued {
				require.NotNil(t, p.Previous)
				require.Equal(t, tc.original, p.Previous.Original)
				require.Len(t, p.Manual, 1)
			} else {
				require.Nil(t, p.Previous)
			}
		})
	}
}
