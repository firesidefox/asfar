package aftersales_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/publication"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// Exercise the published NSAG knowledge with the real service and only the
// user turns from the fixtures. The model, directory and receipts are local
// doubles. The source database never receives test turns or notifications.
func publishedPilot(t *testing.T) func(*testing.T) a.Config {
	t.Helper()
	file := os.Getenv("WEKNORA_B10_SQLITE")
	if file == "" {
		t.Skip("set WEKNORA_B10_SQLITE and WEKNORA_B10_TENANT to inspect a local publication")
	}
	tenant, err := strconv.ParseUint(os.Getenv("WEKNORA_B10_TENANT"), 10, 64)
	require.NoError(t, err)
	require.Positive(t, tenant)
	bundle, err := publication.Load(t.Context(), openNSAGReplayDB(t, file), tenant, "D")
	require.NoError(t, err)
	t.Logf("publication=%.12s", bundle.ID)
	return func(t *testing.T) a.Config {
		c := nsagPilotConfig(t)
		c.Knowledge, c.Products, c.Snapshot = bundle.Engine, bundle.Products, bundle.ID
		c.Groups = map[string][]string{"room": {"nsag"}}
		c.ComposeGuidance = true
		return c
	}
}

func fixtureQuestions(t *testing.T, id string) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("../../cmd/aftersales-eval/nsag/cases/library", id+".yaml"))
	require.NoError(t, err)
	var fixture struct{ Turns []struct{ User string } }
	require.NoError(t, yaml.Unmarshal(raw, &fixture))
	var turns []string
	for _, row := range fixture.Turns {
		require.NotEmpty(t, row.User)
		turns = append(turns, row.User)
	}
	return turns
}

func TestPublishedNSAGProbeProviderFailure(t *testing.T) {
	turns := fixtureQuestions(t, "FIELD-20261218-HA-PING-001")
	require.Len(t, turns, 1)
	checkProviderProbe(t, publishedProbeWithoutDefault(t), turns[0])
}

func TestPublishedNSAGBrowserError(t *testing.T) {
	pilot := publishedPilot(t)
	const code = "ERR_SSL_CLIENT_AUTH_NO_COMMON_ALGORITHMS"
	question := fixtureQuestions(t, "SYN-20261219-TLS-CLIENT-AUTH-001")[0]
	for _, scenario := range []string{"valid", "url", "claim", "blame", "protocol", "change"} {
		t.Run(scenario, func(t *testing.T) {
			c := pilot(t)
			var checked bool
			c.Observe = func(d a.Diagnostic) {
				if d.Stage == "diagnostic_check" {
					require.Equal(t, "accepted", d.Outcome)
					checked = true
				}
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				require.False(t, in.Repair)
				var p struct {
					Message string
					Manual  []struct {
						ID   string `json:"evidence_id"`
						Doc  string `json:"document_id"`
						Text string `json:"passage"`
					}
				}
				require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
				require.Equal(t, question, p.Message)
				require.Len(t, p.Manual, 2)
				require.NotEmpty(t, p.Manual[0].Doc)
				require.Equal(t, p.Manual[0].Doc, p.Manual[1].Doc)
				require.NotEqual(t, p.Manual[0].ID, p.Manual[1].ID)
				require.Contains(t, p.Manual[0].Text, code)
				require.Contains(t, p.Manual[0].Text, "适用场景")
				require.Contains(t, p.Manual[1].Text, "只读证据")
				require.Contains(t, p.Manual[1].Text, "签名")
				r := guide(p.Manual[0].ID)
				r.AnswerItems[0].EvidenceIDs = append(r.AnswerItems[0].EvidenceIDs, p.Manual[1].ID)
				r.AnswerItems[0].Text = "**" + code + " 不能证明 UKey 损坏。** 先保留配置，核对浏览器到网关前端的个人证书签名算法和同次握手实际协议。"
				switch scenario {
				case "url":
					r.AnswerItems[0].Text += " 参考 https://example.invalid/test"
				case "claim":
					r.AnswerItems[0].Text += " 该型号完全兼容所有网关。"
				case "blame":
					r.AnswerItems[0].Text += " 该报错证明 UKey 已损坏。"
				case "protocol":
					r.AnswerItems[0].Text += " 该报错证明本次协商了 TLS 1.3。"
				case "change":
					r.AnswerItems[0].Text += " 请先关闭前端 TLS 1.3 并保存。"
				}
				return r, nil
			})
			s := open(t, c)
			receive(t, s, message("tls", "one", question, c.Clock().UnixMilli()+1))
			process(t, s)
			d := deliver(t, s, "sent")
			require.Empty(t, d.AtUserIDs)
			require.Contains(t, d.Text, code)
			require.Contains(t, d.Text, "同次握手")
			require.Contains(t, d.Text, "〔nsag · ")
			require.Equal(t, scenario != "valid", checked)
			if checked {
				require.Contains(t, d.Text, "RSA-PSS")
				require.NotContains(t, d.Text, "example.invalid")
				require.NotContains(t, d.Text, "完全兼容")
				require.NotContains(t, d.Text, "该报错证明")
				require.NotContains(t, d.Text, "关闭")
			}
		})
	}
}

func TestPublishedNSAGDiagnosticOriginals(t *testing.T) {
	pilot := publishedPilot(t)
	for _, tc := range []struct{ topic, title, passage, answer, explanation string }{
		{"SM2-HANDSHAKE", "站点证书与发布异常", "签名/加密双证书", "请核对资源前端 SSL 是否启用国密协议。",
			"保留 RSA，对比同一域名和端口在普通模式（一般为国际 TLS）和国密模式下的实际握手协议和站点证书，再核实签名/加密双证书。"},
		{"SPA-ACCEPTANCE", "SPA单包认证故障分诊", "真实业务访问结果", "请核对同一终端的真实业务访问结果。",
			"TCP 连通不足以判断放行。若是 Web，按原路径只读访问原受保护页面，区分登录页与业务内容。意外成功再按时间核对网关所见源地址、放行名单和在线终端。"},
		{"SELFLOAD-STATUS", "双机与高可用", "备节点在真实业务接口收到同一请求", "请在负载状态查看节点的转发地址和计数。",
			"连接数和包数不能定位单次请求。选一条真实访问，按时间、业务 VIP 和端口核对备节点的入向流量、响应和用户结果。"},
	} {
		t.Run(tc.topic, func(t *testing.T) {
			c := pilot(t)
			var last string
			var opened []string
			c.Observe = func(d a.Diagnostic) {
				require.NotEqual(t, "diagnostic_check", d.Stage)
				if d.Stage == "retrieval" || d.Stage == "read_document" || d.Stage == "diagnostic_lookup" {
					opened = append(opened, d.Origin+"/"+d.Stage+"/"+d.Outcome)
				}
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				var p struct {
					Manual []struct {
						ID   string `json:"evidence_id"`
						Text string `json:"passage"`
					}
				}
				require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
				require.NotEmpty(t, p.Manual)
				require.Contains(t, p.Manual[0].Text, tc.passage)
				require.Regexp(t, "^ev_[0-9]{15}$", p.Manual[0].ID)
				require.NotEqual(t, last, p.Manual[0].ID)
				last = p.Manual[0].ID
				r := guide(last)
				r.AnswerItems[0].Text = "**" + tc.answer + "** " + tc.explanation
				return r, nil
			})
			s := open(t, c)
			for i, text := range fixtureQuestions(t, "SYN-20261218-"+tc.topic+"-001") {
				t.Logf("turn %d", i+1)
				receive(t, s, message(strconv.Itoa(i), "me", text, c.Clock().UnixMilli()+int64(i)))
				process(t, s)
				d := deliver(t, s, "sent")
				require.Equal(t, []string{"host/retrieval/ok", "host/read_document/ok", "/diagnostic_lookup/matched"}, opened)
				opened = nil
				require.Empty(t, d.AtUserIDs)
				require.Contains(t, d.Text, tc.answer)
				require.Contains(t, d.Text, tc.explanation)
				require.Contains(t, strings.ReplaceAll(d.Text, " ", ""), tc.title)
			}
		})
	}
}

