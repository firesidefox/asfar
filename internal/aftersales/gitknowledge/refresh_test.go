package gitknowledge

import (
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestSyncRefreshExactBlobsOnly(t *testing.T) {
	f := setup(t)
	const ref = "00_产品事实/产品模块/RMS/_素材/认证.md"
	const other = "00_产品事实/其他手册.md"
	const body = "管理员登录方式（口令 vs UKey 证书）。账号密码登录走 HTTPS 反代。\n密码机配置与密钥不落地。ERR_SSL_CLIENT_AUTH_NO_COMMON_ALGORITHMS。\n密码=VerySecret"
	f.write(manual, body)
	f.write(other, "未选择。"+body)
	f.write(ref, "参考资料。"+body)
	sha := f.commit()
	first, err := f.sync(sha)
	require.NoError(t, err)
	_, err = f.syncReferences(sha)
	require.NoError(t, err)
	// Simulate verified imports made by the older filter.
	legacy := privacy.Text(body)
	for _, name := range []string{manual, other} {
		id := first.Paths[name]
		meta, err := types.NewManualKnowledgeMetadata(legacy, types.ManualKnowledgeStatusPublish, 1).ToJSON()
		require.NoError(t, err)
		require.NoError(t, f.db.Exec("UPDATE knowledges SET metadata=? WHERE id=?", meta, id).Error)
		require.NoError(t, f.db.Exec("UPDATE chunks SET content=?,source_content=? WHERE knowledge_id=?", legacy, legacy, id).Error)
		var prior source
		require.NoError(t, f.db.Take(&prior, "knowledge_id=?", id).Error)
		prior.Fingerprint, err = prior.fingerprint(f.db)
		require.NoError(t, err)
		require.NoError(t, f.db.Save(&prior).Error)
	}
	var r gitReference
	require.NoError(t, f.db.Take(&r, "path=?", ref).Error)
	r.Content = legacy
	r.Fingerprint = r.fingerprint()
	require.NoError(t, f.db.Save(&r).Error)
	check, err := Check(f.ctx, f.db, "kb", f.repo, sha)
	require.NoError(t, err)
	require.Equal(t, 2, check.Unchanged)
	selected := []string{first.Blobs[manual], r.Blob}
	refresh := func() (report Report, err error) {
		err = f.db.Transaction(func(tx *gorm.DB) error {
			var e error
			report, e = Sync(f.ctx, tx, "kb", f.repo, sha, selected...)
			if e != nil {
				return e
			}
			_, e = SyncReferences(f.ctx, tx, 42, "kb", f.repo, sha, selected...)
			return e
		})
		return
	}
	got, err := refresh()
	require.NoError(t, err)
	require.Equal(t, 1, got.Updated)
	require.Equal(t, 1, got.Unchanged)
	require.Equal(t, first.Paths, got.Paths)
	require.Equal(t, first.Blobs, got.Blobs)
	refs, err := ReadReferences(f.ctx, f.db, 42, "kb")
	require.NoError(t, err)
	require.Len(t, refs, 1)
	for _, s := range []string{string(f.document(first.Paths[manual]).Metadata), refs[ref]} {
		require.Contains(t, s, "口令 vs UKey")
		require.Contains(t, s, "账号密码登录")
		require.Contains(t, s, "密码机配置与密钥不落地。ERR_SSL_CLIENT_AUTH_NO_COMMON_ALGORITHMS。")
		require.NotContains(t, s, "VerySecret")
	}
	require.NotContains(t, string(f.document(first.Paths[other]).Metadata), "账号密码登录")
	again, err := refresh()
	require.NoError(t, err)
	require.Equal(t, 2, again.Unchanged)
	require.Zero(t, again.Updated)
	require.NoError(t, f.db.Exec("UPDATE chunks SET content=? WHERE knowledge_id=?", "手工修改", first.Paths[manual]).Error)
	_, err = refresh()
	require.ErrorIs(t, err, ErrConflict)
}
