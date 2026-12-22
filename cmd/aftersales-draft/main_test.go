package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/publication"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestReadOnlyDraftCommand(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tmp-20261217-kb #1?.sqlite")
	u := url.URL{Scheme: "file", Path: path}
	db, err := gorm.Open(sqlite.Open(u.String()), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&types.KnowledgeBase{}, &types.Knowledge{}, &types.Chunk{}))
	require.NoError(t, db.Create(&types.KnowledgeBase{ID: "faq", TenantID: 42, Type: "faq"}).Error)
	require.NoError(t, db.Create(&types.Knowledge{ID: "box", TenantID: 42, KnowledgeBaseID: "faq", Type: "faq", ParseStatus: "completed", EnableStatus: "enabled"}).Error)
	c := types.Chunk{ID: "entry", TenantID: 42, KnowledgeBaseID: "faq", KnowledgeID: "box", ChunkType: "faq", Status: int(types.ChunkStatusIndexed)}
	require.NoError(t, c.SetFAQMetadata(&types.FAQChunkMetadata{
		StandardQuestion: "诊断日志 13812345678",
		Answers:          []string{"NSAG 7.0.29.2 诊断日志 密码=foobar\nAuthorization: Bearer VerySecret\nhttps://oapi.dingtalk.com/robot/send?access_token=abcdef\n-----BEGIN RSA PRIVATE KEY-----\nSENSITIVE\n-----END RSA PRIVATE KEY-----"},
		SimilarQuestions: []string{"导出日志 user@example.test"}, NegativeQuestions: []string{"删除日志 token=supersecret"},
	}))
	require.NoError(t, db.Create(&c).Error)
	conn, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, conn.Close())
	before, err := os.ReadFile(path)
	require.NoError(t, err)

	ro, err := publication.OpenReadOnly(path)
	require.NoError(t, err)
	require.Error(t, ro.Exec("CREATE TABLE unintended_write(value int)").Error)
	conn, err = ro.DB()
	require.NoError(t, err)
	require.NoError(t, conn.Close())

	var out, stderr bytes.Buffer
	args := []string{"-db", path, "-tenant", "42", "-kb", "faq"}
	require.Zero(t, run(context.Background(), args, &out, &stderr), stderr.String())
	var b retrieval.Binding
	require.NoError(t, json.Unmarshal(out.Bytes(), &b))
	require.Len(t, b.Items, 1)
	require.False(t, b.Items[0].Approved)
	require.Zero(t, b.Scope)
	require.Contains(t, b.Items[0].Content, "NSAG 7.0.29.2 诊断日志")
	for _, secret := range []string{"13812345678", "foobar", "VerySecret", "abcdef", "SENSITIVE", "user@example.test", "supersecret", path} {
		require.NotContains(t, out.String()+stderr.String(), secret)
	}
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, before, after)
	files, err := os.ReadDir(filepath.Dir(path))
	require.NoError(t, err)
	require.Len(t, files, 1)
}

func TestCommandErrorsDoNotCreateFilesOrDiscloseArguments(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tmp-20261217-invalid.sqlite")
	require.NoError(t, os.WriteFile(path, []byte("not a database"), 0600))
	missing := filepath.Join(dir, "tmp-20261217-missing.sqlite")
	for _, args := range [][]string{nil, {"-tenant", "oops"}, {"-db", dir, "-tenant", "42", "-kb", "private"}, {"-db", missing, "-tenant", "42", "-kb", "private"}, {"-db", path, "-tenant", "42", "-kb", "private"}} {
		var out, stderr bytes.Buffer
		require.NotZero(t, run(t.Context(), args, &out, &stderr))
		require.Empty(t, out.String())
		require.NotEmpty(t, stderr.String())
		for _, raw := range []string{"oops", "private", dir, "not a database", "SELECT"} {
			require.NotContains(t, stderr.String(), raw)
		}
	}
	_, err := os.Stat(missing)
	require.ErrorIs(t, err, os.ErrNotExist)
}
