package aftersales

import (
	"context"
	"crypto/sha256"
	"fmt"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/clientsource"
	"github.com/Tencent/WeKnora/internal/aftersales/source"
)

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
		c.Snapshot += "/module-source/" + reader.Revision()
	}
	if clientRoot != "" {
		reader, err := clientsource.New(clientRoot)
		if err != nil {
			return err
		}
		c.ClientSource = reader.Lookup
		c.ClientCoverage = reader.Coverage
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
	c.ProductSource = func(ctx context.Context, id string, repo catalog.Resource, module catalog.Module, query string) (string, []source.Location, error) {
		return reader.ReadProduct(ctx, tenant, id, repo, module, query)
	}
	c.Snapshot += fmt.Sprintf("/source/%x", sha256.Sum256([]byte(root)))
	return nil
}
