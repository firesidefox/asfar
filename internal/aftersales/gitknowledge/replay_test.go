package gitknowledge

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/types"
	"github.com/stretchr/testify/require"
)

func TestReplayFilesFrozenAllowlist(t *testing.T) {
	f := setup(t)
	const skill = ".agents/skills/example/"
	want := map[string]string{
		manual:                         "# Manual\r\n\r\nhttps://example.invalid/guide\r\n**Body**\r\n",
		"AGENTS.md":                    "Reference only.\n",
		"README.md":                    "Contents\n",
		skill + "SKILL.md":             "# Workflow\n",
		skill + "references/notes.md":  "Notes\n",
		skill + "references/info.json": "{\n  \"items\": []\n}\n",
	}
	for name, body := range want {
		f.write(name, body)
	}
	for _, name := range []string{"20_研发工作/private.md", "10_现场支持/scripts/test.md", "10_现场支持/_素材/test.md",
		"00_产品事实/AGENTS.md", ".agents/README.md", skill + "README.md", skill + "scripts/a.md",
		skill + "references/.hidden.md", skill + "references/scripts/test.md", skill + "references/demo.py",
		skill + "references/_素材/image.md", skill + "references/tool.json.exe", skill + "references/data.png"} {
		f.write(name, "excluded")
	}
	f.write(skill+"references/binary.md", "bad\x00data")
	f.write(skill+"references/oversized.json", strings.Repeat("x", 800001))
	f.write(skill+"references/executable.md", "not an ordinary file")
	require.NoError(t, os.Chmod(filepath.Join(f.work, skill+"references/executable.md"), 0700))
	require.NoError(t, os.Symlink("notes.md", filepath.Join(f.work, skill+"references/link.md")))
	sha := f.commit()
	r, err := f.sync(sha)
	require.NoError(t, err)
	require.Len(t, r.Paths, 1)
	f.write(manual, "working tree edit")
	f.write("AGENTS.md", "later instructions")
	second := f.commit()
	for _, bad := range []string{"HEAD", sha[:8], "--all", r.Blobs[manual], second} {
		got, err := ReplayFiles(f.ctx, f.db, 42, "kb", f.repo, bad)
		require.Error(t, err)
		require.Nil(t, got)
	}
	for _, rejected := range []struct {
		tenant uint64
		kb     string
	}{{43, "kb"}, {42, "other"}, {0, "kb"}} {
		got, err := ReplayFiles(context.Background(), f.db, rejected.tenant, rejected.kb, f.repo, sha)
		require.Error(t, err)
		require.Nil(t, got)
	}
	// Read-only mode must never try to migrate the DB or refresh a document.
	require.NoError(t, f.db.Exec("PRAGMA query_only=ON").Error)
	got, err := ReplayFiles(context.Background(), f.db, 42, "kb", f.repo, sha)
	require.NoError(t, err)
	require.Equal(t, want, got)
}

func TestReplayFilesRejectStaleAndEditedSources(t *testing.T) {
	f := setup(t)
	const stale = "10_现场支持/stale.md"
	const removed = "10_现场支持/removed.md"
	const edited = "10_现场支持/edited.md"
	const disabled = "10_现场支持/disabled.md"
	const changedChunk = "10_现场支持/chunk.md"
	const forged = "10_现场支持/forged.md"
	for _, name := range []string{manual, stale, removed, edited, disabled, changedChunk, forged} {
		f.write(name, "Document "+name+"\n")
	}
	f.write("README.md", "before")
	original := f.commit()
	report, err := f.sync(original)
	require.NoError(t, err)
	f.write(stale, "new unsynchronized body")
	f.write("10_现场支持/not-registered.md", "unregistered")
	f.write("README.md", "after")
	changed := f.commit()
	require.NoError(t, f.db.Delete(&types.Knowledge{}, "id=?", report.Paths[removed]).Error)
	require.NoError(t, f.db.Model(&types.Knowledge{}).Where("id=?", report.Paths[edited]).Update("title", "edited").Error)
	require.NoError(t, f.db.Model(&types.Knowledge{}).Where("id=?", report.Paths[disabled]).Update("enable_status", "disabled").Error)
	require.NoError(t, f.db.Model(&types.Chunk{}).Where("knowledge_id=?", report.Paths[changedChunk]).Update("content", "edited").Error)
	// A matching path/blob in the mapping must not turn an unrelated DB document into a source.
	require.NoError(t, f.db.Model(&source{}).Where("path=?", forged).Updates(map[string]any{
		"path": "10_现场支持/not-registered.md", "blob": f.git("rev-parse", changed+":10_现场支持/not-registered.md"),
	}).Error)
	got, err := ReplayFiles(f.ctx, f.db, 42, "kb", f.repo, changed)
	require.NoError(t, err)
	require.Equal(t, map[string]string{manual: "Document " + manual + "\n", "README.md": "after"}, got)
	require.NoError(t, f.db.Model(&types.Chunk{}).Where("knowledge_id=?", report.Paths[manual]).Update("is_enabled", false).Error)
	got, err = ReplayFiles(f.ctx, f.db, 42, "kb", f.repo, changed)
	require.ErrorIs(t, err, ErrConflict)
	require.Nil(t, got)
}
