package catalog_test

import (
	"testing"

	c "github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/stretchr/testify/require"
)

func TestRepositoryPropertiesAreOptionalAndScoped(t *testing.T) {
	base := c.Resource{Kind: "repository", Ref: "gateway", Scope: c.Scope{All: true}, GitURL: "git@git.example.test:one/project.git", GitRef: "refs/heads/release/1"}
	validate := func(r c.Resource) error {
		return c.Normalize(&c.Product{Code: "product", Name: "产品", Resources: []c.Resource{r}})
	}
	require.NoError(t, c.Normalize(&c.Product{Code: "product", Name: "产品"}))
	require.NoError(t, validate(base))
	for _, url := range []string{"https://git.example.test/org/a.git", "git@git.example.test:org/a"} {
		r := base
		r.GitURL = url
		r.GitRef = ""
		require.NoError(t, validate(r))
	}
	for _, url := range []string{"", "file:///repo.git", "https://name:pass@host/one/project.git", "https://host/one/a?key=x", "git@host:one/../a", "git@host:one/.git/other", "https://host:443/org/repo", "git@host:one/-a.lock", "git@host:org/p\nx"} {
		r := base
		r.GitURL = url
		require.Error(t, validate(r), url)
	}
	for _, ref := range []string{"main", "HEAD:refs/heads/x", "refs/heads/../x", "refs/tags/v1.lock", "refs/heads/a b", "-x"} {
		r := base
		r.GitRef = ref
		require.Error(t, validate(r), ref)
	}
	base.Kind = "issue"
	require.Error(t, validate(base))
}
