package aftersales_test

import (
	"context"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/aftersales/clientsource"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestSourceSnapshotRespectsModuleAndQueryWithdrawal(t *testing.T) {
	c := scopedClientSources(t)
	now := int64(1000)
	c.Clock = func() time.Time { return time.UnixMilli(now) }
	var reads []string
	c.ModuleSource = func(_ context.Context, module, term string) ([]clientsource.Hit, error) {
		reads = append(reads, module)
		return []clientsource.Hit{{Repo: module, File: "login.go", Line: 12, Commit: "abc123def456"}}, nil
	}
	var disabled bool
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		for _, module := range []string{"spa", "pps", "vpn", "apisix"} {
			raw, status := callTool(t, in.MCP, in.MCP.Token, "query_module_source",
				map[string]any{"product_id": "nsag", "module": module, "query": "dispatchLogin"})
			require.Equal(t, 200, status)
			if disabled {
				require.Contains(t, raw, "tool not found")
			} else {
				require.NotContains(t, raw, "tool not found")
			}
		}
		return ask("purpose", "请确认本次要核对的模块和使用场景。"), nil
	})
	s := open(t, c)
	for _, step := range []struct {
		id, reply, text string
		disabled        bool
		modules         []string
	}{
		{"a", "", "NSAG 7.0.29.2，请查源码快照中 dispatchLogin、apps、ERR_VPN_RUN、apisixInit 的位置。", false, nil},
		{"b", "a", "查 SPA 模块。", false, []string{"spa"}},
		{"c", "b", "更正，不是 SPA，是 VPN。", false, []string{"vpn"}},
		{"d", "c", "登录时报错。", false, []string{"vpn"}},
		{"e", "d", "比较 PPS 和 APISIX 两处。", false, []string{"pps", "apisix"}},
		{"f", "e", "这次不要再查源码了，给我排查建议。", true, nil},
		{"g", "f", "登录时遇到。", true, nil},
		{"h", "g", "现在请查 SPA 源码。", false, []string{"spa"}},
		{"start", "", "NSAG 7.0.29.2，请查 SPA 源码快照中 dispatchLogin 的位置。", false, []string{"spa"}},
		{"withdraw", "start", "先不要看网关源码。", true, nil},
		{"clarify", "withdraw", "补充一下，还是 SPA 模块。", true, nil},
		{"unchanged", "clarify", "也不要修改源码。", true, nil},
		{"resume", "unchanged", "现在请定位 VPN 源码，不要修改源码。", false, []string{"vpn"}},
		{"i", "", "NSAG 7.0.29.2，暂时不用查 VPN 源码快照，dispatchLogin 报错。", true, nil},
		{"manual", "", "NSAG 7.0.29.2 SPA 模块 dispatchLogin 报错，我没有源码快照，请只按手册排查。", true, nil},
		{"release", "", "NSAG 7.0.29.2 请查 SPA 源码中 dispatchLogin 的位置。", false, nil},
		{"snapshot", "release", "现在请查 SPA 源码快照。", false, []string{"spa"}},
		{"narrow", "snapshot", "只看现场版本对应的源码，不查快照。", true, nil},
		{"more", "narrow", "补充一下，还是 SPA 模块。", true, nil},
		{"allow", "more", "现在可以查快照。", false, []string{"spa"}},
		{"manualOnly", "allow", "只按手册排查。", true, nil},
		{"pair", "", "NSAG 7.0.29.2，请查源码快照中的 dispatchLogin，只查询 SPA 模块和 PPS 模块。", false, []string{"spa", "pps"}},
		{"same", "pair", "现场版本还是 7.0.29.2。", false, []string{"spa", "pps"}},
		{"omit", "same", "这次不要查 PPS 模块。", false, []string{"spa"}},
		{"specific", "omit", "只看当前 7.0.29.2 对应的源码。", true, nil},
		{"extra", "specific", "仍然是 SPA 模块。", true, nil},
		{"except", "", "NSAG 7.0.29.2，请查 SPA 模块源码快照中 dispatchLogin 的位置，不要查 VPN 和 PPS 模块。", false, []string{"spa"}},
		{"installed", "except", "这次只看现场安装版本对应的源码。", true, nil},
		{"again", "installed", "现在可以查 SPA 模块源码快照了。", false, []string{"spa"}},
		{"pin", "again", "只查 7.0.29.2 版本对应的源码。", true, nil},
		{"releaseOnly", "", "NSAG 7.0.29.2，请查 SPA 模块源码定位 dispatchLogin。", false, nil},
		{"deny", "releaseOnly", "别查 VPN 和 PPS 模块的源码快照。", false, nil},
		{"still", "deny", "仍然是 SPA 模块。", false, nil},
	} {
		now += 1000
		reads, disabled = nil, step.disabled
		m := message(step.id, "one", step.text, now-10)
		if step.reply != "" {
			m.Quoted, m.ReplyToBot, m.QuotedID = true, true, "out-"+step.reply
		}
		receive(t, s, m)
		process(t, s)
		deliver(t, s, "sent")
		require.Equal(t, step.modules, reads, step.id)
	}
}