func TestPublishedNSAGDiagnosticChecks(t *testing.T) {
	pilot := publishedPilot(t)
	for _, tc := range []struct {
		topic, boundary, draft string
		want                   []string
	}{
		{"SM2-HANDSHAKE", "这次客户端握手收到该证书",
			"**只看到 RSA，说明 SM2 配置失效。** 请核对资源前端 SSL。",
			[]string{"国际 TLS", "同一域名", "端口", "国密模式", "握手", "站点证书", "前端 SSL", "签名", "加密", "保留"}},
		{"SPA-ACCEPTANCE", "网关实际看到的源地址",
			"**先核对真实业务访问结果。** 请访问管理台登录页面。",
			[]string{"TCP", "同一", "原", "端口", "Web", "受保护", "登录页", "网关", "源地址", "同网段", "在线终端"}},
		{"SELFLOAD-STATUS", "主机真实业务网卡",
			"**开关打开不能证明备节点已收到请求。** 请核对节点的转发地址和连接数。",
			[]string{"负载状态", "转发地址", "连接数", "包数", "备节点", "时间", "VIP", "端口", "业务网卡", "响应", "用户"}},
		{"SELFLOAD-STATUS", "主机真实业务网卡",
			"**[负载状态]** 请查看转发地址和包数。[现场草稿]",
			[]string{"负载状态", "备节点", "时间", "VIP", "端口", "业务网卡", "响应"}},
	} {
		t.Run(tc.topic, func(t *testing.T) {
			c := pilot(t)
			var deliveries, checks, continued int
			var reasons []string
			c.Observe = func(d a.Diagnostic) {
				if d.Stage == "guidance" {
					reasons = append(reasons, d.Outcome)
				}
				if d.Stage == "reply_context" && d.Outcome == "continued" {
					continued++
				}
				if d.Stage == "diagnostic_check" && d.Outcome == "accepted" {
					checks++
					require.Len(t, d.Sources, 2)
				}
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				require.False(t, in.Repair)
				var p struct {
					Manual []struct {
						ID   string `json:"evidence_id"`
						Doc  string `json:"document_id"`
						Text string `json:"passage"`
					}
				}
				require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
				require.Equal(t, 2, len(p.Manual))
				require.Equal(t, p.Manual[0].Doc, p.Manual[1].Doc)
				require.NotEqual(t, p.Manual[0].ID, p.Manual[1].ID)
				require.Contains(t, p.Manual[1].Text, tc.boundary)
				r := guide(p.Manual[0].ID)
				r.AnswerItems[0].Text = tc.draft
				if tc.topic == "SPA-ACCEPTANCE" && deliveries == 0 {
					r.AnswerItems[0].Text = "**请核对真实业务访问结果。** 请访问 https://example.invalid/internal 。"
				}
				if tc.topic == "SELFLOAD-STATUS" && deliveries == 1 && !strings.Contains(tc.draft, "[") {
					r.AnswerItems[0].Text = "**请查负载状态。** 备节点的转发地址是 192.168.66.45。"
				}
				return r, nil
			})
			s := open(t, c)
			var previous string
			for i, text := range fixtureQuestions(t, "SYN-20261218-"+tc.topic+"-001") {
				receive(t, s, message(strconv.Itoa(i), "me", text, c.Clock().UnixMilli()+int64(i)))
				process(t, s)
				d := deliver(t, s, "sent")
				t.Logf("turn %d %s", i+1, d.Text)
				require.True(t, d.Composed)
				require.Empty(t, d.AtUserIDs)
				require.NotEqual(t, previous, d.Text)
				previous = d.Text
				require.Equal(t, 1, strings.Count(d.Text, "〔nsag · "))
				require.NotContains(t, d.Text, "管理台登录")
				require.NotContains(t, d.Text, "192.168.66.45")
				require.NotContains(t, d.Text, "example.invalid")
				require.NotContains(t, d.Text, "现场草稿")
				require.NotContains(t, d.Text, "[")
				require.NotContains(t, d.Text, "说明 SM2 配置失效")
				for _, term := range tc.want {
					require.Contains(t, d.Text, term)
				}
				deliveries++
			}
			require.Equal(t, 2, deliveries)
			require.Equal(t, deliveries, checks)
			require.Equal(t, 1, continued)
			if strings.Contains(tc.draft, "[") {
				require.Equal(t, []string{"restricted_markup", "restricted_markup"}, reasons)
			} else if tc.topic == "SELFLOAD-STATUS" {
				require.Equal(t, []string{"diagnostic_incomplete", "private_or_invalid"}, reasons)
			}
			if tc.topic == "SPA-ACCEPTANCE" {
				require.Equal(t, []string{"private_or_invalid", "diagnostic_incomplete"}, reasons)
			}
		})
	}
}

