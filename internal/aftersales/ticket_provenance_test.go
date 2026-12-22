package aftersales_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/center"
	"github.com/firesidefox/asfar/internal/aftersales/publication"
	"github.com/firesidefox/asfar/internal/aftersales/roster"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestTicketReplyHistorySurvivesPublicationRotation(t *testing.T) {
	p := &pilot{c: setup(t), r: gin.New()}
	db := p.c.DB
	p.c.ArchiveKey = bytes.Repeat([]byte{4}, 32)
	p.c.ArchiveReply = func(msg a.Delivery) string { return "rendered-marker " + msg.Text }
	p.c.ProductDB, p.c.TrialGroup = db, "D"
	p.c.Supplements = a.SupplementRevisions{Client: strings.Repeat("a", 64), Scope: strings.Repeat("b", 64)}
	p.c.PublicationModel.Name = "original-model"
	p.c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		return guide(lookup(t, in).ID), nil
	})
	s := open(t, p.c)
	g := p.r.Group("/support")
	center.Register(g.Group("/products"), db)
	publication.Register(g.Group("/products"), db)
	a.RegisterTickets(g, db, p.c.ArchiveKey)
	require.NoError(t, db.Create(&types.KnowledgeBase{ID: "manual", TenantID: 1, Name: "手册", Type: "document"}).Error)
	require.NoError(t, db.Create(&types.Knowledge{ID: "doc", FileName: "日志说明", TenantID: 1, KnowledgeBaseID: "manual", ParseStatus: "completed", EnableStatus: "enabled"}).Error)
	require.NoError(t, db.Create(&types.Chunk{ID: "chunk", TenantID: 1, KnowledgeBaseID: "manual", KnowledgeID: "doc", Content: "诊断日志", ChunkType: "text", IndexStatus: "ready"}).Error)
	p.call(t, "POST", "/products", map[string]any{"code": "NSAG", "name": "网关", "enabled": true, "resources": []map[string]any{{"kind": "document", "ref": "manual", "scope": map[string]bool{"all": true}}}}, 200)

	const path = "/products/nsag/review"
	history := roster.LoadRecorder{DB: db, Tenant: 1, Channel: "channel", Revision: 1, Connection: 1,
		Guidance: a.GuidanceRevision, Bridge: strings.Repeat("b", 64), Snapshot: p.c.Supplements.Version()}
	var ids, revisions, texts []string
	var bundle publication.Snapshot
	for i, paragraph := range []string{"请保存诊断日志。", "请导出诊断日志。"} {
		require.NoError(t, db.Model(&types.Chunk{}).Where("id=?", "chunk").Update("content", paragraph).Error)
		approval := map[string]any{"kb_id": "manual", "purpose": "answer"}
		var review struct {
			Revision    int
			Fingerprint string
			Items       []struct{ ID string }
		}
		require.NoError(t, json.Unmarshal(p.call(t, "POST", path, approval, 200), &review))
		require.Len(t, review.Items, 1)
		approval["revision"], approval["fingerprint"] = review.Revision, review.Fingerprint
		approval["items"] = []map[string]any{{"id": review.Items[0].ID, "scope": map[string]bool{"all": true}}}
		p.call(t, "PUT", path, approval, 200)
		var err error
		bundle, err = publication.Load(t.Context(), db, 1, "D")
		require.NoError(t, err)
		require.NoError(t, history.Record(t.Context(), bundle.ID, bundle.Engine, p.c.PublicationModel.Name, false))
		revisions = append(revisions, bundle.ID)
		user := fmt.Sprintf("user-%d", i)
		id := receive(t, s, message("question-"+user, user, "NSAG 诊断日志", 100)).TurnID
		ids = append(ids, id)
		process(t, s)
		reply := deliver(t, s, "sent")
		require.Contains(t, reply.Text, paragraph)
		texts = append(texts, p.c.ArchiveReply(reply))
		receive(t, s, message("clear-"+user, user, "/clear", 200))
		deliver(t, s, "sent")
	}
	require.NotEqual(t, revisions[0], revisions[1])
	for i := range 21 {
		require.NoError(t, history.Record(t.Context(), bundle.ID, bundle.Engine, fmt.Sprintf("new-%d", i), false))
	}
	var count int64
	require.NoError(t, db.Table("support_publication_loads").Where("profile LIKE ?", "%original-model%").Count(&count).Error)
	require.Zero(t, count)
	require.NoError(t, db.Table("support_turns").Where("kind='question' AND (input_cipher<>'' OR result_cipher<>'')").Count(&count).Error)
	require.Zero(t, count)
	var previousSource string
	for i, id := range ids {
		var detail struct {
			Turns []struct {
				Replies []struct {
					Text       string
					Provenance *a.ReplyProvenance
				}
			}
		}
		raw := p.call(t, "GET", "/tickets/"+id+"?channel_id=channel", nil, 200)
		require.NoError(t, json.Unmarshal(raw, &detail))
		require.Len(t, detail.Turns, 1)
		require.Len(t, detail.Turns[0].Replies, 1)
		reply := detail.Turns[0].Replies[0]
		require.Equal(t, texts[i], reply.Text)
		proof := reply.Provenance
		require.NotNil(t, proof)
		require.Equal(t, revisions[i], proof.Publication)
		require.Equal(t, history.Snapshot, proof.Snapshot)
		require.Equal(t, history.Guidance, proof.Guidance)
		require.Equal(t, "original-model", proof.Model)
		require.True(t, proof.RuntimeCalled)
		require.False(t, proof.RuntimeFailed)
		require.Len(t, proof.Sources, 1)
		require.Regexp(t, "^[0-9a-f]{16}$", proof.Sources[0])
		require.NotEqual(t, previousSource, proof.Sources[0])
		previousSource = proof.Sources[0]
		require.NotContains(t, string(raw), revisions[1-i])
	}
	var ciphers []string
	require.NoError(t, db.Table("support_delivery_attempts").Where("archive_reply_cipher<>''").Pluck("archive_reply_cipher", &ciphers).Error)
	require.Len(t, ciphers, 2)
	for _, cipher := range ciphers {
		require.NotContains(t, cipher, "original-model")
		require.NotContains(t, cipher, "诊断日志")
	}
	// Only the rendered body participates in keyword search.
	for keyword, total := range map[string]int{"rendered-marker": 2, "original-model": 0, revisions[0]: 0} {
		raw := p.call(t, "GET", "/tickets?channel_id=channel&q="+keyword, nil, 200)
		var result struct{ Total int }
		require.NoError(t, json.Unmarshal(raw, &result))
		require.Equal(t, total, result.Total, keyword)
	}
}
