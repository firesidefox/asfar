package main

import (
	"context"
	"errors"
	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/source"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestPullOnlineOnlyConfiguredRepositories(t *testing.T) {
	repo := catalog.Resource{Kind: "repository", Ref: "r", GitURL: "https://git.test/org/r.git", Scope: catalog.Scope{All: true}}
	disabled := repo
	disabled.Ref = "disabled"
	disabled.SourceDisabled = true
	other := repo
	other.Ref = "other"
	products := []catalog.Product{{ID: "a", Enabled: true, Resources: []catalog.Resource{repo, disabled, {Kind: "repository", Ref: "local"}, other}}, {ID: "b", Enabled: true}, {ID: "c", Enabled: false, Resources: []catalog.Resource{repo}}}
	var calls []string
	reports := pullOnline(t.Context(), products, func(_ context.Context, p catalog.Product, r catalog.Resource) (source.PullResult, error) {
		calls = append(calls, p.ID+"/"+r.Ref)
		if r.Ref == "r" {
			return source.PullResult{}, errors.New("private")
		}
		return source.PullResult{VerifiedModules: 3}, nil
	})
	require.Equal(t, []string{"a/r", "a/other"}, calls)
	require.Equal(t, []onlineSourceReport{{ProductID: "a", Ref: "r", Status: "failed"}, {ProductID: "a", Ref: "other", Status: "ready", VerifiedModules: 3}, {ProductID: "b", Status: "not_configured"}}, reports)
}
