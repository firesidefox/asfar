package catalog_test

import (
	c "github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/stretchr/testify/require"
	"strings"
	"testing"
)

var all = c.Scope{All: true}

func gateway() c.Product {
	return c.Product{Code: "NsAg", Name: "安全网关", Enabled: true, Resources: []c.Resource{{Kind: "repository", Ref: "gateway", Scope: all}},
		Versions: []c.Version{{Version: "7.0.28", Series: "7.x", Status: "active", ReleasedAt: "2026-01-01", EvidenceRef: "release-28",
			Modules: []c.Module{{ModuleID: "admin", RepositoryRef: "gateway", Ref: "v7.0.28", CommitSHA: strings.Repeat("a", 40)}}}}}
}
func TestProductPublication(t *testing.T) {
	p := gateway()
	require.NoError(t, c.Normalize(&p))
	require.Equal(t, "nsag", p.ID)
	require.Equal(t, "NSAG", p.Code)
	require.NotEmpty(t, p.Versions[0].ID)
	require.Equal(t, "answer", p.Resources[0].Purpose)
	for name, change := range map[string]func(*c.Product){
		"wrong series":         func(p *c.Product) { p.Versions[0].Series = "5.x" },
		"mutable source":       func(p *c.Product) { p.Versions[0].Modules[0].CommitSHA = "main" },
		"no repository":        func(p *c.Product) { p.Resources = nil },
		"no release evidence":  func(p *c.Product) { p.Versions[0].EvidenceRef = "" },
		"invalid release date": func(p *c.Product) { p.Versions[0].ReleasedAt = "unknown" },
		"duplicate release":    func(p *c.Product) { p.Versions = append(p.Versions, p.Versions[0]) },
		"raw URL":              func(p *c.Product) { p.Resources[0].Ref = "https://example.test/" },
		"secret":               func(p *c.Product) { p.Description = "密码=private-demo" },
	} {
		t.Run(name, func(t *testing.T) { p := gateway(); change(&p); require.Error(t, c.Normalize(&p)) })
	}
}

func TestConfirmedReleaseWithoutSourceOrExactDate(t *testing.T) {
	p := c.Product{Code: "NSAG", Name: "网关", Enabled: true, Versions: []c.Version{
		{Version: "7.0.30.1", Series: "7.0.x", Status: "active", EvidenceRef: "git:version-support-baseline:7.0.30.1"},
		{Version: "7.0.30.0", Series: "7.0.x", Status: "draft", EvidenceRef: "git:version-support-baseline:7.0.30.0"},
	}}
	require.NoError(t, c.Normalize(&p))
	require.Empty(t, p.Versions[0].ReleasedAt)
	require.Empty(t, p.Versions[0].Modules)
	site := c.Observations{{ProductID: p.ID, ObjectRef: "gateway", Role: "current", Source: "message", Version: "7.0.30.1"}}
	site.Annotate([]c.Product{p})
	require.Equal(t, p.Versions[0].ID, site[0].ResolvedVersionID)
	_, err := site.Source(p, c.Selection{ProductID: p.ID, ObjectRef: "gateway", Role: "current"}, "console")
	require.ErrorIs(t, err, c.ErrSource)
	site[0].Version = "7.0.30.0"
	site.Annotate([]c.Product{p})
	require.Empty(t, site[0].ResolvedVersionID)
	p.Versions[0].EvidenceRef = ""
	require.Error(t, c.Normalize(&p))
}

func TestReleaseIndexEvidenceIsBoundToExactStandardNSAGVersion(t *testing.T) {
	base := c.Version{Version: "7.0.29.2", Series: "7.0.x", Status: "active", EvidenceRef: "git:release-component-index:7.0.29.2"}
	check := func(code string, version c.Version) error {
		return c.Normalize(&c.Product{Code: code, Name: "测试", Versions: []c.Version{version}})
	}
	require.NoError(t, check("nsag", base))
	require.Error(t, check("aisg", base))
	for _, change := range []func(*c.Version){
		func(v *c.Version) { v.EvidenceRef += "0" },
		func(v *c.Version) { v.ReleasedAt = "unknown" },
		func(v *c.Version) { v.Build = "custom" },
		func(v *c.Version) { v.Model = "OEM" },
		func(v *c.Version) { v.Branch = "project" },
		func(v *c.Version) { v.Version = "7.0.29"; v.EvidenceRef = "git:release-component-index:7.0.29" },
	} {
		v := base
		change(&v)
		require.Error(t, check("nsag", v))
	}
}