// The follow-up reports an observation without repeating the product or
// topic. It needs a new read, even if the last response had good citations.
func TestPublishedNSAGDiagnosticReports(t *testing.T) {
	pilot := publishedPilot(t)
	for _, tc := range []struct {
		topic, boundary string
		want            []string
	}{
		{"SPA-WEB", "网关实际看到的源地址", []string{"登录页", "受保护", "时间", "网关", "实际返回"}},
		{"SM2-RECHECK", "这次客户端握手收到该证书", []string{"同一域名", "握手", "前端 SSL", "签名", "加密", "不能判定"}},
		{"SELFLOAD-VERIFY", "主机真实业务网卡", []string{"同一次", "备节点", "时间", "业务 VIP", "端口", "响应"}},
	} {
		t.Run(tc.topic, func(t *testing.T) {
			c := pilot(t)
			turns := fixtureQuestions(t, "SYN-20261220-"+tc.topic+"-001")
			require.Len(t, turns, 2)
			var ids []string
			var reads, continued, round int
			c.Observe = func(d a.Diagnostic) {
				if d.Stage == "read_document" && d.Origin == "host" && d.Outcome == "ok" {
					reads++
				}
				if d.Stage == "reply_context" && d.Outcome == "continued" {
					continued++
				}
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				require.False(t, in.Repair)
				require.Empty(t, in.ThreadID)
				var p struct {
					Message  string
					Previous *struct{ Original string } `json:"previous_case"`
					Manual   []struct {
						ID   string `json:"evidence_id"`
						Text string `json:"passage"`
					}
				}
				require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
				require.Equal(t, turns[round], p.Message)
				if round == 1 {
					require.NotNil(t, p.Previous)
					require.Equal(t, turns[0], p.Previous.Original)
					for _, id := range ids {
						require.NotContains(t, in.Prompt, id)
					}
				}
				require.Len(t, p.Manual, 2)
				require.Contains(t, p.Manual[1].Text, tc.boundary)
				ids = append(ids, p.Manual[0].ID, p.Manual[1].ID)
				r := guide(p.Manual[0].ID)
				r.AnswerItems[0].Text = "**请核对实际结果。** 再试一次。"
				return r, nil
			})
			s := open(t, c)
			for i, text := range turns {
				round = i
				receive(t, s, message(strconv.Itoa(i), "me", text, c.Clock().UnixMilli()+int64(i)))
				process(t, s)
				d := deliver(t, s, "sent")
				require.Empty(t, d.AtUserIDs)
				require.Contains(t, d.Text, "〔nsag · ")
				if i == 1 {
					for _, term := range tc.want {
						require.Contains(t, d.Text, term)
					}
				}
				none(t, s)
			}
			require.Equal(t, 2, reads)
			require.Equal(t, 1, continued)
		})
	}
}

func TestPublishedNSAGDiagnosticProviderFailure(t *testing.T) {
	pilot := publishedPilot(t)
	for _, tc := range []struct {
		topic         string
		first, follow []string
	}{
		{"SPA-WEB", []string{"TCP", "受保护", "源地址"}, []string{"登录页", "实际返回", "时间", "受保护"}},
		{"SM2-RECHECK", []string{"保留", "RSA", "国际 TLS"}, []string{"同一域名", "前端 SSL", "签名", "加密", "不能判定"}},
		{"SELFLOAD-VERIFY", []string{"负载状态", "转发地址", "连接数", "包数"}, []string{"同一次", "业务 VIP", "端口", "响应"}},
	} {
		t.Run(tc.topic, func(t *testing.T) {
			c := pilot(t)
			turns := fixtureQuestions(t, "SYN-20261220-"+tc.topic+"-001")
			require.Len(t, turns, 2)
			var cause error
			var opened, accepted []string
			var reply, execution, scope string
			c.Observe = func(d a.Diagnostic) {
				switch d.Stage {
				case "read_document":
					if d.Origin == "host" && d.Outcome == "ok" {
						opened = d.Sources
					}
				case "diagnostic_check":
					if d.Outcome == "accepted" {
						accepted = d.Sources
					}
				case "failure_reply":
					reply = d.Outcome
				case "execute":
					execution = d.Outcome
				case "reply_context":
					scope = d.Outcome
				}
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				require.Empty(t, in.ThreadID)
				require.False(t, in.Repair)
				return codex.Result{}, cause
			})
			s := open(t, c)
			for i, text := range turns {
				opened, accepted, reply, execution, scope = nil, nil, "", "", ""
				cause = []error{codex.ErrProviderUsageLimit, codex.ErrProviderUnavailable}[i]
				receive(t, s, message(strconv.Itoa(i), "me", text, c.Clock().UnixMilli()+int64(i)))
				_, err := s.Process(t.Context())
				require.ErrorIs(t, err, cause)
				d := deliver(t, s, "sent")
				require.Len(t, opened, 2)
				require.Equal(t, opened, accepted)
				require.Equal(t, "diagnostic_check", reply)
				require.Equal(t, []string{"provider_usage_limit", "provider_unavailable"}[i], execution)
				require.True(t, d.Composed)
				require.Empty(t, d.AtUserIDs)
				require.Contains(t, d.Text, "〔nsag · ")
				if i == 1 {
					require.Equal(t, "continued", scope)
				}
				for _, term := range [][]string{tc.first, tc.follow}[i] {
					require.Contains(t, d.Text, term)
				}
				none(t, s)
			}
		})
	}
	t.Run("no-recovery", func(t *testing.T) {
		c := pilot(t)
		question := fixtureQuestions(t, "SYN-20261220-SPA-WEB-001")[0]
		var cause error
		var mode string
		c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
			switch mode {
			case "tool":
				toolResult(t, in, "get_product", map[string]any{"product_id": "nsag"})
			case "partial":
				return ask("fault_time", "错误输出"), cause
			case "tokens":
				return codex.Result{Usage: codex.Usage{InputTokens: 1}}, cause
			case "thread":
				return codex.Result{ThreadID: "discard"}, cause
			}
			return codex.Result{}, cause
		})
		s := open(t, c)
		for _, tc := range []struct {
			name, extra string
			err         error
		}{
			{"tool", "", nil}, {"partial", "", nil}, {"tokens", "", nil}, {"thread", "", nil},
			{"quote", "", nil}, {"mixed", "另一个 AISG 呢？", nil}, {"change", "请顺便把 SPA 关掉。", nil},
			{"source", "请查源代码。", nil}, {"ticket", "请读工单 #123。", nil},
			{"quota", "", codex.ErrProviderQuota}, {"http503", "", codex.ErrProviderHTTP503},
		} {
			t.Run(tc.name, func(t *testing.T) {
				mode, cause = tc.name, tc.err
				if cause == nil {
					cause = codex.ErrProviderUnavailable
				}
				m := message(mode, mode, question+tc.extra, c.Clock().UnixMilli())
				if mode == "quote" {
					m.Quoted, m.QuotedID = true, "other"
				}
				receive(t, s, m)
				_, err := s.Process(t.Context())
				require.ErrorIs(t, err, cause)
				d := deliver(t, s, "sent")
				require.False(t, d.Composed, d.Text)
				require.Empty(t, d.AtUserIDs)
				require.NotContains(t, d.Text, "〔")
				require.NotContains(t, d.Text, "错误输出")
				none(t, s)
			})
		}
	})
}

