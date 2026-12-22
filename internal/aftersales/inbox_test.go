package aftersales_test

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/stretchr/testify/require"
)

func TestInboxPasswordLoginMethodWithoutValues(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	var got string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		var p struct{ Message string }
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		got = p.Message
		return ask("product", "请确认产品。"), nil
	})
	s := open(t, c)
	for i, tc := range []struct{ text, want string }{
		{"用口令登录。", "用口令。"},
		{"使用密码登录", "用口令。"},
		{"只从内网访问另一台管理台，口令登录。", "只从内网访问另一台管理台，用口令。"},
		{"不用 UKey； 密码登录.", "不用 UKey；用口令。"},
		{"内网访问另一台管理台，管理员用口令登录。有人建议配反向代理，先查什么？", "内网访问另一台管理台，管理员用口令。有人建议配反向代理，先查什么？"},
		{"管理员使用密码登录。token=Demo123", "管理员用口令。" + types.RedactedMemoryPlaceholder},
		{"管理员用口令登录=Demo123。还有问题。", ""},
		{"管理员用口令登录失败。怎么查？", ""},
		{"管理员用口令登录Demo123。怎么查？", ""},
		{"PaSsWoRd=Demo123,用密码登录。", types.RedactedMemoryPlaceholder + ",用口令。"},
		{"口令：Demo123，密码登录。", types.RedactedMemoryPlaceholder + "，用口令。"},
		{"口令登录=Demo123", ""},
		{"用密码登录123。", ""},
		{"用口令登录AaBb。", ""},
		{"口令登录，密码=Demo123", ""},
		{"密码是用口令登录。", ""},
		{"PASSWORD=口令登录。", ""},
		{"口令登录失败。", ""},
		{"请问用口令登录？", ""},
		{"浏览器报 ERR_SSL_CLIENT_AUTH_NO_COMMON_ALGORITHMS，怎么办？", "浏览器报 ERR_SSL_CLIENT_AUTH_NO_COMMON_ALGORITHMS，怎么办？"},
		{"导入证书后提示密码机异常，怎么排查？", "导入证书后提示密码机异常，怎么排查？"},
		{"token=ERR_SSL_CLIENT_AUTH_NO_COMMON_ALGORITHMS", ""},
		{"密码机-Demo123", ""},
	} {
		id := strconv.Itoa(i)
		got = ""
		receive(t, s, message(id, id, tc.text, int64(100+i)))
		process(t, s)
		deliver(t, s, "sent")
		if tc.want == "" {
			tc.want = privacy.Text(tc.text)
			require.Contains(t, tc.want, types.RedactedMemoryPlaceholder)
		}
		require.Equal(t, tc.want, got, tc.text)
	}
}
