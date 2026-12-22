package gitknowledge

import (
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/stretchr/testify/require"
)

const portPath = "00_产品事实/系统管理/系统内部网络.md"
const portHeader = "# 端口映射表\n\n" +
	"| 监听地址 | 作用 | 所属容器 | 所属服务 | API 网关路由 | 备注 |\n" +
	"|---|---| --- |---|---|---|\n"

func TestPortTableOnlyPublishesLocalPort(t *testing.T) {
	f := setup(t)
	const row = "| http://127.0.0.1:53127 | 管理端口 | one/two | admin | | |\n"
	body := portHeader + row +
		"| https://[::1]:65535 | 管理端口 | three | admin | | token=never-show |\n" +
		"| https://localhost:1 | 数据端口 | four | local | | |\n"
	for _, cell := range []string{"127.0.0.1:53128/", "127.0.0.1:53128?token=never-show",
		"user:never-show@127.0.0.1:53128", "127.0.0.1:53128#ref", "127.0.0.1:0",
		"localhost:65536", "localhost.example.org:53128", "192.168.1.1:53128", "localhost:53128 suffix"} {
		body += "| https://" + cell + " | 示例 | other | | | |\n"
	}
	body += "| - | http://127.0.0.1:53128 | other | | | |\n\n" +
		"# 其他表\n" + row + "\n```md\n" + portHeader + row + "```\n" +
		"-----BEGIN PRIVATE KEY-----\nnever-show\n-----END PRIVATE KEY-----\n"
	f.write(portPath, strings.ReplaceAll(body, "\n", "\r\n"))
	f.write(manual, body)
	got, err := f.sync(f.commit())
	require.NoError(t, err)
	safe := string(f.document(got.Paths[portPath]).Metadata)
	require.Contains(t, safe, "| 本机端口 53127 | 管理端口 | one/two |")
	require.Contains(t, safe, "本机端口 65535")
	require.Contains(t, safe, "本机端口 1 |")
	require.Equal(t, 3, strings.Count(safe, "本机端口"))
	for _, v := range []string{"never-show", "://", "localhost", "127.0.0.1", "192.168", "::1", "53128", "65536"} {
		require.NotContains(t, safe, v)
	}
	require.NotContains(t, string(f.document(got.Paths[manual]).Metadata), "53127")
}

func TestPortTableDistinguishesListenerScopeFromReachability(t *testing.T) {
	const body = portHeader +
		"| http://127.0.0.1:60000    | API 网关管理端口 | kong/apisix | kong_admin/apisix_admin | | |\n" +
		"| https://0.0.0.0:60443    | 管理 Web/API HTTPS 入口 | kong/apisix | kong/apisix | | |\n" +
		"| http://[::]:65535 | 转发 | web | http | | token=never-show |\n" +
		"| tcp://0.0.0.0:53955 | 服务 | one | tcp | | |\n" +
		"| udp://0.0.0.0:53955 | 服务 | one | udp | | |\n" +
		"| udp://127.0.0.1:53127 | 本机接口 | one | udp | | |\n"
	safe := privacy.RepositoryText(localPorts(body))
	require.Contains(t, safe, "| 本机端口 60000    | API 网关管理端口 | kong/apisix |")
	require.Contains(t, safe, "| 通配监听端口 60443    | 管理 Web/API HTTPS 入口 | kong/apisix |")
	require.Contains(t, safe, "| 通配监听端口 65535 | 转发 |")
	require.Equal(t, 2, strings.Count(safe, "通配监听端口 53955"))
	require.Contains(t, safe, "本机端口 53127")
	for _, v := range []string{"127.0.0.1", "0.0.0.0", "[::]", "://", "never-show", "公网", "对外开放"} {
		require.NotContains(t, safe, v)
	}
	require.NotContains(t, privacy.RepositoryText(body), "60443")
}

func TestPortTableRejectsAmbiguousWildcardListeners(t *testing.T) {
	body := portHeader
	for _, cell := range []string{"0.0.0.0:10000-59999", "tcp://0.0.0.0:53128-53129",
		"udp://0.0.0.0:65536", "ssh://0.0.0.0:0", "tcp://user:never-show@0.0.0.0:53128",
		"https://0.0.0.0:53128/", "https://0.0.0.0:53128?token=never-show",
		"tcp+ssl://[::]:53128#ref", "custom://0.0.0.0:53128", "0.0.0.0.example.org:53128"} {
		body += "| " + cell + " | 测试 | example | service | | |\n"
	}
	body += "| - | https://0.0.0.0:53128 | example | service | | |\n"
	safe := privacy.RepositoryText(localPorts(body))
	for _, v := range []string{"通配监听端口", "本机端口", "0.0.0.0", "[::]", "10000", "53128", "never-show"} {
		require.NotContains(t, safe, v)
	}
}

func TestPortTableRequiresExactSectionAndColumns(t *testing.T) {
	const row = "| https://localhost:53127 | 端口 | component | admin | | |\n"
	for _, header := range []string{"", "#" + portHeader, "```md\n" + portHeader, "<!--\n" + portHeader,
		strings.Replace(portHeader, "作用", "用途", 1),
		strings.Replace(portHeader, "端口映射表", "示例", 1),
		strings.Replace(portHeader, "|---|", "broken", 1)} {
		require.Equal(t, header+row, localPorts(header+row))
	}
	for _, malformed := range []string{"| http://localhost:53127 |\n", "http://localhost:53127\n", "| http://localhost:53127 | a | b | c | d | e | f |\n"} {
		require.Equal(t, portHeader+malformed, localPorts(portHeader+malformed))
	}
}