func TestPublishedNSAGDiagnosticRepairTimeout(t *testing.T) {
	pilot := publishedPilot(t)
	turns := fixtureQuestions(t, "SYN-20261220-SPA-WEB-001")
	for _, mode := range []string{"timeout", "tool_used", "bad_repair", "initial"} {
		t.Run(mode, func(t *testing.T) {
			c := pilot(t)
			var reports []string
			var opened, accepted []string
			c.Observe = func(d a.Diagnostic) {
				switch d.Stage {
				case "failure_reply", "structure_repair", "execute":
					reports = append(reports, d.Stage+"/"+d.Outcome)
				case "read_document":
					if d.Origin == "host" && d.Outcome == "ok" {
						opened = d.Sources
					}
				case "diagnostic_check":
					if d.Outcome == "accepted" {
						accepted = d.Sources
					}
				}
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				if in.Repair {
					require.Nil(t, in.MCP)
					if mode == "bad_repair" {
						return guide("ev_99"), nil
					}
					return codex.Result{}, context.DeadlineExceeded
				}
				if mode != "initial" && strings.Contains(in.Prompt, turns[0]) && !strings.Contains(in.Prompt, turns[1]) {
					var p struct {
						Manual []struct {
							ID string `json:"evidence_id"`
						}
					}
					require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
					require.Len(t, p.Manual, 2)
					r := guide(p.Manual[0].ID)
					r.AnswerItems[0].Text = "**请核对实际结果。** 再试一次。"
					return r, nil
				}
				if mode == "tool_used" {
					_, _ = callTool(t, in.MCP, in.MCP.Token, "get_product", map[string]any{"product_id": "nsag"})
				}
				return codex.Result{}, codex.ErrResult
			})
			s := open(t, c)
			now := c.Clock().UnixMilli()
			if mode != "initial" {
				receive(t, s, message("first", "me", turns[0], now))
				process(t, s)
				require.True(t, deliver(t, s, "sent").Composed)
			}
			opened, accepted, reports = nil, nil, nil
			msg := turns[1]
			if mode == "initial" {
				msg = turns[0]
			}
			receive(t, s, message("report", "me", msg, c.Clock().UnixMilli()+1))
			done, err := s.Process(t.Context())
			require.True(t, done)
			require.ErrorIs(t, err, codex.ErrResult)
			d := deliver(t, s, "sent")
			require.Empty(t, d.AtUserIDs)
			require.Contains(t, reports, "execute/invalid_model_result")
			if mode != "bad_repair" {
				require.Contains(t, reports, "structure_repair/timeout")
			}
			if mode == "timeout" {
				require.Contains(t, reports, "failure_reply/diagnostic_check")
				require.True(t, d.Composed)
				require.Contains(t, d.Text, "受保护")
				require.Contains(t, d.Text, "登录页")
				require.Len(t, opened, 2)
				require.ElementsMatch(t, opened, accepted)
			} else {
				require.False(t, d.Composed)
				require.Empty(t, accepted)
				require.Contains(t, reports, "failure_reply/retry")
			}
			none(t, s)
		})
	}
}

func TestPublishedNSAGMenuAndHandoff(t *testing.T) {
	pilot := publishedPilot(t)
	denial := []string{"不能确定", "页面跳转", "具体请求", "脱敏路径", "请求方法", "状态码", "发生时间"}
	for _, tc := range []struct {
		topic string
		want  [][]string
	}{
		{"MENU-SWITCH", [][]string{
			{"sys", "网络配置 → 网络诊断", "启用网络诊断工具"},
			{"展示值", "不能确认完整安装版本", "升级历史", "升级后的版本"},
			{"7.0.29.2", "sys", "网络配置 → 网络诊断", "启用网络诊断工具", "读取失败"},
			{"你反馈", "已开启", "菜单权限", "实际显示", "脱敏"},
			denial,
		}},
		{"MENU-DENIAL", [][]string{denial}},
	} {
		t.Run(tc.topic, func(t *testing.T) {
			c := pilot(t)
			c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
				t.Error("expected a direct check against the published original")
				return codex.Result{}, codex.ErrResult
			})
			s := open(t, c)
			turns := fixtureQuestions(t, "SYN-20261219-"+tc.topic+"-001")
			require.Len(t, turns, len(tc.want))
			for i, text := range turns {
				t.Logf("turn %d", i+1)
				receive(t, s, message(strconv.Itoa(i), "me", text, c.Clock().UnixMilli()+1))
				process(t, s)
				d := deliver(t, s, "sent")
				require.Empty(t, d.AtUserIDs)
				require.Contains(t, d.Text, "〔nsag · ")
				for _, marker := range tc.want[i] {
					require.Contains(t, d.Text, marker)
				}
				none(t, s)
			}
		})
	}
	t.Run("HANDOFF", func(t *testing.T) {
		checkHandoffAvailableSteps(t, pilot(t), fixtureQuestions(t, "SYN-20261219-HANDOFF-001"))
	})
	t.Run("HANDOFF-REPEAT", func(t *testing.T) {
		checkHandoffAvailableSteps(t, pilot(t), fixtureQuestions(t, "SYN-20261220-HANDOFF-REPEAT-001"))
	})
	t.Run("HANDOFF-NOTIFY", func(t *testing.T) {
		checkHandoffAvailableSteps(t, pilot(t), fixtureQuestions(t, "SYN-20261220-HANDOFF-NOTIFY-001"))
	})
	t.Run("HANDOFF-SHORT", func(t *testing.T) {
		checkHandoffAvailableSteps(t, pilot(t), fixtureQuestions(t, "SYN-20261220-HANDOFF-SHORT-001"))
	})
	checkNetworkReport := func(t *testing.T, turns []string, claim string) {
		c := pilot(t)
		last := len(turns) - 1
		var calls int
		c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
			calls++
			var p struct {
				Message  string
				Previous struct {
					Original string
					Answers  []string
				} `json:"previous_case"`
				Last string `json:"last_delivered_reply"`
			}
			require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
			require.Equal(t, turns[0], p.Previous.Original)
			require.Equal(t, turns[last], p.Message)
			if last > 1 {
				require.Contains(t, p.Previous.Answers, turns[3])
			}
			require.Contains(t, p.Last, "页面跳转")
			return ask("fault_time", claim+"，几点出现的？"), nil
		})
		s := open(t, c)
		for i, text := range turns {
			receive(t, s, message(strconv.Itoa(i), "me", text, c.Clock().UnixMilli()+int64(i)))
			process(t, s)
			d := deliver(t, s, "sent")
			require.Empty(t, d.AtUserIDs)
			require.NotContains(t, d.Text, claim)
			if i < last {
				require.Zero(t, calls)
				require.Contains(t, d.Text, "〔nsag · ")
				if i == last-1 {
					for _, marker := range denial {
						require.Contains(t, d.Text, marker)
					}
				} else if i == 3 {
					require.Contains(t, d.Text, "已开启")
					require.Contains(t, d.Text, "菜单权限")
				}
			} else {
				require.Equal(t, 1, calls)
				for _, marker := range []string{"403", "发生时间", "请求方法", "脱敏路径"} {
					require.Contains(t, d.Text, marker)
				}
				require.NotContains(t, d.Text, "页面跳转")
			}
			none(t, s)
		}
	}
	t.Run("MENU-NETWORK", func(t *testing.T) {
		turns := fixtureQuestions(t, "SYN-20261220-MENU-NETWORK-001")
		require.Len(t, turns, 2)
		checkNetworkReport(t, turns, "说明是后端接口拒绝")
	})
	t.Run("MENU-SWITCH-NETWORK", func(t *testing.T) {
		turns := fixtureQuestions(t, "SYN-20261219-MENU-SWITCH-001")
		require.Len(t, turns, 5)
		turns[3] = "启用网络诊断工具已开启，还是看不到网络诊断。"
		turns = append(turns, "同一会话，F12 里页面没有跳转，但 XHR 请求返回了 403。")
		checkNetworkReport(t, turns, "403 说明当前账号没有访问权限")
	})
}

