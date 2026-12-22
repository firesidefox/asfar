package aftersales_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/firesidefox/asfar/internal/utils"
	"github.com/stretchr/testify/require"
)

// Inspect only the pending encrypted result. Delivery clears it, and the
// independently encrypted ticket archive is exercised by the API tests.
func queuedProvenance(t *testing.T, c a.Config, id string) *a.ReplyProvenance {
	t.Helper()
	var cipher string
	require.NoError(t, c.DB.Raw("select result_cipher from support_turns where id=?", id).Scan(&cipher).Error)
	raw, err := utils.DecryptAESGCM(cipher, c.Key)
	require.NoError(t, err)
	var out struct{ Provenance *a.ReplyProvenance }
	require.NoError(t, json.Unmarshal([]byte(raw), &out))
	return out.Provenance
}

func TestReplyProvenanceTracksActualRuntime(t *testing.T) {
	c := setup(t)
	c.ProductDB, c.ComposeGuidance = c.DB, true
	c.ArchiveKey = bytes.Repeat([]byte{7}, 32)
	c.Supplements = a.SupplementRevisions{Client: strings.Repeat("a", 64), Scope: strings.Repeat("b", 64)}
	c.PublicationModel.Name = "startup"
	var fail bool
	model := "resolved-model"
	c.ResolveRuntime = func(context.Context) (a.RuntimeBinding, error) {
		return a.RuntimeBinding{Model: model, Revision: "private-revision", Runtime: runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
			if fail {
				return codex.Result{}, codex.ErrProviderUnavailable
			}
			return ask("purpose", "请补充操作目的。"), nil
		})}, nil
	}
	s := open(t, c)
	for i := range 3 {
		fail = i == 1
		if i == 2 {
			model = "sk-invalid-name"
		}
		key := strconv.Itoa(i)
		id := receive(t, s, message(key, key, "请帮助核对操作", int64(100+i))).TurnID
		_, err := s.Process(t.Context())
		if fail {
			require.ErrorIs(t, err, codex.ErrProviderUnavailable)
		} else {
			require.NoError(t, err)
		}
		p := queuedProvenance(t, c, id)
		require.NotNil(t, p)
		require.Regexp(t, "^[a-f0-9]{64}$", p.Publication)
		require.Equal(t, a.GuidanceRevision, p.Guidance)
		require.Equal(t, c.Supplements.Version(), p.Snapshot)
		require.True(t, p.RuntimeCalled)
		require.Equal(t, fail, p.RuntimeFailed)
		require.Empty(t, p.Sources)
		if i == 2 {
			require.Empty(t, p.Model)
		} else {
			require.Equal(t, model, p.Model)
		}
		deliver(t, s, "sent")
	}
}

func TestPublishedNSAGReplyProvenanceAndRepeat(t *testing.T) {
	file := os.Getenv("WEKNORA_B10_SQLITE")
	if file == "" {
		t.Skip("needs read-only NSAG publication")
	}
	tenant, err := strconv.ParseUint(os.Getenv("WEKNORA_B10_TENANT"), 10, 64)
	require.NoError(t, err)
	c := setup(t)
	c.ArchiveKey = bytes.Repeat([]byte{9}, 32)
	c.Binding.TenantID = tenant
	for _, table := range []string{"im_channels", "custom_agents"} {
		require.NoError(t, c.DB.Table(table).Where("tenant_id=1").Update("tenant_id", tenant).Error)
	}
	c.ProductDB = openNSAGReplayDB(t, file)
	c.TrialGroup, c.ComposeGuidance = "D", true
	c.Groups = map[string][]string{"room": {"nsag"}}
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	c.PublicationModel.Name = "only-configured"
	c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
		t.Fatal("the complete chapter should be read directly")
		return codex.Result{}, nil
	})
	var accepted []string
	c.Observe = func(d a.Diagnostic) {
		if d.Stage == "deployment_check" && d.Outcome == "accepted" {
			accepted = d.Sources
		}
	}
	s := open(t, c)
	question := fixtureQuestions(t, "SYN-20261218-HA-SETUP-001")[0]
	for i, q := range []string{question, "再发一次"} {
		id := receive(t, s, message(strconv.Itoa(i), "alice", q, int64(900+200*i))).TurnID
		process(t, s)
		p := queuedProvenance(t, c, id)
		require.NotNil(t, p)
		require.False(t, p.RuntimeCalled)
		require.Empty(t, p.Model)
		require.NotEmpty(t, accepted)
		require.Equal(t, accepted, p.Sources)
		require.Contains(t, deliver(t, s, "sent").Text, "热备")
	}
}
