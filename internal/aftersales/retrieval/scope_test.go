package retrieval_test

import (
	"testing"

	r "github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/stretchr/testify/require"
)

func TestVersionScope(t *testing.T) {
	s := r.Scope{Series: []string{"5.x", "7.x"}, Exclude: []string{"7.0.29.2"}}
	for _, v := range []string{"5.x", "5.2.5", "7.0.29.3"} {
		require.True(t, s.Covers(v), v)
	}
	for _, v := range []string{"", "7.x", "6.x", "7.0.29.2", "7.0.29.2-patch005", "7."} {
		require.False(t, s.Covers(v), v)
	}
	span := r.Scope{From: "7.0.9", Until: "7.1.0"}
	for _, v := range []string{"7.0.9", "7.0.10"} {
		require.True(t, span.Covers(v), v)
	}
	for _, v := range []string{"7.0.8", "7.1.0", "7.x", "7.0.10-branch"} {
		require.False(t, span.Covers(v), v)
	}
	require.False(t, (r.Scope{}).Covers("7.0.9"))
	require.True(t, all.Covers(""))
	require.False(t, all.Covers("7.0.10-branch"))
	require.True(t, (r.Scope{Include: []string{"7.0.10-branch"}}).Covers("7.0.10-branch"))
	require.False(t, (r.Scope{All: true, Exclude: []string{"7.0.29.2"}}).Covers(""))
	require.False(t, (r.Scope{All: true, Exclude: []string{"7.x"}}).Covers("7.0.29.2"))
}