func TestNSAGReplayMiniMax(t *testing.T) {
	for _, bad := range []struct {
		deepseek, ollama, port string
		direct                 bool
	}{
		{deepseek: "/deepseek"}, {ollama: "/local"}, {port: "11435"},
		{deepseek: "/deepseek", direct: true}, {ollama: "/local", direct: true}, {port: "11435", direct: true},
	} {
		_, _, err := replayDestination(bad.deepseek, "/minimax", bad.ollama, bad.port, "digest", bad.direct)
		require.Error(t, err)
	}
	root, target, err := replayDestination("", "/minimax", "", "", "", false)
	require.NoError(t, err)
	require.Equal(t, "/minimax", root)
	require.Equal(t, "minimax", target.Provider)
	visualRoot, visualTarget, err := replayDestination("", "/minimax", "", "", "digest", true)
	require.NoError(t, err)
	require.Equal(t, root, visualRoot)
	require.Equal(t, target, visualTarget)
	t.Setenv("SYSTEM_AES_KEY", strings.Repeat("z", 32))
	db := setup(t).DB
	const name, base = "MiniMax-M3.1-Flash", "https://api.minimax.cn/v1"
	for _, tc := range []struct {
		model, url string
		valid      bool
	}{
		{name, base, true}, {name, "https://api.deepseek.com", false},
		{"deepseek-flash", "https://api.deepseek.com", false}, {"MiniMax-M3.1", base, false},
		{name, "https://api.minimax.cn", false}, {name, "https://api.minimax.cn.invalid/v1", false},
	} {
		m := types.Model{TenantID: 1, Name: tc.model, Source: types.ModelSourceRemote,
			Type: types.ModelTypeKnowledgeQA, Status: types.ModelStatusActive,
			Parameters: types.ModelParameters{BaseURL: tc.url, APIKey: "synthetic-token"}}
		require.NoError(t, db.Create(&m).Error)
		cfg := types.CustomAgentConfig{AgentMode: types.AgentModeSmartReasoning, ModelID: m.ID}
		require.NoError(t, db.Model(&types.CustomAgent{}).Where("id=?", "agent").Update("config", cfg).Error)
		got, err := replayModel(t.Context(), db, 1, "channel", target.Provider)
		if !tc.valid {
			require.Error(t, err, tc)
			require.Empty(t, got)
			continue
		}
		require.NoError(t, err)
		require.Equal(t, "minimax", got.Provider)
		require.Equal(t, name, got.Model)
		require.Empty(t, got.OllamaURL)
		require.Zero(t, got.Timeout)
		_, err = replayModel(t.Context(), db, 1, "channel", "deepseek")
		require.Error(t, err)
		_, err = replayModel(t.Context(), db, 1, "unknown", visualTarget.Provider)
		require.Error(t, err)
		_, err = replayModel(t.Context(), db, 2, "channel", visualTarget.Provider)
		require.Error(t, err)
	}
}

func TestNSAGReplayLocalOllama(t *testing.T) {
	t.Setenv("WEKNORA_CODEX_API_KEY", "must-not-be-used")
	t.Setenv("WEKNORA_SUPPORT_OLLAMA_URL", "https://example.org/v1")
	for _, p := range []string{"", "11435"} {
		root, model, err := replayDestination("", "", "/local", p, "", false)
		require.NoError(t, err)
		require.Equal(t, "/local", root)
		require.Empty(t, model.APIKey)
		require.Empty(t, model.Provider)
		require.Zero(t, model.Timeout)
		require.Equal(t, "qwen3:4b-instruct", model.Model)
		if p == "" {
			p = "11434"
		}
		require.Equal(t, "http://127.0.0.1:"+p+"/v1", model.OllamaURL)
	}
	for _, p := range []string{"0", "-1", "65536", "11434@outside", "http://example.org"} {
		_, _, err := replayDestination("", "", "/local", p, "", false)
		require.Error(t, err, p)
	}
	_, _, err := replayDestination("/remote", "", "/local", "", "", false)
	require.Error(t, err)
	_, _, err = replayDestination("/remote", "", "", "11434", "", false)
	require.Error(t, err)
	_, _, err = replayDestination("", "", "/local", "", "", true)
	require.Error(t, err)
	root, model, err := replayDestination("/remote", "", "", "", "digest", true)
	require.NoError(t, err)
	require.Equal(t, "/remote", root)
	require.Equal(t, codex.Config{Provider: "deepseek"}, model)
}

func TestNSAGReplayLocalOllamaVisual(t *testing.T) {
	_, digest, _ := visualReplayFixture(t)
	root, model, err := replayDestination("", "", "/local", "11435", digest, false)
	require.NoError(t, err)
	require.Equal(t, "/local", root)
	require.Equal(t, codex.Config{Model: "qwen3:4b-instruct", OllamaURL: "http://127.0.0.1:11435/v1"}, model)
	root, model, err = replayDestination("", "", "/local", "11436", digest, true)
	require.NoError(t, err)
	require.Equal(t, "/local", root)
	require.Equal(t, codex.Config{Model: "qwen3-vl:2b", OllamaURL: "http://127.0.0.1:11436/v1"}, model)
	_, _, err = replayDestination("", "", "/local", "11435@outside", digest, true)
	require.Error(t, err)
	_, _, err = replayDestination("", "", "/local", "11435@outside", digest, false)
	require.Error(t, err)
	_, _, err = replayDestination("/remote", "", "", "", "", true)
	require.Error(t, err)
}

