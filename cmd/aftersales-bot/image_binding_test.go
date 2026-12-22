package main

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/center"
	"github.com/firesidefox/asfar/internal/aftersales/publication"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/stretchr/testify/require"
)

func TestCheckPublishedImagesAgainstCurrentReview(t *testing.T) {
	path, db := databaseFixture(t)
	channel := cli(t, path, "provision", "", true)
	ctx := context.WithValue(t.Context(), types.TenantIDContextKey, uint64(42))
	check := func(flags ...string) json.RawMessage {
		t.Helper()
		var out bytes.Buffer
		args := []string{"-mode", "check", "-db", path, "-tenant", "42", "-agent", "agent", "-bot", "app", "-corp", "org", "-channel", channel.ChannelID}
		require.NoError(t, run(t.Context(), append(args, flags...), &out))
		var fields map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(out.Bytes(), &fields))
		require.NotContains(t, out.String(), "private-")
		return fields["published_images"]
	}
	require.Nil(t, check())
	file, entry, _ := publicationImageFixture(t)
	flags := []string{"-published-images", file}
	writeImageManifest(t, file, entry)
	require.JSONEq(t, `{"available":0,"mismatched":1,"unverified":0,"reasons":{"product_unavailable":1}}`, string(check(flags...)))

	const text = "查看运行状态"
	require.NoError(t, db.Create(&types.KnowledgeBase{ID: "private-kb", TenantID: 42, Name: "手册", Type: "document"}).Error)
	require.NoError(t, db.Create(&types.Knowledge{ID: "doc", TenantID: 42, KnowledgeBaseID: "private-kb", FileName: "手册", ParseStatus: "completed", EnableStatus: "enabled"}).Error)
	require.NoError(t, db.Create(&types.Chunk{ID: "private-item", TenantID: 42, KnowledgeBaseID: "private-kb", KnowledgeID: "doc", Content: text, ChunkType: "text", IndexStatus: "ready"}).Error)
	r := catalog.Resource{Kind: "document", Purpose: "answer", Ref: "private-kb", Scope: catalog.Scope{All: true}}
	p := catalog.Product{Code: "NSAG", Name: "网关", Enabled: true, Resources: []catalog.Resource{r}}
	require.NoError(t, center.Create(ctx, db, &p))
	require.NoError(t, publication.PublishReviewedDocuments(ctx, db, p.ID, r, []string{"doc"}))
	snap, err := publication.Load(ctx, db, 42, "D")
	require.NoError(t, err)
	found, err := snap.Engine.Search(ctx, retrieval.Query{ProductID: p.ID, Query: text})
	require.NoError(t, err)
	require.Len(t, found.Evidence, 1)
	entry["source_ref"], entry["revision"] = found.Evidence[0].SourceRef, found.Evidence[0].SourceRevision
	stale := maps.Clone(entry)
	stale["id"], stale["revision"] = "private-stale", "private-old-revision"
	writeImageManifest(t, file, entry, stale)
	require.JSONEq(t, `{"available":1,"mismatched":1,"unverified":0,"reasons":{"revision_mismatch":1}}`, string(check(flags...)))
	require.NoError(t, db.Model(&types.Chunk{}).Where("id=?", "private-item").Update("content", "修改尚未重新审核").Error)
	require.JSONEq(t, `{"available":0,"mismatched":2,"unverified":0,"reasons":{"not_published":2}}`, string(check(flags...)))
	// Simulate an unreadable publication without exposing its body in check.
	require.NoError(t, db.Exec("UPDATE support_publication_sets SET body=? WHERE tenant_id=42", `"private-invalid-stamps"`).Error)
	require.Nil(t, check())
	require.JSONEq(t, `{"available":0,"mismatched":0,"unverified":2,"reasons":{"publication_unavailable":2}}`, string(check(flags...)))
	entry["expires"] = "2000-01-01T00:00:00Z"
	writeImageManifest(t, file, entry)
	require.JSONEq(t, `{"available":0,"mismatched":0,"unverified":0,"reasons":{}}`, string(check(flags...)))
	require.Equal(t, channel, cli(t, path, "check", channel.ChannelID, true))
}