func TestPortTableRebuildsOnlyVerifiedLegacyImportOnce(t *testing.T) {
	f := setup(t)
	const body = portHeader + "| https://127.0.0.1:53127 | 管理端口 | one/two | admin | | |\n"
	f.write(manual, "无关手册")
	f.write(portPath, body)
	sha := f.commit()
	got, err := f.sync(sha)
	require.NoError(t, err)
	id := got.Paths[portPath]
	// Recreate a pre-projection row. A metadata edit alone must not force an overwrite.
	require.NoError(t, f.db.Exec("UPDATE knowledges SET custom_metadata=json_remove(custom_metadata,'$.git_port_format') WHERE id=?", id).Error)
	_, err = f.sync(sha)
	require.ErrorIs(t, err, ErrConflict)
	var prior source
	require.NoError(t, f.db.Take(&prior, "knowledge_id=?", id).Error)
	old := privacy.RepositoryText(body)
	require.NoError(t, f.db.Exec("UPDATE chunks SET content=?,source_content=? WHERE knowledge_id=?", old, old, id).Error)
	prior.Fingerprint, err = prior.fingerprint(f.db)
	require.NoError(t, err)
	require.NoError(t, f.db.Save(&prior).Error)
	_, err = Check(f.ctx, f.db, "kb", f.repo, sha)
	require.ErrorIs(t, err, ErrNeedsWrite)
	var count int64
	require.NoError(t, f.db.Table("chunks").Where("knowledge_id=? AND content LIKE ?", id, "%53127%").Count(&count).Error)
	require.Zero(t, count)
	upgraded, err := f.sync(sha)
	require.NoError(t, err)
	require.Equal(t, 1, upgraded.Updated)
	require.Equal(t, 1, upgraded.Unchanged)
	require.Equal(t, got.Paths, upgraded.Paths)
	require.Contains(t, string(f.document(id).Metadata), "本机端口 53127")
	require.NoError(t, f.db.Table("chunks").Where("knowledge_id=? AND content LIKE ?", id, "%53127%").Count(&count).Error)
	require.EqualValues(t, 1, count)
	_, err = Check(f.ctx, f.db, "kb", f.repo, sha)
	require.NoError(t, err)
	again, err := f.sync(sha)
	require.NoError(t, err)
	require.Equal(t, 2, again.Unchanged)
	f.write(portPath, strings.Replace(body, "53127", "53129", 1))
	updated, err := f.sync(f.commit())
	require.NoError(t, err)
	require.Equal(t, 1, updated.Updated)
	require.Contains(t, string(f.document(id).Metadata), "本机端口 53129")
	require.NotContains(t, string(f.document(id).Metadata), "53127")
	f.write(portPath, "")
	removed, err := f.sync(f.commit())
	require.NoError(t, err)
	require.Equal(t, 1, removed.Removed)
	require.NotContains(t, removed.Paths, portPath)
	var n int64
	require.NoError(t, f.db.Table("lite_embeddings").Where("knowledge_id=?", id).Count(&n).Error)
	require.Zero(t, n)
}

func TestPortTableUpgradesV1WithoutGitChanges(t *testing.T) {
	f := setup(t)
	const original = portHeader + "| https://0.0.0.0:60443 | 管理 Web/API HTTPS 入口 | gateway | web | | |\n"
	f.write(manual, "无关手册")
	f.write(portPath, original)
	sha := f.commit()
	initial, err := f.sync(sha)
	require.NoError(t, err)
	id := initial.Paths[portPath]
	// Restore a verified v1 import, where URL redaction removed the port.
	old := privacy.RepositoryText(original)
	require.NoError(t, f.db.Exec("UPDATE knowledges SET custom_metadata=json_set(custom_metadata,'$.git_port_format','local-port-v1'), metadata=json_set(metadata,'$.content',?) WHERE id=?", old, id).Error)
	require.NoError(t, f.db.Exec("UPDATE chunks SET content=?,source_content=? WHERE knowledge_id=?", old, old, id).Error)
	var prior source
	require.NoError(t, f.db.Take(&prior, "knowledge_id=?", id).Error)
	prior.Fingerprint, err = prior.fingerprint(f.db)
	require.NoError(t, err)
	require.NoError(t, f.db.Save(&prior).Error)
	_, err = Check(f.ctx, f.db, "kb", f.repo, sha)
	require.ErrorIs(t, err, ErrNeedsWrite)
	require.NotContains(t, string(f.document(id).Metadata), "60443")
	report, err := f.sync(sha)
	require.NoError(t, err)
	require.Equal(t, initial.Paths, report.Paths)
	require.Equal(t, 1, report.Updated)
	require.Equal(t, 1, report.Unchanged)
	require.Contains(t, string(f.document(id).Metadata), "通配监听端口 60443")
	again, err := Check(f.ctx, f.db, "kb", f.repo, sha)
	require.NoError(t, err)
	require.Equal(t, 2, again.Unchanged)
}
