package gitknowledge

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/firesidefox/asfar/internal/types"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func (f *fixture) syncReferences(commit string) (n int, err error) {
	err = f.db.Transaction(func(tx *gorm.DB) error {
		var e error
		n, e = SyncReferences(f.ctx, tx, 42, "kb", f.repo, commit)
		return e
	})
	return
}

func TestReferencesSeparateAndSanitized(t *testing.T) {
	f := setup(t)
	read := func() map[string]string {
		refs, err := ReadReferences(f.ctx, f.db, 42, "kb")
		require.NoError(t, err)
		return refs
	}
	require.Nil(t, read())
	const skill = ".agents/skills/nsag-client-support/"
	const facts = "00_产品事实/产品模块/"
	const run = "10_现场支持/售后支持/Runbook/"
	const cve = run + "安全与漏洞/CVE影响评估/_证据/"
	names := []string{"AGENTS.md", "README.md", skill + "SKILL.md", skill + "references/config.md",
		facts + "_MODULE_REGISTRY.toml", facts + "DMS/_FACTS.toml", "00_产品事实/说明/source-material/source.md",
		run + "归档/_素材/示例.md", run + "License与授权/_素材/license-release-manufacturer-catalog.json",
		cve + "CVE-2025-12345-20251111.json"}
	for _, name := range names {
		f.write(name, "资料内容\n设备 10.0.0.12\npassword=VerySecret\n-----BEGIN PRIVATE KEY-----\nVerySecret\n-----END PRIVATE KEY-----")
	}
	for _, name := range []string{manual, "20_研发工作/source-material/private.md", "10_现场支持/scripts/_素材/install.md",
		"10_现场支持/_素材/tool.sh", "10_现场支持/_素材/img.png", "10_现场支持/_素材/hidden.json", cve + "other.json",
		cve + "nested/CVE-2025-12345.json", "00_产品事实/_FACTS.toml", facts + "DMS/deep/_FACTS.toml",
		skill + "references/release-component-index.json", skill + "references/tmp/data.md",
		".agents/skills/other/SKILL.md", skill + "scripts/readme.md"} {
		f.write(name, "排除")
	}
	f.write(skill+"references/binary.md", "test\x00binary")
	f.write(skill+"references/execute.md", "executable")
	require.NoError(t, os.Chmod(filepath.Join(f.work, skill+"references/execute.md"), 0700))
	require.NoError(t, os.Symlink("config.md", filepath.Join(f.work, skill+"references/link.md")))
	commit := f.commit()
	report, err := f.sync(commit)
	require.NoError(t, err)
	require.Len(t, report.Paths, 1)
	require.Contains(t, report.Paths, manual)
	n, err := f.syncReferences(commit)
	require.NoError(t, err)
	require.Equal(t, len(names), n)
	got := read()
	require.Len(t, got, len(names))
	for _, name := range names {
		require.Contains(t, got[name], "资料内容", name)
		require.NotContains(t, got[name], "VerySecret")
		require.NotContains(t, got[name], "10.0.0.12")
	}
	other, err := ReadReferences(f.ctx, f.db, 42, "other")
	require.NoError(t, err)
	require.Nil(t, other)
	_, err = ReadReferences(context.WithValue(f.ctx, types.TenantIDContextKey, uint64(43)), f.db, 42, "kb")
	require.Error(t, err)
}

func TestReferencesIncrementalAndTamperChecks(t *testing.T) {
	f := setup(t)
	f.write("AGENTS.md", "old")
	f.write("README.md", "kept")
	first := f.commit()
	n, err := f.syncReferences(first)
	require.NoError(t, err)
	require.Equal(t, 2, n)
	require.NoError(t, f.db.Exec(`CREATE TRIGGER reject_rewrites BEFORE UPDATE ON support_git_references
		WHEN NEW.blob = OLD.blob BEGIN SELECT RAISE(ABORT, 'unchanged'); END`).Error)
	n, err = f.syncReferences(first)
	require.NoError(t, err)
	require.Equal(t, 2, n)
	f.write("AGENTS.md", "updated")
	require.NoError(t, os.Remove(filepath.Join(f.work, "README.md")))
	second := f.commit()
	n, err = f.syncReferences(second)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	got, err := ReadReferences(f.ctx, f.db, 42, "kb")
	require.NoError(t, err)
	require.Equal(t, map[string]string{"AGENTS.md": "updated"}, got)
	require.NoError(t, f.db.Exec("DROP TRIGGER reject_rewrites").Error)
	require.NoError(t, f.db.Exec("UPDATE support_git_references SET content='modified'").Error)
	got, err = ReadReferences(f.ctx, f.db, 42, "kb")
	require.ErrorIs(t, err, ErrConflict)
	require.Nil(t, got)
	_, err = f.syncReferences(second)
	require.ErrorIs(t, err, ErrConflict)
	var row gitReference
	require.NoError(t, f.db.Take(&row).Error)
	row.Path = "10_现场支持/_素材/../unexpected.md"
	require.NoError(t, f.db.Exec("UPDATE support_git_references SET path=?, fingerprint=?", row.Path, row.fingerprint()).Error)
	_, err = ReadReferences(f.ctx, f.db, 42, "kb")
	require.ErrorIs(t, err, ErrConflict)
}

func TestReferencesWithdrawBinaryReplacement(t *testing.T) {
	f := setup(t)
	f.write("README.md", "old")
	first := f.commit()
	n, err := f.syncReferences(first)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	f.write("README.md", "binary\x00replacement")
	n, err = f.syncReferences(f.commit())
	require.NoError(t, err)
	require.Zero(t, n)
	refs, err := ReadReferences(f.ctx, f.db, 42, "kb")
	require.NoError(t, err)
	require.Nil(t, refs)
	_, err = f.syncReferences("HEAD")
	require.Error(t, err)
}

func TestReferencePathTokenBoundary(t *testing.T) {
	for _, name := range []string{
		"00_产品事实/产品模块/PPS/source-material/2026-05-18-pps-risk-aware-reauth-source-consolidation/金网-风险感知-重认证-奇安信.md",
		"00_产品事实/系统管理/source-material/2026-05-18-log-disk-cleanup-source-consolidation/NSAG日志清理方案-防止磁盘爆满.md",
	} {
		require.True(t, auxiliaryPath(name), name)
	}
	const token = "sk-Synthetic01234567"
	require.False(t, safePath(token+".md"))
	for _, prefix := range []string{"", "项目", "note-", "note_", "notes/", "risk-", "disk-"} {
		require.False(t, auxiliaryPath("10_现场支持/_素材/"+prefix+token+".md"), prefix)
	}
}
