package gitlinks

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGitLinksKeepOnlyRelativeDocumentIdentity(t *testing.T) {
	const source = "docs/guide/intro.md"
	body := []byte("[入口](../密码机/开关%20位置.md#网络-TEST)\n" +
		"[另章](../密码机/开关%20位置.md#other) [重复](../密码机/开关%20位置.md#网络-test) [跨目录](local.md) [自己](intro.md#other)\n" +
		"[受限](../private.md) [绝对](/docs/secret.md) [站外](//example.test/secret.md)\n" +
		"[网址](https://example.test/test.md) [带口令](test.md?token=value) [带空查询](test.md?)\n" +
		"[越界](../../../docs/bad.md) [反斜杠](..%5cbad.md) [无路径](#x) ![插图](pic.md)\n" +
		"[解码后越界](..%2F..%2F..%2Foutside.md) [绝对](%2Fhidden.md)\n" +
		"`[代码](sample.md)`\n\n~~~\n[代码](more.md)\n~~~\n")
	ok := func(s string) bool { return s != "docs/private.md" }
	raw := Encode(source, body, ok)
	for _, s := range []string{"密码机", "网络", "intro.md", "token", "other", "local.md", "example.test"} {
		require.NotContains(t, string(raw), s)
	}
	var m Metadata
	require.NoError(t, json.Unmarshal(raw, &m))
	require.Equal(t, []Link{
		{Target: Key("docs/密码机/开关 位置.md"), Heading: Key("网络-test")},
		{Target: Key("docs/密码机/开关 位置.md"), Heading: Key("other")},
		{Target: Key("docs/guide/local.md")},
	}, m.Links)
	require.Equal(t, raw, Encode(source, body, ok))
	require.Nil(t, Encode(source, []byte("[外链](https://example.test)"), ok))
	require.Nil(t, Encode(source, body, func(string) bool { return false }))
	require.NotEqual(t, Encode(source, body, ok), Encode(strings.Replace(source, "guide", "other", 1), body, ok))
}
