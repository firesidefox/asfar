package aftersales

import (
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/stretchr/testify/require"
)

func TestRedirectProbeScope(t *testing.T) {
	old := catalog.Observation{ProductID: "nsag", ObjectRef: "nsag-1", Role: "current",
		Version: "7.0.29.1", VersionStatus: "confirmed", At: 99, Source: "old"}
	const prefix = "还是同一对网关，先不查心跳，改查"
	const backend = "主机到后端 ping 不通，备机 ping 正常。"
	for _, tc := range []struct {
		name, text string
		change     func(*conversation, *ingress.Message, *modelInput)
	}{
		{"same", prefix + backend, nil},
		{"reverse", "同一对网关，暂时不查后端访问，转查两台心跳中断。", func(c *conversation, _ *ingress.Message, _ *modelInput) { c.Original = backend }},
		{"different", "另一对网关，先不查心跳，改查" + backend, nil},
		{"mixed", prefix + backend + "再查 AISG。", nil},
		{"ambiguous", prefix + "心跳和后端都不通。", nil},
		{"upgrade", prefix + "升级到 7.0.29.2 后" + backend, nil},
		{"another", prefix + backend + "另一个问题。", nil},
		{"patch", "同一对网关，版本更正为 7.0.29.2patch005，先不查心跳，改查" + backend, nil},
		{"expired", prefix + backend, func(_ *conversation, m *ingress.Message, _ *modelInput) { m.CreatedAt += 600001 }},
		{"quote", prefix + backend, func(_ *conversation, m *ingress.Message, _ *modelInput) { m.Quoted = true }},
		{"two-devices", prefix + backend, func(c *conversation, _ *ingress.Message, _ *modelInput) { c.Site = append(c.Site, old) }},
		{"different-version", prefix + backend, func(_ *conversation, _ *ingress.Message, p *modelInput) {
			p.Site = catalog.Observations{{ProductID: "nsag", ObjectRef: old.ObjectRef, Role: "current", Version: "7.0.29.2", Source: "this", At: 101}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prev := conversation{LastComposed: true, AskedAt: 100, Original: "两台 NSAG 心跳超时", Site: catalog.Observations{old}}
			msg := ingress.Message{Text: tc.text, CreatedAt: 101}
			p := modelInput{MessageRef: "this", Products: []retrieval.ProductInfo{{ID: "nsag"}, {ID: "aisg"}}}
			if tc.change != nil {
				tc.change(&prev, &msg, &p)
			}
			before := p.Site
			got := p.redirectProbe(msg, prev)
			switch tc.name {
			case "same":
				require.Equal(t, backend, got)
				require.Equal(t, prev.Site, p.Site)
			case "reverse":
				require.Equal(t, "两台心跳中断。", got)
				require.Equal(t, prev.Site, p.Site)
			default:
				require.Empty(t, got)
				require.Equal(t, before, p.Site)
			}
		})
	}
}

func TestProbeTargetContrast(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  probeTarget
	}{
		{"双机热备心跳断开", peerLink},
		{"两台 NSAG 页面提示心跳中断，如何排查？", peerLink},
		{"两台 NSAG 虚拟机心跳断开。", peerLink},
		{"计划明晚切换但现在心跳中断。", peerLink},
		{"主备心跳超时但后端正常。", peerLink},
		{"后端正常但是两端心跳断开。", peerLink},
		{"心跳正常但后端 ping 不通。", applicationEndpoint},
		{"后端 ping 不通但两台网关心跳正常。", applicationEndpoint},
		{"心跳超时但后端也不通。", bothLinks},
		{"心跳断开，后端 ping 也超时。", bothLinks},
		{"心跳超时但后端正常时也有丢包。", bothLinks},
		{"心跳超时但后端是否正常？", unspecified},
		{"主备心跳超时但是否后端也不通还没核实。", unspecified},
		{"后端 ping 不通但是已确认心跳正常。", applicationEndpoint},
		{"主备心跳超时但尚未确认后端正常。", unspecified},
		{"主备心跳正常但有时丢包，后端 ping 不通。", bothLinks},
		{"拟首次组建双机热备，心跳口怎么接？", unspecified},
		{"计划断开心跳线做主备切换演练。", unspecified},
		{"演练时准备断开心跳链路。", unspecified},
		{"如果主备心跳中断会切换吗？", unspecified},
		{"计划断开心跳线做演练，但现在后端 ping 不通。", applicationEndpoint},
		{"后端连接中断。", unspecified},
	} {
		t.Run(tc.input, func(t *testing.T) {
			target := diagnosticTarget(tc.input)
			require.Equal(t, tc.want, target)
			const peer, app = "请核对心跳口。", "先查后端访问日志。"
			require.Equal(t, tc.want == peerLink, target.unrelatedPassage(app))
			require.Equal(t, tc.want == applicationEndpoint, target.unrelatedPassage(peer))
			if tc.want == peerLink {
				require.Equal(t, "target_mismatch", target.rejection(app, tc.input))
				require.Empty(t, target.rejection(peer, tc.input))
			}
			if tc.want == applicationEndpoint {
				require.Equal(t, "target_mismatch", target.rejection(peer, tc.input))
				require.Empty(t, target.rejection(app, tc.input))
			}
		})
	}
}

func TestProbeTargetContrastFollowup(t *testing.T) {
	const both = "主备心跳断开，后端 ping 不通。"
	for _, tc := range []struct {
		reply string
		want  probeTarget
	}{
		{"后端恢复正常但心跳仍然断开。", peerLink},
		{"心跳恢复正常但后端仍然不通。", applicationEndpoint},
		{"主备心跳还是中断，但后端是否正常？", bothLinks},
	} {
		require.Equal(t, tc.want != bothLinks, probeResult(bothLinks, tc.reply), tc.reply)
		require.Equal(t, tc.want, currentProbe(both, []string{tc.reply}), tc.reply)
	}
}
