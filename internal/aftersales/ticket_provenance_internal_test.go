package aftersales

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/utils"
	"github.com/stretchr/testify/require"
)

func TestTicketReplyArchiveFormat(t *testing.T) {
	key := bytes.Repeat([]byte{1}, 32)
	encrypt := func(text string) string {
		t.Helper()
		cipher, err := utils.EncryptAESGCMAlways(text, key)
		require.NoError(t, err)
		return cipher
	}
	valid := ReplyProvenance{
		Publication: strings.Repeat("a", 64), Guidance: "guidance-v148",
		RuntimeCalled: true, RuntimeFailed: true, Model: "MiniMax-M3.1-Flash", Sources: []string{strings.Repeat("b", 16)},
	}
	record := archivedReply{Text: "已核实的答复", Provenance: &valid}
	d := dispatch{task: task{Kind: "reply", WithReply: true}, out: output{Body: record.Text, Provenance: &valid}}
	data, err := json.Marshal(record)
	require.NoError(t, err)
	// An old answer containing convincing metadata must remain plain text.
	for _, text := range []string{"", "原文\n来自数据库", string(data), "enc:v1:原文"} {
		got, err := readArchivedReply(encrypt(text), key)
		require.NoError(t, err)
		require.Equal(t, archivedReply{Text: text}, got)
	}
	encoded, err := d.archiveBody(record.Text)
	require.NoError(t, err)
	cipher := encrypt(encoded)
	got, err := readArchivedReply(cipher, key)
	require.NoError(t, err)
	require.Equal(t, record, got)
	_, err = readArchivedReply(cipher, bytes.Repeat([]byte{2}, 32))
	require.Error(t, err)
	_, err = readArchivedReply(encrypt(archivedReplyV1+"{"), key)
	require.ErrorIs(t, err, ErrUnverified)
	for _, job := range []task{
		{Kind: "control", WithReply: true},
		{Kind: "escalation", WithReply: true},
		{Kind: "reply", WithReply: true, FallbackFor: "nsag"},
		{Kind: "reply", WithReply: false},
	} {
		dispatch := d
		dispatch.task = job
		body, err := dispatch.archiveBody("通知")
		require.NoError(t, err)
		require.Equal(t, "通知", body)
	}

	for name, change := range map[string]func(*ReplyProvenance){
		"missing publication": func(p *ReplyProvenance) { p.Publication = "" },
		"runtime fingerprint": func(p *ReplyProvenance) { p.Snapshot = "pilot/runtime-revision" },
		"invented guidance":   func(p *ReplyProvenance) { p.Guidance = "not-a-policy" },
		"credential":          func(p *ReplyProvenance) { p.Model = "SK-private" },
		"endpoint":            func(p *ReplyProvenance) { p.Model = "https://model.invalid" },
		"never called":        func(p *ReplyProvenance) { p.RuntimeCalled = false },
		"raw evidence":        func(p *ReplyProvenance) { p.Sources = []string{"draft text"} },
	} {
		t.Run(name, func(t *testing.T) {
			meta := valid
			change(&meta)
			require.False(t, meta.valid())
			data, err := json.Marshal(archivedReply{Text: "答复", Provenance: &meta})
			require.NoError(t, err)
			_, err = readArchivedReply(encrypt(archivedReplyV1+string(data)), key)
			require.ErrorIs(t, err, ErrUnverified)
		})
	}
}
