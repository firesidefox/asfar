package aftersales

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/clientsource"
	"github.com/firesidefox/asfar/internal/aftersales/source"
)

// SupplementRevisions records the versions opened by this process, independent
// of any later change to the active directory or source manifests.
type SupplementRevisions struct {
	Client, Scope, ClientSources, GatewaySources string
}

var supplementDigest = regexp.MustCompile(`^[a-f0-9]{64}$`)

// Version matches refresh_snapshots.py's digest of the sorted projection map.
func (r SupplementRevisions) Version() string {
	versions := map[string]string{"client": r.Client, "scope": r.Scope}
	if r.ClientSources != "" {
		versions["client_sources"] = r.ClientSources
	}
	if r.GatewaySources != "" {
		versions["gateway_sources"] = r.GatewaySources
	}
	for _, v := range versions {
		if !supplementDigest.MatchString(v) {
			return ""
		}
	}
	raw, _ := json.Marshal(versions)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

// BindSourceSnapshots pins the optional gateway and client inventories.
// Configured directories must contain valid manifests.
func (c *Config) BindSourceSnapshots(gatewayRoot, clientRoot string) error {
	if gatewayRoot != "" {
		reader, err := clientsource.NewGateway(gatewayRoot)
		if err != nil {
			return err
		}
		c.ModuleSource = reader.Lookup
		c.ModuleCoverage = reader.Coverage
		c.moduleReader = reader
		c.Supplements.GatewaySources = reader.Revision()
		c.Snapshot += "/module-source/" + reader.Revision()
	}
	if clientRoot != "" {
		reader, err := clientsource.New(clientRoot)
		if err != nil {
			return err
		}
		c.ClientSource = reader.Lookup
		c.ClientCoverage = reader.Coverage
		c.clientReader = reader
		c.Supplements.ClientSources = reader.Revision()
		c.Snapshot += "/client-source/" + reader.Revision()
	}
	return nil
}

// BindReleaseSource only reads local mirrors. The publication tenant may
// differ from the disposable channel tenant during a replay.
func (c *Config) BindReleaseSource(root string, tenant uint64) error {
	if root == "" {
		return nil
	}
	reader, err := source.New(root)
	if err != nil {
		return err
	}
	c.ReadSource = reader.Read
	c.ReadSourceContext = reader.ReadContext
	c.ProductSourceContext = func(ctx context.Context, id string, repo catalog.Resource, module catalog.Module, query string) (string, []source.ContextLocation, error) {
		return reader.ReadProductContext(ctx, tenant, id, repo, module, query)
	}
	c.ProductSource = func(ctx context.Context, id string, repo catalog.Resource, module catalog.Module, query string) (string, []source.Location, error) {
		return reader.ReadProduct(ctx, tenant, id, repo, module, query)
	}
	c.Snapshot += fmt.Sprintf("/source/%x", sha256.Sum256([]byte(root)))
	return nil
}