func TestNSAGReplayHandoffAndProgress(t *testing.T) {
	c := nsagPilotConfig(t)
	c.Products = pair(t)
	calls := 0
	var event string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls++
		require.Contains(t, in.Prompt, "先调用 escalate")
		reg := register(t, in, "nsag", "")
		event = reg.EventID
		return final(t, decision(reg)), nil
	})
	const request = "NSAG 7.0.29.2 管理台登录后又回到登录页，换浏览器复测也一样。请转研发。"
	var buf bytes.Buffer
	var turns []nsagTurn
	for i, text := range []string{request, "转研进度？", request} {
		turns = append(turns, nsagTurn{replayRef: replayRef{Index: i + 1}, User: text})
	}
	replayNSAG(t, c, turns, &buf)
	require.Equal(t, 1, calls)
	dec := json.NewDecoder(&buf)
	for i := range turns {
		var row struct {
			Text     string `json:"simulated_reply"`
			Trace    []a.Diagnostic
			Snapshot string
		}
		require.NoError(t, dec.Decode(&row))
		require.Contains(t, row.Snapshot, "pilot")
		require.Contains(t, row.Text, event)
		var states []string
		var proof []string
		for _, e := range row.Trace {
			if e.Stage == "simulated_handoff" {
				states = append(states, e.Outcome)
				if e.Outcome == "notified" || e.Outcome == "existing_open" {
					proof = e.Sources
				}
			}
		}
		digest := sha256.Sum256([]byte("nsag-handoff:" + event))
		require.Equal(t, []string{fmt.Sprintf("%x", digest[:8])}, proof)
		if i == 0 {
			require.Equal(t, []string{"registered", "notified"}, states)
			require.Contains(t, row.Text, "登录后又回到登录页")
			require.Contains(t, row.Text, "换浏览器复测也一样")
			require.NotContains(t, row.Text, "请转研发")
		} else {
			require.Equal(t, []string{"existing_open"}, states)
			require.Contains(t, row.Text, "尚未登记解决")
		}
	}
	var notifications int64
	require.NoError(t, c.DB.Table("support_delivery_tasks").Where("kind='escalation' AND status='sent'").Count(&notifications).Error)
	require.EqualValues(t, 1, notifications)

	// A matching label cannot prove a unique, confirmed delivery on its own.
	var first string
	require.NoError(t, c.DB.Table("support_delivery_tasks").Select("turn_id").Where("id=?", event).Scan(&first).Error)
	d := a.Delivery{TurnID: first, ProductID: "nsag", AtUserIDs: []string{"a"}, Text: "关联记录　" + event}
	matters := []nsagHandoff{{Current: true, EventID: event, State: "registered"}}
	require.NotEmpty(t, nsagReceiptProof(t, c.DB, d, matters))
	for _, alter := range []string{
		"UPDATE support_matters SET decision_cipher='' WHERE event_id=?",
		"UPDATE support_delivery_attempts SET status='unknown' WHERE task_id=?",
		"UPDATE support_delivery_attempts SET staff_json='[\"a\",\"b\"]' WHERE task_id=?",
		"UPDATE support_delivery_attempts SET message_id='other' WHERE task_id=?",
		"INSERT INTO support_delivery_attempts(task_id,attempt_no,decision_revision,status,started_ms) VALUES(?,2,1,'sent',1)",
	} {
		tx := c.DB.Begin()
		require.NoError(t, tx.Error)
		require.NoError(t, tx.Exec(alter, event).Error)
		require.Empty(t, nsagReceiptProof(t, tx, d, matters))
		require.NoError(t, tx.Rollback().Error)
	}
}

func TestNSAGReplayHandoffOnlyCountsDisplayedProgress(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		c := nsagPilotConfig(t)
		c.Products = pair(t)
		c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
			reg := register(t, in, "nsag", "")
			d := decision(reg)
			if cancel {
				d.ConfirmRefs = []string{}
				d.CancelRefs = []string{reg.MatterRef}
				d.CancelReasons[reg.MatterRef] = "已解决"
				delete(d.Details, reg.MatterRef)
			}
			return final(t, d), nil
		})
		var buf bytes.Buffer
		var turns []nsagTurn
		for i, text := range []string{"NSAG 登录异常，请转研", "AISG 转研进度？", "NSAG 转研进度？"} {
			turns = append(turns, nsagTurn{replayRef: replayRef{Index: i + 1}, User: text})
		}
		replayNSAG(t, c, turns, &buf)
		dec := json.NewDecoder(&buf)
		want := [][]string{{"registered", "notified"}, nil, {"existing_open"}}
		if cancel {
			want = [][]string{{"cancelled"}, nil, {"existing_cancelled"}}
		}
		for i := range turns {
			var row struct {
				Text  string `json:"simulated_reply"`
				Trace []a.Diagnostic
			}
			require.NoError(t, dec.Decode(&row))
			var states []string
			for _, e := range row.Trace {
				if e.Stage == "simulated_handoff" {
					states = append(states, e.Outcome)
				}
			}
			if i == 1 {
				require.Contains(t, row.Text, "没有可查询的转研记录")
			}
			require.Equal(t, want[i], states)
		}
	}
}

func TestNSAGReplaySessions(t *testing.T) {
	const input = `{"suite":"field-regression","case_id":"FIELD-A","turn_id":"a","turn_index":1,"input_fingerprint":"private-ref","images":[],"user":"NSAG 登录失败"}
{"suite":"field-regression","case_id":"FIELD-A","turn_id":"b","turn_index":2,"input_fingerprint":"private-ref","images":[],"user":"今天上午十点","reply_to_turn":1}
{"suite":"synthetic-regression","case_id":"SYN-B","turn_id":"a","turn_index":1,"input_fingerprint":"private-ref","images":[],"user":"今天上午十点"}`
	c := setup(t)
	c.Knowledge = fixture(t)
	calls := 0
	c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
		deadline, ok := ctx.Deadline()
		require.True(t, ok)
		if calls == 0 {
			require.WithinDuration(t, time.Now().Add(95*time.Second), deadline, 3*time.Second)
		}
		require.GreaterOrEqual(t, time.Until(deadline), 92*time.Second)
		require.LessOrEqual(t, time.Until(deadline), 2*time.Minute)
		calls++
		for _, private := range []string{"field-regression", "FIELD-A", "SYN-B", "private-ref"} {
			require.NotContains(t, in.Prompt, private)
		}
		require.Equal(t, calls == 2, strings.Contains(in.Prompt, "previous_case"))
		if calls == 3 {
			require.NotContains(t, in.Prompt, "登录失败")
		}
		return ask("time", "故障时间？"), nil
	})
	var buf bytes.Buffer
	turns, err := readNSAGTurns(strings.NewReader(input))
	require.NoError(t, err)
	replayNSAG(t, c, turns, &buf)
	require.Equal(t, 3, calls)
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	require.Len(t, lines, 3)
	for i, line := range lines {
		var result struct {
			Case  string `json:"case_id"`
			Trace []a.Diagnostic
			Reply string `json:"simulated_reply"`
		}
		require.NoError(t, json.Unmarshal([]byte(line), &result))
		require.Equal(t, turns[i].Case, result.Case)
		require.Contains(t, result.Reply, "故障时间")
		require.Contains(t, line, "private-ref")
		require.Contains(t, line, "replay-deadline-v2")
		require.Contains(t, line, `"stage":"delivery"`)
		want := "independent"
		if i == 1 {
			want = "continued"
		}
		var observed []string
		for _, event := range result.Trace {
			if event.Stage == "reply_context" {
				observed = append(observed, event.Outcome)
			}
		}
		require.Equal(t, []string{want}, observed)
	}
	for _, bad := range []string{
		"", strings.Replace(input, "field-regression", "baseline", 1),
		strings.Replace(input, `"images":[]`, `"images":["missing"]`, 1),
		strings.Replace(input, `"user":`, `"checks":[],"user":`, 1),
		strings.Replace(input, `"turn_index":2`, `"turn_index":3`, 1),
		input + "\n" + input,
	} {
		_, err = readNSAGTurns(strings.NewReader(bad))
		require.Error(t, err)
	}
}