func TestCompatibilityIsDirectionalAndIncludesPatchExceptions(t *testing.T) {
	p := gateway()
	p.Compatibilities = []c.Compatibility{
		{RelatedProductID: "ca", Usage: "client_certificate_login", Scope: c.Scope{Series: []string{"7.x"}, Exclude: []string{"7.0.29.2"}}, RelatedScope: c.Scope{Series: []string{"5.x"}}, Result: "conditional", Conditions: []string{"已导入信任链"}, EvidenceRef: "report", VerifiedAt: "2026-03-01", Status: "published"},
		{RelatedProductID: "ca", Usage: "client_certificate_login", Scope: c.Scope{Include: []string{"7.0.29.2"}}, RelatedScope: all, Result: "unsupported", EvidenceRef: "notice", VerifiedAt: "2026-04-01", Status: "published"},
	}
	require.NoError(t, c.Normalize(&p))
	products := []c.Product{p, {ID: "ca", Name: "CA", Enabled: true}}
	q := c.Pair{ProductID: "nsag", RelatedProductID: "ca", Usage: "client_certificate_login", Version: "7.0.28", RelatedVersion: "5.1.0"}
	got := c.Check(products, q)
	require.Equal(t, "verified", got.Status)
	require.Equal(t, "conditional", got.Result)
	require.Equal(t, []string{"已导入信任链"}, got.Conditions)
	other := q
	other.Usage = "https"
	require.Equal(t, "needs_verification", c.Check(products, other).Status)
	other = q
	other.ProductID, other.RelatedProductID = "ca", "nsag"
	require.Equal(t, "needs_verification", c.Check(products, other).Status)
	q.Version = "7.x"
	require.Equal(t, "needs_verification", c.Check(products, q).Status)
	q.Version = "7.0.29.2"
	q.RelatedVersion = ""
	require.Equal(t, "unsupported", c.Check(products, q).Result)
	clash := p.Compatibilities[1]
	clash.Result = "supported"
	products[0].Compatibilities = append(products[0].Compatibilities, clash)
	require.Equal(t, "conflict", c.Check(products, q).Status)
	products[0].Compatibilities[1].Status = "withdrawn"
	require.Equal(t, "supported", c.Check(products, q).Result)
	products[1].Enabled = false
	require.Equal(t, "needs_verification", c.Check(products, q).Status)
}

func TestInstallationNeedsExactCurrentModuleAndUnambiguousObject(t *testing.T) {
	p := gateway()
	require.NoError(t, c.Normalize(&p))
	site := c.Observations{
		{ProductID: "nsag", ObjectRef: "a", Version: "7.x", Source: "msg-a"},
		{ProductID: "nsag", ObjectRef: "a", Version: "7.0.28", Role: "target", Source: "plan-a"},
		{ProductID: "nsag", ObjectRef: "b", Version: "7.0.28", Source: "msg-b"},
	}
	for _, q := range []c.Selection{
		{ProductID: "nsag"},
		{ProductID: "nsag", ObjectRef: "a", Version: "7.0.28"},
		{ProductID: "nsag", ObjectRef: "a", Role: "target"},
		{ProductID: "nsag", ObjectRef: "b", Refs: []string{"msg-a"}},
		{ProductID: "nsag", ObjectRef: "b", Role: "previous"},
	} {
		_, err := site.Source(p, q, "admin")
		require.Error(t, err)
	}
	q := c.Selection{ProductID: "nsag", Refs: []string{"msg-b"}}
	module, err := site.Source(p, q, "admin")
	require.NoError(t, err)
	require.Equal(t, strings.Repeat("a", 40), module.CommitSHA)
	_, err = site.Source(p, q, "unknown")
	require.Error(t, err)
	v := p.Versions[0]
	v.ID = "other"
	v.Build = "A23"
	p.Versions = append(p.Versions, v)
	_, err = site.Source(p, q, "admin")
	require.Error(t, err)
}
