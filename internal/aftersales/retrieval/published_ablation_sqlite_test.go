package retrieval_test

import (
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/Tencent/WeKnora/internal/aftersales/publication"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Explicitly opt in to a local, read-only publication snapshot. Never run
// migrations, open a model configured in the database or call a chat model.
func TestPublishedNSAGAblation(t *testing.T) {
	file := os.Getenv("WEKNORA_B10_SQLITE")
	if file == "" {
		t.Skip("set WEKNORA_B10_SQLITE and WEKNORA_B10_TENANT to inspect a local publication")
	}
	require.True(t, filepath.IsAbs(file))
	tenant, err := strconv.ParseUint(os.Getenv("WEKNORA_B10_TENANT"), 10, 64)
	require.NoError(t, err)
	require.NotZero(t, tenant)
	u := url.URL{Scheme: "file", Path: file, RawQuery: "mode=ro&_query_only=1&_busy_timeout=5000"}
	db, err := gorm.Open(sqlite.Open(u.String()), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	defer sqlDB.Close()
	sqlDB.SetMaxOpenConns(1)
	var readOnly int
	require.NoError(t, sqlDB.QueryRow("PRAGMA query_only").Scan(&readOnly))
	require.Equal(t, 1, readOnly)
	snapshot, err := publication.Load(t.Context(), db, tenant, "D")
	require.NoError(t, err)
	t.Logf("publication=%s", snapshot.ID[:12])
	retrieval.CompareNSAGRoutes(t, snapshot.Engine, os.Getenv("WEKNORA_B10_OLLAMA") == "1")
}