func visualReplayFixture(t *testing.T) (string, string, []string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tmp-20261218-nsag-visual.jsonl")
	require.NoError(t, os.Mkdir(path+".assets", 0700))
	var ids []string
	for _, n := range []byte{1, 2} {
		data := pngData(t, n)
		id := fmt.Sprintf("%x", sha256.Sum256(data))
		require.NoError(t, os.WriteFile(filepath.Join(path+".assets", id), data, 0600))
		ids = append(ids, id)
	}
	raw := []byte(fmt.Sprintf(`{"suite":"vision-regression","case_id":"VISION-A","turn_id":"a","turn_index":1,"input_fingerprint":"private-ref","images":["%s","%s"],"user":"NSAG 登录失败"}
{"suite":"vision-regression","case_id":"VISION-A","turn_id":"b","turn_index":2,"input_fingerprint":"private-ref","images":[],"user":"今天上午十点"}
{"suite":"vision-regression","case_id":"VISION-B","turn_id":"a","turn_index":1,"input_fingerprint":"private-ref","images":["%s"],"user":"NSAG 网关配置"}`, ids[1], ids[0], ids[0]))
	require.NoError(t, os.WriteFile(path, raw, 0600))
	return path, fmt.Sprintf("%x", sha256.Sum256(raw)), ids
}

func TestNSAGReplayVisualFollowupSelection(t *testing.T) {
	const first = `{"suite":"synthetic-visual-regression","case_id":"SYN-20261220-VISUAL-X-001","turn_id":"a","turn_index":1,"input_fingerprint":"a","images":["first"],"user":"反代加载异常"}`
	const second = `{"suite":"synthetic-visual-regression","case_id":"SYN-20261220-VISUAL-X-001","turn_id":"b","turn_index":2,"input_fingerprint":"b","images":[],"user":"是 NSAG"}`
	const input = first + "\n" + second
	turns, err := decodeNSAGTurns(strings.NewReader(input), "visual")
	require.NoError(t, err)
	require.Len(t, turns, 2)
	bare := strings.Replace(input, "反代加载异常", "", 1)
	turns, err = decodeNSAGTurns(strings.NewReader(bare), "visual")
	require.NoError(t, err)
	require.Empty(t, turns[0].User)
	require.Equal(t, []string{"first"}, turns[0].Images)
	for _, invalid := range []string{
		strings.Replace(bare, `["first"]`, "[]", 1),
		strings.Replace(input, "是 NSAG", "", 1),
		strings.Replace(input, "反代加载异常", "  ", 1),
		first,
		strings.ReplaceAll(input, "-X-001", "-X"),
		input + "\n" + strings.NewReplacer("synthetic-visual-regression", "vision-regression", "SYN-", "VISION-").Replace(first),
		strings.ReplaceAll(input, "-VISUAL-", "-HANDOFF-"),
		strings.ReplaceAll(input, "synthetic-visual-regression", "vision-regression"),
		strings.ReplaceAll(input, "synthetic-visual-regression", "synthetic-regression"),
		strings.ReplaceAll(input, "SYN-", "VISION-"),
		strings.ReplaceAll(input, `["first"]`, "[]"),
		input + "\n" + strings.Replace(first, "VISUAL-X", "VISUAL-Y", 1),
	} {
		_, err = decodeNSAGTurns(strings.NewReader(invalid), "visual")
		require.Error(t, err)
	}
	for _, mode := range []string{"supplemental", "baseline"} {
		_, err = decodeNSAGTurns(strings.NewReader(strings.ReplaceAll(input, `["first"]`, "[]")), mode)
		require.Error(t, err)
	}
}

func TestNSAGReplayVisualChecksWholeBundleBeforeExecution(t *testing.T) {
	path, digest, ids := visualReplayFixture(t)
	reject := func(hash string) {
		t.Helper()
		_, _, err := readNSAGBundle(path, hash)
		require.Error(t, err)
	}
	reject("") // ordinary text runner
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	order := ids[1] + `","` + ids[0]
	swapped := ids[0] + `","` + ids[1]
	require.NoError(t, os.WriteFile(path, bytes.Replace(raw, []byte(order), []byte(swapped), 1), 0600))
	reject(digest)
	for _, bad := range []string{
		strings.Replace(string(raw), `"user":`, `"checks":[],"user":`, 1),
		strings.Replace(string(raw), `"vision-regression"`, `"field-regression"`, 1),
		strings.Replace(string(raw), `["`+ids[0]+`"]`, "[]", 1), // text-only second case
		strings.Replace(string(raw), ids[0], "../private", 1),
	} {
		require.NoError(t, os.WriteFile(path, []byte(bad), 0600))
		reject(fmt.Sprintf("%x", sha256.Sum256([]byte(bad))))
	}
	require.NoError(t, os.WriteFile(path, raw, 0600))
	first := filepath.Join(path+".assets", ids[0])
	require.NoError(t, os.WriteFile(first, pngData(t, 8), 0600))
	reject(digest)
	require.NoError(t, os.Remove(first))
	reject(digest)
	sibling := filepath.Join(filepath.Dir(path), "tmp-20261218-image.png")
	require.NoError(t, os.WriteFile(sibling, pngData(t, 1), 0600))
	require.NoError(t, os.Symlink(sibling, first))
	reject(digest)
}

