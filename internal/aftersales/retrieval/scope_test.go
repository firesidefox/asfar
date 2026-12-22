package retrieval_test

import (
	"testing"

	r "github.com/firesidefox/asfar/internal/aftersales/retrieval"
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

func TestValidateVersionScope(t *testing.T) {
	for _, s := range []r.Scope{all, {All: true, Exclude: []string{"7.x"}}, {Series: []string{"5.x", "7.0.x"}, Include: []string{"7.0.6-hotfix"}}, {From: "7.0.9", Until: "7.1.0"}} {
		require.NoError(t, s.Validate(), "%+v", s)
	}
	for _, s := range []r.Scope{{}, {Exclude: []string{"5.x"}}, {Series: []string{"5", "7.x"}}, {Series: []string{"7..x"}}, {Series: []string{"07.x"}}, {From: "7.0.9"}, {Until: "7.1.0"}, {From: "7.0.10", Until: "7.0.9"}, {From: "7.x", Until: "8.x"}, {All: true, Series: []string{"7.x"}}, {Include: []string{"7.x"}}, {Include: []string{"7."}}, {Include: []string{" 5.0"}}, {All: true, Exclude: []string{"7..x"}}, {All: true, Exclude: []string{""}}, {Include: []string{"../../repo"}}} {
		require.Error(t, s.Validate(), "%+v", s)
	}
}

func TestT70ScopeOverlapsDoesNotRequireFullCoverage(t *testing.T) {
	patch := r.Scope{Include: []string{"7.0.29.2"}}
	for _, v := range []string{"", "7.x", "7.0.x", "7.0.29.2"} {
		require.True(t, patch.Overlaps(v), v)
	}
	for _, v := range []string{"5.x", "7.1.x", "7.0.29.3"} {
		require.False(t, patch.Overlaps(v), v)
	}
	require.False(t, patch.Covers("7.x"))
	s := r.Scope{Series: []string{"7.0.x", "7.1.x"}, Exclude: []string{"7.0.x", "7.1.1"}}
	require.True(t, s.Overlaps("7.x"))
	require.True(t, s.Overlaps("7.1.x"))
	require.False(t, s.Overlaps("7.0.x"))
	require.False(t, s.Overlaps("7.1.1"))
	span := r.Scope{From: "7.0.10", Until: "7.1.0", Exclude: []string{"7.0.10"}}
	require.True(t, span.Overlaps("7.0.x"))
	require.False(t, span.Overlaps("7.1.x"))
	require.False(t, span.Overlaps("7.0.9.x"))
	require.False(t, (r.Scope{All: true, Exclude: []string{"7.x"}}).Overlaps("7.0.x"))
	require.False(t, (r.Scope{Include: []string{"7.0.29.2"}, Exclude: []string{"7.0.x"}}).Overlaps("7.x"))
}
