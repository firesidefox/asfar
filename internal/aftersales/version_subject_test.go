package aftersales_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

// A version number alone belongs to the subject of the delivered question.
// It must not silently replace the only gateway in the conversation.
func TestVersionAnswerSubject(t *testing.T) {
	c := setup(t)
	c.Products, c.ComposeGuidance = pair(t), true
	c.Knowledge = fixture(t)
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "manual", Purpose: "answer", Scope: catalog.Scope{All: true}}}
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	for _, tc := range []struct {
		name, original, question, reply string
		bind                            bool
	}{
		{"client", "NSAG 7.0.29.2 build v8，OneConnect 登录失败。", "请提供 OneConnect 客户端版本号。", "4.1.2", false},
		{"named-client", "NSAG 7.0.29.2，OneConnect 登录失败。", "请提供 OneConnect 的版本号。", "4.1.2", false},
		{"other-product", "NSAG 7.0.29.2 如何配置证书？", "请补充 CA 的当前版本号。", "5.1.0", false},
		{"unregistered-ca", "NSAG 如何排查证书登录？", "请补充 CA 的当前版本号。", "7.0.29.2", false},
		{"target", "NSAG 7.0.29.2 如何升级？", "计划升级到的目标版本是多少？", "7.0.30.1", false},
		{"previous", "NSAG 7.0.29.2 登录异常。", "升级前是什么版本？", "7.0.29.1", false},
		{"peer", "NSAG 主机 7.0.29.2", "备机是什么版本？", "7.0.29.1", false},
		{"peer-reversed", "NSAG 备机 7.0.29.1", "主机是什么版本？", "7.0.29.2", false},
		{"unconfirmed", "NSAG 和 OneConnect 如何联调？", "客户端版本号是多少？", "7.0.29.2", false},
		{"single", "NSAG 7.0 怎么处理？", "请补充安装的完整版本号。", "7.0.29.2", true},
		{"same-standby", "NSAG 备机登录失败。", "备机是什么版本？", "7.0.29.2", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := c
			if tc.name == "unregistered-ca" {
				c.Products = c.Products[:1]
			}
			var before, after catalog.Observations
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				var p struct {
					Message      string
					Observations catalog.Observations
					Previous     *struct {
						Original string
						Question *codex.AnswerItem `json:"pending_question"`
					} `json:"previous_case"`
				}
				require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
				if p.Message == tc.original {
					before = p.Observations
					require.Len(t, before, 1)
					return ask("version", tc.question), nil
				}
				require.NotNil(t, p.Previous)
				require.Equal(t, tc.original, p.Previous.Original)
				require.NotNil(t, p.Previous.Question)
				require.Equal(t, tc.question, p.Previous.Question.Question)
				after = p.Observations
				want := before[0].Version
				if tc.bind {
					want = tc.reply
				}
				var hits retrieval.Result
				data := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "诊断日志"})
				require.NoError(t, json.Unmarshal([]byte(data), &hits), data)
				require.Equal(t, want, hits.Version)
				if !tc.bind {
					require.Equal(t, "error", toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "诊断日志", "version": tc.reply}))
				}
				return ask("fault_time", "故障发生在什么时候？"), nil
			})
			s := open(t, c)
			receive(t, s, message("q-"+tc.name, tc.name, tc.original, 900))
			process(t, s)
			require.Equal(t, tc.question, deliver(t, s, "sent").Text)
			receive(t, s, message("a-"+tc.name, tc.name, tc.reply, 1100))
			process(t, s)
			deliver(t, s, "sent")
			if tc.bind {
				require.Len(t, after, 1)
				require.Equal(t, before[0].ObjectRef, after[0].ObjectRef)
				require.Equal(t, tc.reply, after[0].Version)
				require.NotEqual(t, before[0].Source, after[0].Source)
			} else {
				require.Equal(t, before, after)
			}
		})
	}
}