func TestNSAGReplayVisualKeepsPositionsAndIsolatesQuestions(t *testing.T) {
	path, digest, ids := visualReplayFixture(t)
	turns, assets, err := readNSAGBundle(path, digest)
	require.NoError(t, err)
	c := setup(t)
	c.Knowledge, c.Image = fixture(t), assets.read
	first, second := pngData(t, 1), pngData(t, 2)
	reads, calls := 0, 0
	c.ImageOCR = func(_ context.Context, data []byte) (string, error) {
		reads++
		if bytes.Equal(data, second) {
			return "备机截图", nil
		}
		require.Equal(t, first, data)
		return "主机截图", nil
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls++
		require.Empty(t, in.Images)
		require.Empty(t, in.ThreadID)
		for _, private := range append(ids, "VISION-A", "VISION-B", "private-ref", path) {
			require.NotContains(t, in.Prompt, private)
		}
		var p struct {
			Images []struct {
				Number int    `json:"image_no"`
				Text   string `json:"ocr_text"`
			}
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		expected := []string{"备机截图", "主机截图"}
		if calls == 3 {
			expected = []string{"主机截图"}
			require.NotContains(t, in.Prompt, "登录失败")
		}
		require.Equal(t, calls == 2, strings.Contains(in.Prompt, "previous_case"))
		require.Len(t, p.Images, len(expected))
		for i, im := range p.Images {
			require.Equal(t, i+1, im.Number)
			require.Equal(t, expected[i], im.Text)
		}
		return ask("time", "故障时间？"), nil
	})
	var out bytes.Buffer
	replayNSAG(t, c, turns, &out)
	require.Equal(t, 3, calls)
	require.Equal(t, 3, reads)
	require.Equal(t, 3, strings.Count(out.String(), `"stage":"image_ocr"`))
	require.Equal(t, 2, strings.Count(out.String(), `"stage":"replay_images","outcome":"current"`))
	require.Equal(t, 1, strings.Count(out.String(), `"stage":"replay_images","outcome":"previous","image_count":2`))
	require.Equal(t, 2, strings.Count(out.String(), `"image_numbers":[1,2]`))
	require.Equal(t, 1, strings.Count(out.String(), `"image_numbers":[1]`))
	require.NotContains(t, out.String(), "主机截图")
}

func TestNSAGReplayRecordsSelectedImageNumber(t *testing.T) {
	path, digest, _ := visualReplayFixture(t)
	turns, assets, err := readNSAGBundle(path, digest)
	require.NoError(t, err)
	turns[1].User = "第二张"
	c := setup(t)
	c.ComposeGuidance, c.Knowledge = true, fixture(t)
	require.NoError(t, assets.configure(&c, "", true))
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if len(in.Images) == 2 {
			return ask("affected_object", "请确认要查哪一张截图。"), nil
		}
		require.Len(t, in.Images, 1)
		return ask("time", "故障时间？"), nil
	})
	var out bytes.Buffer
	replayNSAG(t, c, turns[:2], &out)
	rows := strings.Split(strings.TrimSpace(out.String()), "\n")
	require.Len(t, rows, 2)
	require.Contains(t, rows[0], `"image_numbers":[1,2]`)
	require.Contains(t, rows[1], `"stage":"replay_images","outcome":"previous","image_count":1`)
	require.Contains(t, rows[1], `"image_numbers":[2]`)
}

func TestNSAGReplayDirectImagesRequireExplicitVisualSelection(t *testing.T) {
	path, digest, ids := visualReplayFixture(t)
	turns, assets, err := readNSAGBundle(path, digest)
	require.NoError(t, err)
	c := setup(t)
	ocr := filepath.Join(t.TempDir(), "tmp-20261218-test-ocr")
	require.Error(t, nsagImages(nil).configure(&c, ocr, true))
	require.NoError(t, nsagImages(nil).configure(&c, ocr, false))
	require.Nil(t, c.Image)
	require.Error(t, assets.configure(&c, ocr, false))
	require.Nil(t, c.Image, "missing OCR must not switch to direct mode")
	base := c
	require.NoError(t, assets.configure(&c, ocr, true))
	require.Nil(t, c.ImageOCR)
	require.Contains(t, c.Snapshot, "/images=direct")
	require.NoError(t, os.WriteFile(ocr, []byte("#!/bin/sh\nexit 1\n"), 0700))
	require.NoError(t, assets.configure(&base, ocr, false))
	require.NotNil(t, base.ImageOCR)
	require.Contains(t, base.Snapshot, "/images=ocr/")
	require.NotEqual(t, c.Snapshot, base.Snapshot)

	c.Knowledge = fixture(t)
	var files []string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.NotContains(t, in.Prompt, "ocr_text")
		require.NotContains(t, in.Prompt, "VISION-A")
		require.Len(t, in.Images, 2)
		files = in.Images
		for i, name := range files {
			data, err := os.ReadFile(name)
			require.NoError(t, err)
			require.Equal(t, assets[ids[1-i]], data)
			require.NotContains(t, in.Prompt, name)
		}
		return ask("time", "故障时间？"), nil
	})
	var out bytes.Buffer
	replayNSAG(t, c, turns[:1], &out)
	require.Len(t, files, 2)
	for _, name := range files {
		require.NoFileExists(t, name)
	}
	require.Contains(t, out.String(), "/images=direct")
	require.Contains(t, out.String(), `"stage":"replay_images","outcome":"current","image_count":2`)
	require.NotContains(t, out.String(), "image_ocr")
}

func TestNSAGReplayRequiresBoundModel(t *testing.T) {
	t.Setenv("SYSTEM_AES_KEY", strings.Repeat("z", 32))
	db := setup(t).DB
	m := types.Model{TenantID: 1, Name: "deepseek-flash", Source: types.ModelSourceRemote,
		Type: types.ModelTypeKnowledgeQA, Status: types.ModelStatusActive,
		Parameters: types.ModelParameters{BaseURL: "https://api.deepseek.com", APIKey: "test-only-value"}}
	require.NoError(t, db.Create(&m).Error)
	_, err := replayModel(t.Context(), db, 1, "channel", "deepseek")
	require.Error(t, err)
	cfg := types.CustomAgentConfig{AgentMode: types.AgentModeSmartReasoning, ModelID: m.ID}
	require.NoError(t, db.Model(&types.CustomAgent{}).Where("id=?", "agent").Update("config", cfg).Error)
	model, err := replayModel(t.Context(), db, 1, "channel", "deepseek")
	require.NoError(t, err)
	require.Equal(t, "deepseek", model.Provider)
	require.Zero(t, model.Timeout)
	require.True(t, model.APIKey == "test-only-value")
	_, err = replayModel(t.Context(), db, 2, "channel", "deepseek")
	require.Error(t, err)
	require.NoError(t, db.Table("im_channels").Where("id=?", "channel").Update("enabled", false).Error)
	_, err = replayModel(t.Context(), db, 1, "channel", "deepseek")
	require.Error(t, err)
}
